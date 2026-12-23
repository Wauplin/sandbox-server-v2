package images

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// The cache stays within Options.Budget. Free disk space would be the wrong
// measure: a Job sees the disk of its node, not its own limit.
//
// A directory of images/ or layers/ is in use while somebody has a shared flock
// on it: the kernel drops it when its process dies, and other processes see it.
// Eviction takes the exclusive lock, renames the directory into tmp, and
// deletes it in the background.
//
// Space is claimed before it is written. Each process notes its claims in
// tmp/<id>/claims; cacheDir/lock guards them and every rename that changes what
// is counted. It is never held during a download or a deletion, and a pull of a
// cached image does not take it.

// serverFiles is what the server may add to a rootfs: its helper.
const serverFiles = 4 << 20

var (
	errEvicted = errors.New("evicted from the cache meanwhile")
	errFull    = errors.New("image cache is full")
)

func defaultBudget() int64 {
	if mb, err := strconv.ParseInt(os.Getenv("SBX_IMAGE_CACHE_MB"), 10, 64); err == nil && mb > 0 {
		return mb << 20
	}
	return 30 << 30
}

func flock(f *os.File, how int) error {
	for {
		if err := unix.Flock(int(f.Fd()), how); err != unix.EINTR {
			return err
		}
	}
}

// hold keeps a directory of the cache from eviction until the file is closed.
func hold(dir string) (*os.File, error) {
	f, err := os.Open(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, errEvicted
	} else if err != nil {
		return nil, err
	}
	if err := flock(f, unix.LOCK_SH); err != nil {
		f.Close()
		return nil, err
	}
	// It may have been renamed between the two calls.
	ours, err1 := f.Stat()
	now, err2 := os.Stat(dir)
	if err1 != nil || err2 != nil || !os.SameFile(ours, now) {
		f.Close()
		return nil, errEvicted
	}
	return f, nil
}

// Hold returns another hold on an image that is held: each needs its Release.
// A nil Image stands for "none", here and in Release.
func (i *Image) Hold() (*Image, error) {
	if i == nil {
		return nil, nil
	}
	c, err := *i, error(nil)
	if c.held, err = hold(filepath.Dir(i.Rootfs)); err != nil {
		return nil, err
	}
	c.touch()
	return &c, nil
}

// Release allows the eviction of the image, once every other hold is released
// too. Only the first call counts.
func (i *Image) Release() {
	if i != nil && i.held != nil {
		i.touch()
		i.held.Close()
	}
}

// touch notes the last use, which orders evictions.
func (i *Image) touch() {
	now := time.Now()
	os.Chtimes(filepath.Join(filepath.Dir(i.Rootfs), "image.json"), now, now)
}

func blocks(n int64) int64 { return (n + 4095) &^ 4095 }

const inodeSize = 512

// layerDisk is what a stored layer takes on disk.
func layerDisk(index []entry) (n int64) {
	for i := range index {
		e := &index[i]
		n += int64(128 + len(e.Path) + len(e.Link)) // in the index
		if e.isFile() {
			n += inodeSize + blocks(e.Size)
		}
	}
	return blocks(n)
}

// treeDisk is what a rootfs takes besides its layers: directories and symlinks.
func treeDisk(n *node) int64 {
	if !n.isDir() {
		if n.isFile() {
			return 0
		}
		return inodeSize
	}
	size := inodeSize + blocks(1)
	for name, k := range n.kids {
		size += int64(32+len(name)) + treeDisk(k)
	}
	return size
}

// locked runs f alone among all processes.
func (s *Store) locked(f func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, err := os.OpenFile(filepath.Join(s.dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer l.Close()
	if err := flock(l, unix.LOCK_EX); err != nil {
		return err
	}
	return f()
}

func (s *Store) noteClaims() error {
	return os.WriteFile(filepath.Join(s.tmp, "claims"), fmt.Appendf(nil, "%d %d", s.claimed, s.trash), 0o600)
}

// reserve claims n bytes, evicting what is needed. The caller settles them.
func (s *Store) reserve(ctx context.Context, n int64) error {
	for swept := false; ; swept = true {
		s.mu.Lock()
		ok := s.pending+n <= s.claimed
		if ok {
			s.pending += n
		}
		s.mu.Unlock()
		if ok {
			return nil
		}
		ok, err := s.claim(n)
		if ok || err != nil && (swept || !errors.Is(err, errFull)) {
			return err
		}
		s.sweep() // what dead processes left counts too
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond): // for deletions
		}
	}
}

// settle ends the reservation *n, with the rename that makes its files count
// as part of the cache, if any.
func (s *Store) settle(n *int64, rename func() error) error {
	if *n == 0 && rename == nil {
		return nil
	}
	return s.locked(func() error {
		if rename != nil {
			if err := rename(); err != nil {
				return err
			}
		}
		s.pending -= *n
		*n = 0
		s.claimed = s.pending
		return s.noteClaims()
	})
}

// claim is the slow path of reserve. It returns false when deletions that go
// on will make enough room.
func (s *Store) claim(n int64) (ok bool, err error) {
	err = s.locked(func() error {
		b, err := s.inventory()
		if err != nil {
			return err
		}
		step := s.opt.Budget / 512 // claimed ahead, to come here less often
		grow := s.pending + n - s.claimed
		over := b.used + grow - s.opt.Budget
		if over+step > b.trash {
			freed, err := s.evict(b, over+step-b.trash)
			if err != nil {
				return err
			}
			b.trash += freed
		}
		switch {
		case over <= 0:
			grow += min(step, -over)
		case over > b.trash:
			return fmt.Errorf("%w: what is left of its %d images is in use (budget: %d MiB)", errFull, len(b.images), s.opt.Budget>>20)
		default:
			return nil
		}
		ok = true
		s.pending += n
		s.claimed += grow
		return s.noteClaims()
	})
	return ok && err == nil, err
}

type inventory struct {
	used   int64 // everything: images, layers, claims, trash
	trash  int64 // the part being deleted
	images []*Image
	layers map[string]int64 // size
	refs   map[string]int   // images that use a layer
}

func (s *Store) inventory() (*inventory, error) {
	b := &inventory{layers: map[string]int64{}, refs: map[string]int{}}
	list := func(kind string, f func(name string)) error {
		es, err := os.ReadDir(filepath.Join(s.dir, kind))
		for _, e := range es {
			f(e.Name())
		}
		return err
	}
	err1 := list("images", func(name string) {
		img := s.seenImages[name]
		if img == nil {
			var err error
			if img, err = s.load(name); err != nil {
				return
			}
			s.seenImages[name] = img
		}
		b.images = append(b.images, img)
		b.used += img.Disk
		for _, l := range img.Layers {
			b.refs[l]++
		}
	})
	err2 := list("layers", func(name string) {
		size, ok := s.seenLayers[name]
		if !ok { // from another process
			index, _ := loadIndex(filepath.Join(s.dir, "layers", name, "index"))
			size = layerDisk(index)
			s.seenLayers[name] = size
		}
		b.layers[name] = size
		b.used += size
	})
	err3 := list("tmp", func(name string) {
		var claimed, trash int64
		raw, _ := os.ReadFile(filepath.Join(s.dir, "tmp", name, "claims"))
		fmt.Sscan(string(raw), &claimed, &trash)
		b.used += claimed + trash
		b.trash += trash
	})
	return b, errors.Join(err1, err2, err3)
}

// evict moves away at least need bytes that nobody holds, if there are as many:
// layers without an image, then the images used least recently.
func (s *Store) evict(b *inventory, need int64) (freed int64, err error) {
	batch, err := os.MkdirTemp(s.tmp, "evicted")
	if err != nil {
		return 0, err
	}
	take := func(kind, name string, size int64) bool {
		dir := filepath.Join(s.dir, kind, name)
		f, err := os.Open(dir)
		if err != nil {
			return false
		}
		defer f.Close()
		if flock(f, unix.LOCK_EX|unix.LOCK_NB) != nil || os.Rename(dir, filepath.Join(batch, kind+"-"+name)) != nil {
			return false
		}
		freed += size
		return true
	}
	for l, size := range b.layers {
		if freed < need && b.refs[l] == 0 {
			take("layers", l, size)
		}
	}
	used := map[*Image]time.Time{}
	for _, img := range b.images {
		if st, err := os.Stat(filepath.Join(s.imageDir(img.Digest), "image.json")); err == nil {
			used[img] = st.ModTime()
		}
	}
	slices.SortFunc(b.images, func(x, y *Image) int { return used[x].Compare(used[y]) })
	left := b.images[:0:0]
	for _, img := range b.images {
		if freed >= need || !take("images", strings.TrimPrefix(img.Digest, "sha256:"), img.Disk) {
			left = append(left, img)
			continue
		}
		s.opt.Log("evicted %s, last used %v ago", img.Digest, time.Since(used[img]).Round(time.Second))
		for _, l := range img.Layers {
			if b.refs[l]--; b.refs[l] == 0 {
				take("layers", l, b.layers[l])
			}
		}
	}
	b.images = left
	if freed == 0 {
		return 0, os.Remove(batch)
	}
	s.trash += freed
	s.discard(batch, freed)
	return freed, s.noteClaims()
}

// discard deletes batches in order: the files of a layer only go with the last
// rootfs that links to them, which is in the same batch or an earlier one.
func (s *Store) discard(batch string, size int64) {
	previous, done := s.discarded, make(chan struct{})
	s.discarded = done
	s.bg.Go(func() {
		defer close(done)
		if previous != nil {
			<-previous
		}
		start := time.Now()
		failed := removeAll(batch)
		s.opt.Log("deleted %d MiB in %v", size>>20, time.Since(start).Round(time.Millisecond))
		err := s.locked(func() error {
			s.trash -= size
			if failed != nil { // still there: count it for good
				s.pending += size
				s.claimed += size
			}
			return s.noteClaims()
		})
		if err = errors.Join(failed, err); err != nil {
			s.opt.Log("eviction: %v", err)
		}
	})
}
