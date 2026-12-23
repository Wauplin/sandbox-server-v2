package images

import (
	"archive/tar"
	"bufio"
	"bytes"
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
	"time"

	"github.com/klauspost/compress/gzip"
	"github.com/klauspost/compress/zstd"
	"golang.org/x/sys/unix"
)

// A layer is stored flat: the content of its regular files goes to numbered
// files (f/<n/1000>/<n>), and every name, link and mode goes to an index. No
// path of the archive ever reaches the host's file system here, so there is
// nothing to escape from. tree.go turns indexes into a rootfs.

// entry is one member of a layer archive, in archive order.
type entry struct {
	Path  string // cleaned, relative; "" is the root
	Type  byte   // tar.Type*, regular files are always tar.TypeReg
	Mode  uint32 // 07777 bits
	UID   uint32
	GID   uint32
	MTime int64 // ns
	Link  string
	File  int // number of the content file
	Size  int64
	Xattr map[string]string
}

// charge is what an entry counts for in the size limit: its content, and its
// place in the index, which is memory.
func (e *entry) charge() int64 {
	meta := 128 + len(e.Path) + len(e.Link)
	for k, v := range e.Xattr {
		meta += len(k) + len(v)
	}
	return e.Size + int64(meta)*metaCharge
}

func (e *entry) isFile() bool { return e.Type == tar.TypeReg }

// check refuses what tree.go must not see. An entry comes from an archive, or
// from a pack in a bucket.
func (e *entry) check() error {
	if p, err := cleanPath(e.Path); err != nil || p != e.Path {
		return fmt.Errorf("invalid path %.100q", e.Path)
	}
	bad := func(what string) error { return fmt.Errorf("%.100q: invalid %s", e.Path, what) }
	switch e.Type {
	case tar.TypeReg, tar.TypeDir, tar.TypeFifo:
	case tar.TypeLink:
		if p, err := cleanPath(e.Link); err != nil || p != e.Link || p == "" {
			return bad("hard link")
		}
	case tar.TypeSymlink: // any text is a valid target, the host never follows it
		if e.Link == "" || len(e.Link) >= maxPath || strings.IndexByte(e.Link, 0) >= 0 {
			return bad("symlink")
		}
	default:
		return bad("type")
	}
	if e.Path == "" && e.Type != tar.TypeDir {
		return errors.New("the archive replaces its root")
	}
	if e.UID == 1<<32-1 || e.GID == 1<<32-1 { // -1 means "keep" to chown
		return bad("owner")
	}
	if e.Size < 0 || e.Mode&^0o7777 != 0 {
		return bad("size or mode")
	}
	for k := range e.Xattr {
		if !keepXattr(k) {
			return bad("attribute")
		}
	}
	return nil
}

const (
	maxPath    = 4096
	maxDepth   = 512
	smallFile  = 256 << 10
	metaCharge = 64 // bytes of the size limit per byte of index
)

func fileName(n int) string { return fmt.Sprintf("%03d/%d", n/1000, n) }

// cleanPath normalises a name of an archive. ".." is refused instead of
// resolved: no real image needs it.
func cleanPath(p string) (string, error) {
	if len(p) > maxPath || strings.IndexByte(p, 0) >= 0 {
		return "", fmt.Errorf("invalid path %.100q", p)
	}
	var out []string
	for _, c := range strings.Split(p, "/") {
		switch {
		case c == "" || c == ".":
		case c == "..":
			return "", fmt.Errorf("path %.100q holds ..", p)
		case len(c) > 255:
			return "", fmt.Errorf("name too long in %.100q", p)
		default:
			out = append(out, c)
		}
	}
	if len(out) > maxDepth {
		return "", fmt.Errorf("path %.100q is too deep", p)
	}
	return strings.Join(out, "/"), nil
}

// keepXattr: user.* and file capabilities. security.* labels and trusted.*
// belong to the machine that built the image, *.overlay.* would change how the
// host's overlayfs reads the file.
func keepXattr(k string) bool {
	return k == "security.capability" || strings.HasPrefix(k, "user.") && !strings.HasPrefix(k, "user.overlay.")
}

func decompress(r io.Reader) (io.Reader, func(), error) {
	br := bufio.NewReaderSize(r, 1<<20)
	magic, err := br.Peek(4)
	if err != nil && err != io.EOF {
		return nil, nil, err
	}
	switch {
	case bytes.HasPrefix(magic, []byte{0x1f, 0x8b}):
		z, err := gzip.NewReader(br)
		return z, func() {}, err
	case bytes.Equal(magic, []byte{0x28, 0xb5, 0x2f, 0xfd}):
		z, err := zstd.NewReader(br, zstd.WithDecoderMaxWindow(128<<20), zstd.WithDecoderMaxMemory(1<<40))
		if err != nil {
			return nil, nil, err
		}
		return z, z.Close, nil
	}
	return br, func() {}, nil
}

// readAhead runs r on its own goroutine, so that decompression and writing
// overlap. The caller must read until an error or call stop.
type readAhead struct {
	full, free chan []byte
	quit       chan struct{}
	done       chan struct{}
	cur, buf   []byte
	err        error
}

func newReadAhead(r io.Reader) *readAhead {
	const n = 8
	a := &readAhead{full: make(chan []byte, n), free: make(chan []byte, n), quit: make(chan struct{}), done: make(chan struct{})}
	for range n {
		a.free <- make([]byte, 512<<10)
	}
	go func() {
		defer close(a.done)
		defer close(a.full)
		for {
			var b []byte
			select {
			case b = <-a.free:
			case <-a.quit:
				return
			}
			b = b[:cap(b)]
			n, err := 0, error(nil)
			for n < len(b) && err == nil {
				var m int
				m, err = r.Read(b[n:])
				n += m
			}
			if n > 0 {
				a.full <- b[:n]
			}
			if err != nil {
				a.err = err
				return
			}
		}
	}()
	return a
}

func (a *readAhead) Read(p []byte) (int, error) {
	if len(a.cur) == 0 {
		if a.buf != nil {
			a.free <- a.buf
			a.buf = nil
		}
		b, ok := <-a.full
		if !ok {
			return 0, a.err
		}
		a.cur, a.buf = b, b
	}
	n := copy(p, a.cur)
	a.cur = a.cur[n:]
	return n, nil
}

func (a *readAhead) stop() {
	close(a.quit)
	for range a.full {
	}
	<-a.done
}

// writer creates content files, small ones on a pool of goroutines.
type writer struct {
	dir  string
	jobs chan func() error
	wg   sync.WaitGroup
	err  atomic.Pointer[error]
}

func newWriter(dir string) *writer {
	w := &writer{dir: dir, jobs: make(chan func() error, 64)}
	for range max(2, min(runtime.NumCPU(), 8)) {
		w.wg.Add(1)
		go func() {
			defer w.wg.Done()
			for f := range w.jobs {
				if w.err.Load() == nil {
					if err := f(); err != nil {
						w.err.CompareAndSwap(nil, &err)
					}
				}
			}
		}()
	}
	return w
}

func (w *writer) failed() error {
	if e := w.err.Load(); e != nil {
		return *e
	}
	return nil
}

func (w *writer) close() error {
	close(w.jobs)
	w.wg.Wait()
	return w.failed()
}

// unprivileged: tests and debugging without root keep the owner of the caller.
var unprivileged = os.Geteuid() != 0

var bufPool = sync.Pool{New: func() any { return make([]byte, smallFile) }}

// writeFile creates content file e.File from r with its final metadata.
func (w *writer) writeFile(e *entry, r io.Reader, sparse bool) error {
	name := filepath.Join(w.dir, fileName(e.File))
	fd, err := unix.Open(name, unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return &os.PathError{Op: "create", Path: name, Err: err}
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	if sparse {
		err = copySparse(f, r, e.Size)
	} else if e.Size > 0 {
		buf := bufPool.Get().([]byte)
		_, err = io.CopyBuffer(struct{ io.Writer }{f}, r, buf)
		bufPool.Put(buf) //nolint:staticcheck
	}
	if err != nil {
		return err
	}
	return setMeta(fd, e)
}

func setMeta(fd int, e *entry) error {
	// chown clears setuid bits and capabilities, so it goes first.
	if !unprivileged {
		if err := unix.Fchown(fd, int(e.UID), int(e.GID)); err != nil {
			return fmt.Errorf("chown %q: %w", e.Path, err)
		}
	}
	if err := unix.Fchmod(fd, e.Mode); err != nil {
		return fmt.Errorf("chmod %q: %w", e.Path, err)
	}
	for k, v := range e.Xattr {
		if err := unix.Fsetxattr(fd, k, []byte(v), 0); err != nil && !unprivileged && err != unix.ENOTSUP {
			return fmt.Errorf("setxattr %s on %q: %w", k, e.Path, err)
		}
	}
	tv := []unix.Timeval{unix.NsecToTimeval(e.MTime), unix.NsecToTimeval(e.MTime)}
	return unix.Futimes(fd, tv)
}

// copySparse skips blocks of zeros instead of writing them.
func copySparse(f *os.File, r io.Reader, size int64) error {
	// First: XFS allocates much more than is written to a file that grows.
	if err := f.Truncate(size); err != nil {
		return err
	}
	buf := bufPool.Get().([]byte)
	defer bufPool.Put(buf) //nolint:staticcheck
	var off int64
	for {
		n, err := io.ReadFull(r, buf)
		if n > 0 && !allZero(buf[:n]) {
			if _, werr := f.WriteAt(buf[:n], off); werr != nil {
				return werr
			}
		}
		off += int64(n)
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if off != size {
		return io.ErrUnexpectedEOF
	}
	return nil
}

func allZero(b []byte) bool {
	return b[0] == 0 && bytes.Equal(b[1:], b[:len(b)-1])
}

// extractLayer reads a compressed layer and writes its content files under
// dir. charge is called with what each entry adds to the size limit; its error
// stops the extraction.
func extractLayer(blob io.Reader, dir string, charge func(int64) error) (index []entry, skipped int, err error) {
	z, closeZ, err := decompress(blob)
	if err != nil {
		return nil, 0, fmt.Errorf("decompress: %w", err)
	}
	defer closeZ()
	ra := newReadAhead(z)
	defer ra.stop()
	w := newWriter(dir)
	defer func() {
		if e := w.close(); err == nil {
			err = e
		}
	}()
	tr := tar.NewReader(ra)
	files := 0
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil && !errors.Is(err, tar.ErrInsecurePath) {
			return nil, 0, fmt.Errorf("tar: %w", err)
		}
		if err := w.failed(); err != nil {
			return nil, 0, err
		}
		e := entry{Type: h.Typeflag, Mode: uint32(h.Mode) & 0o7777, Size: h.Size}
		switch h.Typeflag {
		case tar.TypeXGlobalHeader:
			continue
		case tar.TypeReg, 0, tar.TypeCont, tar.TypeGNUSparse: // 0 is the old regular type
			e.Type = tar.TypeReg
		case tar.TypeLink, tar.TypeSymlink, tar.TypeDir, tar.TypeFifo:
			e.Size = 0
		default: // devices: a Job cannot create them, and /dev is the sandbox's own
			skipped++
			continue
		}
		if e.Path, err = cleanPath(h.Name); err != nil {
			return nil, 0, err
		}
		if h.Uid < 0 || h.Gid < 0 || int64(h.Uid) > 1<<32-1 || int64(h.Gid) > 1<<32-1 {
			return nil, 0, fmt.Errorf("%q: invalid owner %d:%d", e.Path, h.Uid, h.Gid)
		}
		e.UID, e.GID = uint32(h.Uid), uint32(h.Gid)
		e.MTime = clampTime(h.ModTime)
		switch e.Type {
		case tar.TypeLink:
			if e.Link, err = cleanPath(h.Linkname); err != nil {
				return nil, 0, err
			}
		case tar.TypeSymlink:
			e.Link = h.Linkname
		}
		for k, v := range h.PAXRecords {
			if k, ok := strings.CutPrefix(k, "SCHILY.xattr."); ok && keepXattr(k) {
				if e.Xattr == nil {
					e.Xattr = map[string]string{}
				}
				e.Xattr[k] = v
			}
		}
		if err := e.check(); err != nil {
			return nil, 0, err
		}
		if err := charge(e.charge()); err != nil {
			return nil, 0, err
		}
		if e.Type == tar.TypeReg {
			e.File = files
			files++
			if e.File%1000 == 0 {
				if err := os.Mkdir(filepath.Join(dir, fmt.Sprintf("%03d", e.File/1000)), 0o700); err != nil {
					return nil, 0, err
				}
			}
			if e.Size <= smallFile {
				buf := bufPool.Get().([]byte)
				if _, err := io.ReadFull(tr, buf[:e.Size]); err != nil {
					return nil, 0, fmt.Errorf("tar: %q: %w", e.Path, err)
				}
				w.jobs <- func() error {
					defer bufPool.Put(buf) //nolint:staticcheck
					return w.writeFile(&e, bytes.NewReader(buf[:e.Size]), false)
				}
			} else if err := w.writeFile(&e, tr, true); err != nil {
				return nil, 0, fmt.Errorf("%q: %w", e.Path, err)
			}
		}
		index = append(index, e)
	}
	// The end of the stream is what verifies the digest of the blob.
	if _, err := io.Copy(io.Discard, ra); err != nil {
		return nil, 0, err
	}
	if _, err := io.Copy(io.Discard, blob); err != nil {
		return nil, 0, err
	}
	return index, skipped, nil
}

func clampTime(t time.Time) int64 {
	if t.Year() < 1970 || t.Year() > 2200 {
		return 0
	}
	return t.UnixNano()
}

func saveIndex(name string, index []entry) error {
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	bw := bufio.NewWriterSize(f, 1<<20)
	if err := gob.NewEncoder(bw).Encode(index); err != nil {
		return err
	}
	return bw.Flush()
}

func loadIndex(name string) (index []entry, err error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return index, gob.NewDecoder(bufio.NewReaderSize(f, 1<<20)).Decode(&index)
}
