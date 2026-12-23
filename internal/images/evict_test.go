package images

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func budget(mb int64) func(*Options) {
	return func(o *Options) { o.Budget, o.TagTTL = mb<<20, time.Hour }
}

// blob is a layer with one file of mb MiB, that no other name shares.
func blob(name string, mb int) []byte {
	return layer(m{name: name, body: strings.Repeat(name+strings.Repeat("-", 64-len(name)), mb<<14)})
}

func pull(t testing.TB, s *Store, ref string) *Image {
	t.Helper()
	img, err := s.Pull(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func cached(i *Image) bool { _, err := os.Stat(i.Rootfs); return err == nil }

// du is what the directory takes on disk, each hard link once.
func du(dir string) (n int64) {
	seen := map[uint64]bool{}
	filepath.WalkDir(dir, func(p string, _ fs.DirEntry, _ error) error {
		var st unix.Stat_t
		if unix.Lstat(p, &st) == nil && !seen[st.Ino] {
			seen[st.Ino] = true
			n += st.Blocks * 512
		}
		return nil
	})
	return n
}

func TestEvictsLeastRecentlyUsed(t *testing.T) {
	r, dir := newRegistry(t), t.TempDir()
	s := open(t, dir, budget(50)) // an image counts 4 MiB more than its files
	base := blob("base", 4)
	a, b, c := r.image("a", base, blob("a", 8)), r.image("b", base, blob("b", 8)), r.image("c", blob("c", 8))
	ia, ib := pull(t, s, a), pull(t, s, b)
	ib.Release()
	ia.Release() // used last
	ic := pull(t, s, c)
	id := pull(t, s, r.image("d", blob("d", 8)))
	if !cached(ia) || cached(ib) || !cached(ic) || !cached(id) {
		t.Fatal(cached(ia), cached(ib), cached(ic), cached(id))
	}
	s.Flush()
	if ls, _ := os.ReadDir(filepath.Join(dir, "layers")); len(ls) != 4 { // base stays for a
		t.Errorf("%d layers", len(ls))
	}
	if n := du(dir); n > 50<<20 {
		t.Errorf("%d bytes on disk", n)
	}
	ib = pull(t, s, b) // comes back, at the expense of a
	if cached(ia) || !strings.HasPrefix(list(t, ib.Rootfs), ". 755 dir\nb 644") {
		t.Error("b did not replace a")
	}
	if n := r.gets[digestOf(base)]; n != 1 {
		t.Errorf("the shared layer was downloaded %d times", n)
	}
}

func TestHeldImagesStay(t *testing.T) {
	r, dir := newRegistry(t), t.TempDir()
	s, other := open(t, dir, budget(30)), open(t, dir, budget(30)) // the second acts as another process
	a, b := pull(t, s, r.image("a", blob("a", 8))), r.image("b", blob("b", 16))
	snapshot, err := a.Hold()
	if err != nil {
		t.Fatal(err)
	}
	a.Release()
	a.Release() // does not count twice
	for _, s := range []*Store{s, other} {
		if _, err := s.Pull(context.Background(), b); !errors.Is(err, errFull) {
			t.Fatalf("want a full cache, got %v", err)
		}
		if s.pending != 0 || !cached(a) {
			t.Fatalf("%d bytes still reserved, cached: %v", s.pending, cached(a))
		}
	}
	snapshot.Release()
	pull(t, other, b)
	if cached(a) {
		t.Error("a is still there")
	}
	if _, err := a.Hold(); !errors.Is(err, errEvicted) {
		t.Errorf("held an evicted image: %v", err)
	}
}

func TestCrashedEviction(t *testing.T) {
	r, dir := newRegistry(t), t.TempDir()
	s := open(t, dir, budget(40))
	ref := r.image("a", blob("a", 8))
	a := pull(t, s, ref)
	a.Release()
	// Another process died after it moved the image, before its layer.
	dead := filepath.Join(dir, "tmp", "dead")
	os.MkdirAll(filepath.Join(dead, "evicted1"), 0o700)
	os.WriteFile(filepath.Join(dead, "lock"), nil, 0o600)
	os.WriteFile(filepath.Join(dead, "claims"), []byte("0 20000000"), 0o600)
	if err := os.Rename(filepath.Dir(a.Rootfs), filepath.Join(dead, "evicted1", "images-a")); err != nil {
		t.Fatal(err)
	}
	pull(t, s, ref)
	if n := r.gets[digestOf(blob("a", 8))]; n != 1 {
		t.Errorf("layer downloaded %d times", n)
	}
	pull(t, s, r.image("b", blob("b", 16))) // needs the room of the dead process
	if _, err := os.Stat(dead); err == nil {
		t.Error("left behind")
	}
}

// Two stores on one directory replace five images in a cache with room for
// four, while their users check the files they hold.
func TestEvictionUnderLoad(t *testing.T) {
	const mb = 52
	r, dir := newRegistry(t), t.TempDir()
	stores := []*Store{open(t, dir, budget(mb)), open(t, dir, budget(mb))}
	base := blob("base", 4)
	refs := []string{}
	for i := range 5 {
		refs = append(refs, r.image(fmt.Sprint("i", i), base, blob(fmt.Sprint("i", i), 8)))
	}
	stop, sampled := make(chan struct{}), make(chan int64)
	go func() {
		var most int64
		for {
			select {
			case <-stop:
				sampled <- most
				return
			case <-time.After(5 * time.Millisecond):
				most = max(most, du(dir))
			}
		}
	}()
	var wg sync.WaitGroup
	for u := range 3 { // each holds one image at a time: there is always room
		wg.Go(func() {
			for range 25 {
				i := rand.IntN(len(refs))
				img, err := stores[u%2].Pull(context.Background(), refs[i])
				if err != nil {
					t.Error(err)
					return
				}
				time.Sleep(time.Duration(rand.IntN(5)) * time.Millisecond)
				b, err := os.ReadFile(fmt.Sprintf("%s/i%d", img.Rootfs, i))
				if err != nil || len(b) != 8<<20 || !strings.HasPrefix(string(b), fmt.Sprintf("i%d-", i)) {
					t.Errorf("image %d: %d bytes, %v", i, len(b), err)
				}
				if _, err := os.Stat(img.Rootfs + "/base"); err != nil {
					t.Error(err)
				}
				img.Release()
			}
		})
	}
	wg.Wait()
	close(stop)
	most := <-sampled
	t.Logf("at most %d MiB on disk", most>>20)
	if most > mb<<20 {
		t.Error("over the budget")
	}
	for _, s := range stores {
		s.Flush()
		if s.pending != 0 || s.trash != 0 {
			t.Errorf("not settled: %d %d", s.pending, s.trash)
		}
	}
}
