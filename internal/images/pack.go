package images

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/klauspost/compress/zstd"
)

// The shared cache is a directory on a bucket mounted in the Job. A bucket
// keeps neither owners, modes nor links, and opening a file there costs tens of
// milliseconds, so a layer is stored as one file:
//
//	frames | zstd(gob(packIndex)) | length of the index (8 bytes) | packMagic
//
// The frames hold the content of the regular files, concatenated, cut every
// frameSize bytes and compressed independently: unlike a registry's gzip
// stream, they decompress in parallel. Whoever can write to the bucket decides
// what the images contain: a pack cannot be checked against the layer digest.
// zstd's checksums detect corruption only.

const (
	packMagic = "sbxpack1"
	frameSize = 4 << 20
)

type packIndex struct {
	Layer   string
	Skipped int
	Entries []entry
	Frames  []int64 // compressed length of each frame
}

func (s *Store) packName(digest string) string {
	return filepath.Join(s.opt.Shared, "layers", strings.TrimPrefix(digest, "sha256:")+".pack")
}

func contentOf(index []entry) (files []*entry, size int64) {
	for i := range index {
		if e := &index[i]; e.isFile() {
			files = append(files, e)
			size += e.Size
		}
	}
	return files, size
}

// writePack stores the extracted layer in the shared cache.
func (s *Store) writePack(ctx context.Context, digest string, l *layerWork) (err error) {
	name := s.packName(digest)
	if _, err := os.Stat(name); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	out, err := os.CreateTemp(filepath.Dir(name), "tmp-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			out.Close()
			os.Remove(out.Name())
		}
	}()
	files, size := contentOf(l.index)
	x := packIndex{Layer: digest, Skipped: l.skipped, Entries: l.index}
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedFastest), zstd.WithEncoderConcurrency(1))
	if err != nil {
		return err
	}
	defer enc.Close()
	in := &concat{dir: filepath.Join(l.dir, "f"), files: files}
	defer in.close()
	raw := make([]byte, min(size, frameSize))
	var comp []byte
	for left := size; left > 0; {
		if err := ctx.Err(); err != nil {
			return err
		}
		b := raw[:min(left, frameSize)]
		if _, err := io.ReadFull(in, b); err != nil {
			return err
		}
		left -= int64(len(b))
		comp = enc.EncodeAll(b, comp[:0])
		x.Frames = append(x.Frames, int64(len(comp)))
		if _, err := out.Write(comp); err != nil {
			return err
		}
	}
	zw, err := zstd.NewWriter(nil)
	if err != nil {
		return err
	}
	defer zw.Close()
	var ib strings.Builder
	if err := gob.NewEncoder(&ib).Encode(x); err != nil {
		return err
	}
	tail := zw.EncodeAll([]byte(ib.String()), nil)
	tail = binary.LittleEndian.AppendUint64(tail, uint64(len(tail)))
	if _, err := out.Write(append(tail, packMagic...)); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(out.Name(), name)
}

// concat reads files one after the other. Each must have the size of its entry.
type concat struct {
	dir   string
	files []*entry
	cur   *os.File
	left  int64
}

func (c *concat) Read(p []byte) (int, error) {
	for c.left == 0 {
		c.close()
		if len(c.files) == 0 {
			return 0, io.EOF
		}
		e := c.files[0]
		c.files = c.files[1:]
		if e.Size == 0 {
			continue
		}
		f, err := os.Open(filepath.Join(c.dir, fileName(e.File)))
		if err != nil {
			return 0, err
		}
		c.cur, c.left = f, e.Size
	}
	n, err := c.cur.Read(p[:min(int64(len(p)), c.left)])
	c.left -= int64(n)
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

func (c *concat) close() {
	if c.cur != nil {
		c.cur.Close()
		c.cur = nil
	}
}

func readPackIndex(f *os.File, digest string) (x packIndex, err error) {
	st, err := f.Stat()
	if err != nil {
		return x, err
	}
	bad := errors.New("not a complete pack")
	// Most indexes fit in the first read of the tail.
	tail := make([]byte, min(st.Size(), 1<<20))
	if _, err := f.ReadAt(tail, st.Size()-int64(len(tail))); err != nil && err != io.EOF {
		return x, err
	}
	if len(tail) < 16 || string(tail[len(tail)-8:]) != packMagic {
		return x, bad
	}
	n := binary.LittleEndian.Uint64(tail[len(tail)-16:])
	if n > 512<<20 || int64(n)+16 > st.Size() {
		return x, bad
	}
	b := make([]byte, n)
	if int(n)+16 <= len(tail) {
		copy(b, tail[len(tail)-16-int(n):])
	} else if _, err := f.ReadAt(b, st.Size()-16-int64(n)); err != nil {
		return x, err
	}
	z, err := zstd.NewReader(nil, zstd.WithDecoderMaxMemory(1<<30))
	if err != nil {
		return x, err
	}
	defer z.Close()
	if b, err = z.DecodeAll(b, nil); err != nil {
		return x, err
	}
	if err := gob.NewDecoder(strings.NewReader(string(b))).Decode(&x); err != nil {
		return x, err
	}
	if x.Layer != digest {
		return x, bad
	}
	files, size := contentOf(x.Entries)
	if int64(len(x.Frames)) != (size+frameSize-1)/frameSize {
		return x, bad
	}
	for i := range x.Entries {
		if err := x.Entries[i].check(); err != nil {
			return x, err
		}
	}
	for i, e := range files {
		if e.File != i {
			return x, bad
		}
	}
	sum := int64(n) + 16
	for _, l := range x.Frames {
		if l <= 0 || l > 2*frameSize {
			return x, bad
		}
		sum += l
	}
	if sum != st.Size() {
		return x, bad
	}
	return x, nil
}

// large is a file whose content spans frames.
type large struct {
	f    *os.File
	left atomic.Int64
}

// readPack is extractLayer from the shared cache.
func (s *Store) readPack(ctx context.Context, digest, dir string, charge func(int64) error) (*layerWork, error) {
	f, err := os.Open(s.packName(digest))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	x, err := readPackIndex(f, digest)
	if err != nil {
		return nil, err
	}
	var total int64
	for i := range x.Entries {
		c := x.Entries[i].charge()
		if total += c; c < 0 || total < 0 {
			return nil, errors.New("invalid sizes")
		}
	}
	if err := charge(total); err != nil {
		return nil, err
	}
	files, size := contentOf(x.Entries)
	for i := 0; i < len(files); i += 1000 {
		if err := os.Mkdir(filepath.Join(dir, fmt.Sprintf("%03d", i/1000)), 0o700); err != nil {
			return nil, err
		}
	}
	w := &writer{dir: dir}
	starts := make([]int64, len(files))  // offset of each file in the content
	larges := make([]*large, len(files)) // nil for those inside one frame
	firsts := make([]int, len(x.Frames)) // first file with bytes in each frame
	var off int64
	defer func() {
		for _, l := range larges {
			if l != nil {
				l.f.Close()
			}
		}
	}()
	for i, e := range files {
		starts[i] = off
		if e.Size == 0 {
			if err := w.writeFile(e, strings.NewReader(""), false); err != nil {
				return nil, err
			}
			continue
		}
		a, b := off/frameSize, (off+e.Size-1)/frameSize
		if off%frameSize == 0 {
			firsts[a] = i
		}
		for k := a + 1; k <= b; k++ {
			firsts[k] = i
		}
		off += e.Size
	}

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	type job struct {
		n int
		b []byte
	}
	workers := max(2, min(runtime.NumCPU(), 16))
	jobs := make(chan job, workers)
	var mu sync.Mutex // guards the creation of larges
	open := func(i int) (*large, error) {
		mu.Lock()
		defer mu.Unlock()
		if larges[i] == nil {
			out, err := os.OpenFile(filepath.Join(dir, fileName(i)), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				return nil, err
			}
			if err := out.Truncate(files[i].Size); err != nil { // see copySparse
				out.Close()
				return nil, err
			}
			larges[i] = &large{f: out}
			larges[i].left.Store(files[i].Size)
		}
		return larges[i], nil
	}
	frame := func(z *zstd.Decoder, n int, comp, raw []byte) error {
		at := int64(n) * frameSize
		raw, err := z.DecodeAll(comp, raw[:0])
		if err != nil {
			return err
		}
		if int64(len(raw)) != min(frameSize, size-at) {
			return errors.New("frame of the wrong size")
		}
		for i := firsts[n]; i < len(files) && starts[i] < at+int64(len(raw)); i++ {
			e := files[i]
			if e.Size == 0 {
				continue
			}
			from, to := max(starts[i], at), min(starts[i]+e.Size, at+int64(len(raw)))
			b := raw[from-at : to-at]
			if int64(len(b)) == e.Size {
				if err := w.writeFile(e, bytes.NewReader(b), false); err != nil {
					return err
				}
				continue
			}
			l, err := open(i)
			if err != nil {
				return err
			}
			if !allZero(b) {
				if _, err := l.f.WriteAt(b, from-starts[i]); err != nil {
					return err
				}
			}
			if l.left.Add(-int64(len(b))) == 0 {
				if err := setMeta(int(l.f.Fd()), e); err != nil {
					return err
				}
				l.f.Close()
			}
		}
		return nil
	}
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			z, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(2*frameSize))
			if err != nil {
				cancel(err)
				return
			}
			defer z.Close()
			raw := make([]byte, 0, frameSize)
			for j := range jobs {
				if ctx.Err() != nil {
					continue
				}
				if err := frame(z, j.n, j.b, raw); err != nil {
					cancel(err)
				}
			}
		})
	}
	// One sequential reader: the mount reads ahead, and random reads of it are slow.
	for n, l := range x.Frames {
		b := make([]byte, l)
		if _, err := io.ReadFull(f, b); err != nil {
			cancel(err)
		}
		if ctx.Err() != nil {
			break
		}
		jobs <- job{n, b}
	}
	close(jobs)
	wg.Wait()
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	return &layerWork{index: x.Entries, skipped: x.Skipped}, nil
}

// ---- manifests and configs, verified by digest

func (s *Store) sharedBlob(digest string) []byte {
	if s.opt.Shared == "" {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(s.opt.Shared, "blobs", strings.TrimPrefix(digest, "sha256:")))
	if err != nil || digestOf(b) != digest {
		return nil
	}
	return b
}

func (s *Store) shareBlob(digest string, b []byte) {
	if s.opt.Shared == "" {
		return
	}
	dir := filepath.Join(s.opt.Shared, "blobs")
	name := filepath.Join(dir, strings.TrimPrefix(digest, "sha256:"))
	if _, err := os.Stat(name); err == nil {
		return
	}
	os.MkdirAll(dir, 0o755)
	if err := os.WriteFile(name, b, 0o644); err != nil { // a torn write fails its digest later
		s.opt.Log("shared cache: %v", err)
	}
}
