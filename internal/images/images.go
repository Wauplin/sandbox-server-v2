// Package images turns a registry reference into a rootfs directory, without
// mounts, namespaces or a container runtime.
//
//	cacheDir/layers/<digest>/{index,f/…}   content of each layer, shared by images
//	cacheDir/images/<digest>/{image.json,rootfs/}   hard links to the layers
//	cacheDir/refs/<hash>.json              last digest seen for a tag
//	cacheDir/tmp/<id>/                     work in progress, committed by rename
//
// The images used least recently are deleted to keep the cache within a budget,
// see evict.go.
//
// A rootfs must only be served read-only: its files are the ones of every
// other image that holds the same layer. Its content is untrusted: read it from
// the host with Image.Open, never with os.Open, which follows its symlinks.
package images

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

// Image is a pulled image. The slices and strings come from its config.
type Image struct {
	Rootfs     string    `json:"-"`
	Env        []string  `json:"env,omitempty"`
	WorkingDir string    `json:"working_dir,omitempty"`
	User       string    `json:"user,omitempty"` // name or id, optionally ":group"
	Entrypoint []string  `json:"entrypoint,omitempty"`
	Cmd        []string  `json:"cmd,omitempty"`
	Created    time.Time `json:"created"` // zero: not said
	Digest     string    `json:"digest"`  // of the linux/amd64 manifest
	Files      int64     `json:"files"`
	Compressed int64     `json:"compressed"`        // bytes to download without a cache
	Skipped    int       `json:"skipped,omitempty"` // archive members left out: device nodes
	Layers     []string  `json:"layers"`            // names in the cache, each once
	Disk       int64     `json:"disk"`              // bytes the rootfs takes besides its layers

	held *os.File // see hold
}

// Open opens a regular file of the image, resolving symlinks inside it.
func (i *Image) Open(name string) (*os.File, error) {
	root, err := unix.Open(i.Rootfs, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(root)
	fd, err := unix.Openat2(root, name, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NONBLOCK,
		Resolve: unix.RESOLVE_IN_ROOT | unix.RESOLVE_NO_MAGICLINKS,
	})
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: name, Err: err}
	}
	f := os.NewFile(uintptr(fd), name)
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		f.Close()
		return nil, &os.PathError{Op: "open", Path: name, Err: errors.New("not a regular file")}
	}
	return f, nil
}

// Options of a Store. The zero value is ready to use.
type Options struct {
	// Credentials returns the login for a registry host such as "docker.io" or
	// "ghcr.io". They are sent to that registry and its token server only.
	Credentials func(host string) (user, password string)
	// Mirrors are base URLs tried when a registry fails or limits the rate.
	// Default: mirror.gcr.io for docker.io. An empty map disables them.
	Mirrors map[string][]string
	// MaxSize bounds what an image may write, in bytes (default 30 GiB: a small
	// Job has 50 GB of disk, and going over kills it).
	MaxSize int64
	// Budget bounds the cache on disk, in bytes (default: SBX_IMAGE_CACHE_MB, or
	// 30 GiB, which leaves 20 GB of a small Job to its sandboxes and snapshots).
	Budget int64
	// Shared is a directory that outlives the Job, normally on a mounted bucket:
	// layers found there are not downloaded from the registry, and pulled ones
	// are added in the background unless SharedReadOnly is set. Whoever writes
	// to it controls the content of the images.
	Shared         string
	SharedReadOnly bool
	// AllowPrivate accepts registries on private addresses, and plain http for
	// localhost. Leave it off when references come from users.
	AllowPrivate bool
	// TagTTL is how long a cached image serves its tag without asking the
	// registry whether the tag moved. Default 0: ask each time.
	TagTTL time.Duration
	// Log, when set, receives timings.
	Log func(format string, args ...any)
}

// Store is a cache directory. It is safe for concurrent use, also by several
// processes.
type Store struct {
	dir, tmp string
	lock     *os.File // held while this process lives: marks tmp as in use
	opt      Options
	remote   func(reference) *remote
	images   flight[*Image]
	layers   flight[*layerWork]
	slots    chan struct{} // layers extracted at once

	mu         sync.Mutex // guards the rest of this block, see evict.go
	pending    int64      // bytes reserved by work in progress
	claimed    int64      // bytes other processes know of, at least pending
	trash      int64      // bytes evicted and not deleted yet
	discarded  chan struct{}
	seenImages map[string]*Image // by name; content never changes
	seenLayers map[string]int64  // size on disk

	bg       sync.WaitGroup // writes to the shared cache, deletions
	bgSlots  chan struct{}
	bgCtx    context.Context
	bgCancel context.CancelFunc
}

const (
	maxConns  = 16 // downloads at once, over all layers and images
	maxLayers = 6
	window    = 8 // parts of a layer in flight or waiting: 64 MB of memory
)

// sharedMin is the size of the smallest layers kept in the shared cache. Below
// it a registry is as fast as a bucket, and downloading layers is not what
// registries limit. A variable for tests.
var sharedMin int64 = 32 << 20

// Open prepares cacheDir and removes what crashed pulls left behind.
func Open(cacheDir string, opt Options) (*Store, error) {
	dir, err := filepath.Abs(cacheDir)
	if err != nil {
		return nil, err
	}
	for _, d := range []string{"", "layers", "images", "refs", "tmp"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			return nil, err
		}
	}
	if opt.MaxSize == 0 {
		opt.MaxSize = 30 << 30
	}
	if opt.Budget == 0 {
		opt.Budget = defaultBudget()
	}
	opt.MaxSize = min(opt.MaxSize, opt.Budget)
	if opt.Mirrors == nil {
		opt.Mirrors = map[string][]string{"docker.io": {"https://mirror.gcr.io"}}
	}
	if opt.Log == nil {
		opt.Log = func(string, ...any) {}
	}
	s := &Store{dir: dir, opt: opt, slots: make(chan struct{}, maxLayers), bgSlots: make(chan struct{}, max(1, runtime.NumCPU()/2)),
		seenImages: map[string]*Image{}, seenLayers: map[string]int64{}}
	s.bgCtx, s.bgCancel = context.WithCancel(context.Background())
	if err := s.claimTmp(); err != nil {
		return nil, err
	}
	client, conns := newHTTPClient(opt.AllowPrivate), make(chan struct{}, maxConns)
	s.remote = func(r reference) *remote {
		base := "https://" + r.host
		if r.host == "docker.io" {
			base = "https://registry-1.docker.io"
		} else if h := strings.Split(r.host, ":")[0]; opt.AllowPrivate && (h == "localhost" || h == "127.0.0.1") {
			base = "http://" + r.host
		}
		src := &source{http: client, base: base, repo: r.repo}
		if opt.Credentials != nil {
			src.user, src.pass = opt.Credentials(r.host)
		}
		rem := &remote{sources: []*source{src}, conns: conns}
		for _, m := range opt.Mirrors[r.host] {
			rem.sources = append(rem.sources, &source{http: client, base: strings.TrimSuffix(m, "/"), repo: r.repo})
		}
		return rem
	}
	return s, nil
}

// sweep removes the temporary files of dead processes.
func (s *Store) sweep() error {
	root := filepath.Join(s.dir, "tmp")
	old, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, d := range old {
		p := filepath.Join(root, d.Name())
		if f, err := os.Open(filepath.Join(p, "lock")); err == nil {
			err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
			f.Close()
			if err != nil {
				continue // its process is alive
			}
		} else if st, err := d.Info(); err == nil && time.Since(st.ModTime()) < time.Minute {
			continue // being created
		}
		if err := removeAll(p); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) claimTmp() error {
	err := s.sweep()
	if err != nil {
		return err
	}
	if s.tmp, err = os.MkdirTemp(filepath.Join(s.dir, "tmp"), ""); err != nil {
		return err
	}
	if s.lock, err = os.Create(filepath.Join(s.tmp, "lock")); err != nil {
		return err
	}
	return unix.Flock(int(s.lock.Fd()), unix.LOCK_EX|unix.LOCK_NB)
}

// Flush waits until the shared cache holds every layer pulled so far, and
// evicted images are deleted.
func (s *Store) Flush() { s.bg.Wait() }

// Close stops writes to the shared cache and removes this process's temporary files. Images stay.
func (s *Store) Close() error {
	s.bgCancel()
	s.bg.Wait()
	s.lock.Close()
	return removeAll(s.tmp)
}

var (
	defaultMu     sync.Mutex
	defaultStores = map[string]*Store{}
)

// Pull downloads ref (linux/amd64) into cacheDir and returns its rootfs, with
// default options. Concurrent calls for the same image or layers share the work.
func Pull(ctx context.Context, ref, cacheDir string) (*Image, error) {
	dir, err := filepath.Abs(cacheDir)
	if err != nil {
		return nil, err
	}
	defaultMu.Lock()
	s := defaultStores[dir]
	if s == nil {
		if s, err = Open(dir, Options{}); err == nil {
			defaultStores[dir] = s
		}
	}
	defaultMu.Unlock()
	if err != nil {
		return nil, err
	}
	return s.Pull(ctx, ref)
}

// Pull is the package's Pull with the options of the store.
//
// A digest that is cached needs no network. A tag is resolved (see TagTTL); when the
// registry cannot be reached or limits the rate, the last digest seen for it is
// used if that image is cached.
//
// The image is held: it stays in the cache until its Release. When images in
// use leave no room for this one, Pull fails.
func (s *Store) Pull(ctx context.Context, ref string) (*Image, error) {
	r, err := parseRef(ref)
	if err != nil {
		return nil, err
	}
	for range 5 { // again if the image, or a layer it needs, was evicted before we held it
		var img *Image
		img, err = s.images.do(ctx, r.String(), func(ctx context.Context) (*Image, error) { return s.pull(ctx, r) })
		if err == nil {
			img, err = img.Hold() // a copy: callers may change theirs
		}
		if err == nil {
			return img, nil
		}
		if !errors.Is(err, errEvicted) {
			break
		}
	}
	return nil, fmt.Errorf("pull %s: %w", r, err)
}

func (s *Store) pull(ctx context.Context, r reference) (*Image, error) {
	start := time.Now()
	rem := s.remote(r)
	// refs maps what the reference named (often an index of platforms) to the
	// linux/amd64 manifest.
	refFile := filepath.Join(s.dir, "refs", strings.TrimPrefix(digestOf([]byte(r.String())), "sha256:")+".json")
	var known struct{ Ref, Top, Manifest string }
	if b, err := os.ReadFile(refFile); err == nil && json.Unmarshal(b, &known) == nil && digestRE.MatchString(known.Manifest) {
		if img, err := s.load(known.Manifest); err == nil {
			if r.digest != "" {
				return img, nil
			}
			if st, err := os.Stat(refFile); err == nil && time.Since(st.ModTime()) < s.opt.TagTTL {
				return img, nil
			}
			top, err := rem.head(ctx, r.tag)
			if err == nil && top == known.Top {
				now := time.Now()
				os.Chtimes(refFile, now, now) // checked now, see TagTTL
				return img, nil
			}
			if err != nil && ctx.Err() == nil && retryable(err) {
				s.opt.Log("%s: cannot check for a newer image, using the cached one: %v", r, err)
				return img, nil
			}
		}
	}

	want := r.digest
	if want == "" {
		want = r.tag
		if s.opt.Shared != "" { // the shared cache is by digest
			if d, err := rem.head(ctx, r.tag); err == nil {
				want = d
			}
		}
	}
	body, top, err := s.manifest(ctx, rem, want)
	if err != nil {
		return nil, err
	}
	m, err := parseManifest(body)
	if err != nil {
		return nil, err
	}
	digest := top
	if len(m.Manifests) > 0 {
		if digest, err = pickPlatform(m.Manifests); err != nil {
			return nil, err
		}
		if body, _, err = s.manifest(ctx, rem, digest); err != nil {
			return nil, err
		}
		if m, err = parseManifest(body); err != nil {
			return nil, err
		}
		if len(m.Manifests) > 0 {
			return nil, errors.New("nested image index")
		}
	}
	s.opt.Log("manifest %s: %d layers, %v", digest, len(m.Layers), time.Since(start).Round(time.Millisecond))

	img, err := s.load(digest)
	if err != nil {
		// Two tags of one image: build it once.
		img, err = s.images.do(ctx, digest, func(ctx context.Context) (*Image, error) { return s.build(ctx, rem, digest, m) })
		if err != nil {
			return nil, err
		}
	}
	known.Ref, known.Top, known.Manifest = r.String(), top, digest
	b, _ := json.Marshal(known)
	return img, s.writeAtomic(refFile, b)
}

// manifest is remote.manifest through the shared cache.
func (s *Store) manifest(ctx context.Context, rem *remote, ref string) ([]byte, string, error) {
	if b := s.sharedBlob(ref); b != nil {
		return b, ref, nil
	}
	b, digest, err := rem.manifest(ctx, ref)
	if err == nil {
		s.share(func() { s.shareBlob(digest, b) })
	}
	return b, digest, err
}

// share runs f in the background if this store fills its shared cache.
func (s *Store) share(f func()) {
	if s.opt.Shared == "" || s.opt.SharedReadOnly {
		return
	}
	s.bg.Go(func() {
		s.bgSlots <- struct{}{}
		defer func() { <-s.bgSlots }()
		if s.bgCtx.Err() == nil {
			f()
		}
	})
}

func pickPlatform(ms []descriptor) (string, error) {
	var have []string
	best := ""
	for _, d := range ms {
		p := d.Platform
		if p == nil {
			continue
		}
		if p.OS == "linux" && p.Architecture == "amd64" {
			if p.Variant == "" || p.Variant == "v1" {
				return d.Digest, nil
			}
			if best == "" && p.Variant == "v2" { // every Job host has it
				best = d.Digest
			}
		}
		have = append(have, fmt.Sprintf("%.20s/%.20s%.20s", p.OS, p.Architecture, p.Variant))
	}
	if best == "" {
		return "", fmt.Errorf("no linux/amd64 image, only %.300q", have)
	}
	return best, nil
}

func (s *Store) imageDir(digest string) string {
	return filepath.Join(s.dir, "images", strings.TrimPrefix(digest, "sha256:"))
}

func (s *Store) load(digest string) (*Image, error) {
	dir := s.imageDir(digest)
	b, err := os.ReadFile(filepath.Join(dir, "image.json"))
	if err != nil {
		return nil, err
	}
	img := &Image{}
	if err := json.Unmarshal(b, img); err != nil {
		return nil, err
	}
	img.Rootfs = filepath.Join(dir, "rootfs")
	return img, nil
}

func (s *Store) writeAtomic(name string, b []byte) error {
	f, err := os.CreateTemp(s.tmp, "file")
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), name)
}

// layerWork is a layer being fetched, or fetched.
type layerWork struct {
	dir     string
	index   []entry
	skipped int
}

func (s *Store) build(ctx context.Context, rem *remote, digest string, m manifest) (*Image, error) {
	start := time.Now()
	img := &Image{Digest: digest}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	var wg sync.WaitGroup
	run := func(f func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := f(); err != nil {
				cancel(err) // the first error wins and stops the others
			}
		}()
	}
	run(func() error {
		b := s.sharedBlob(m.Config.Digest)
		if b == nil {
			var err error
			if b, err = rem.smallBlob(ctx, m.Config); err != nil {
				return err
			}
			s.share(func() { s.shareBlob(m.Config.Digest, b) })
		}
		return img.setConfig(b)
	})

	// Layers overlap: each may start before the ones below it are done, only
	// the merge below follows their order. An image may name a layer twice.
	layers := make([]*layerWork, len(m.Layers))
	charges := make([]*atomic.Int64, len(m.Layers))
	holds := make([]*os.File, len(m.Layers))
	defer func() {
		for _, h := range holds {
			h.Close() // nil is fine
		}
	}()
	first := map[string]int{}
	for i, d := range m.Layers {
		img.Compressed += d.Size
		if _, dup := first[d.Digest]; dup {
			continue
		}
		first[d.Digest] = i
		img.Layers = append(img.Layers, strings.TrimPrefix(d.Digest, "sha256:"))
		c := s.layers.join(ctx, d.Digest, func(ctx context.Context, charged *atomic.Int64) (*layerWork, error) {
			return s.layer(ctx, rem, d, charged)
		})
		charges[i] = &c.charged
		run(func() (err error) {
			if layers[i], err = c.wait(ctx); err == nil {
				holds[i], err = hold(layers[i].dir)
			}
			return err
		})
	}
	// The size limit is on the sum of the layers, which other pulls may share.
	watch := make(chan struct{})
	go func() {
		t := time.NewTicker(50 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-watch:
				return
			case <-t.C:
				if s.total(charges) > s.opt.MaxSize {
					cancel(s.tooLarge())
				}
			}
		}
	}()
	wg.Wait()
	close(watch)
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	fetched := time.Now()

	root := newDir(true)
	dirs := make([]string, len(layers))
	var size int64
	for i, d := range m.Layers {
		l := layers[first[d.Digest]]
		dirs[i] = filepath.Join(l.dir, "f")
		if first[d.Digest] == i {
			img.Skipped += l.skipped
			for j := range l.index {
				size += l.index[j].charge()
			}
		}
		if size > s.opt.MaxSize {
			return nil, s.tooLarge()
		}
		t, err := layerTree(ctx, l.index, i)
		if err == nil {
			err = apply(root, t)
		}
		if err != nil {
			return nil, fmt.Errorf("layer %s: %w", d.Digest, err)
		}
	}
	merged := time.Now()

	img.Disk = treeDisk(root) + serverFiles
	if err := s.reserve(ctx, img.Disk); err != nil {
		return nil, err
	}
	reserved := img.Disk
	defer func() { s.settle(&reserved, nil) }() // after the removal of tmp
	tmp, err := os.MkdirTemp(s.tmp, "image")
	if err != nil {
		return nil, err
	}
	defer removeAll(tmp)
	rootfs := filepath.Join(tmp, "rootfs")
	if err := os.Mkdir(rootfs, 0o700); err != nil {
		return nil, err
	}
	if img.Files, err = materialise(ctx, root, rootfs, dirs); err != nil {
		return nil, err
	}
	b, err := json.Marshal(img)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(tmp, "image.json"), b, 0o600); err != nil {
		return nil, err
	}
	if err := s.settle(&reserved, func() error { return commit(tmp, s.imageDir(digest)) }); err != nil {
		return nil, err
	}
	s.opt.Log("%s: layers %v, merge %v, link %d names %v, total %v", digest,
		fetched.Sub(start).Round(time.Millisecond), merged.Sub(fetched).Round(time.Millisecond),
		img.Files, time.Since(merged).Round(time.Millisecond), time.Since(start).Round(time.Millisecond))
	return s.load(digest)
}

func (s *Store) total(cs []*atomic.Int64) (n int64) {
	for _, c := range cs {
		if c != nil {
			n += c.Load()
		}
	}
	return n
}

func (s *Store) tooLarge() error {
	return fmt.Errorf("image is larger than the limit of %d MiB", s.opt.MaxSize>>20)
}

// commit renames a finished directory into place. Another process may have been
// faster: its result is the same.
func commit(tmp, final string) error {
	err := os.Rename(tmp, final)
	if err != nil && (errors.Is(err, unix.EEXIST) || errors.Is(err, unix.ENOTEMPTY)) {
		return nil
	}
	return err
}

// layer returns a layer from the cache, or downloads and extracts it.
func (s *Store) layer(ctx context.Context, rem *remote, d descriptor, charged *atomic.Int64) (*layerWork, error) {
	final := filepath.Join(s.dir, "layers", strings.TrimPrefix(d.Digest, "sha256:"))
	if index, err := loadIndex(filepath.Join(final, "index")); err == nil {
		return &layerWork{dir: final, index: index}, nil
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	start := time.Now()
	var reserved int64
	charge := func(n int64) error {
		if n < 0 || charged.Add(n) > s.opt.MaxSize {
			return s.tooLarge()
		}
		if err := s.reserve(ctx, n); err != nil {
			return err
		}
		reserved += n
		return ctx.Err()
	}
	// store runs fill on a temporary directory and commits the result.
	store := func(from string, fill func(dir string) (*layerWork, error)) (*layerWork, error) {
		defer func() { s.settle(&reserved, nil) }() // after the removal of tmp
		tmp, err := os.MkdirTemp(s.tmp, "layer")
		if err != nil {
			return nil, err
		}
		defer removeAll(tmp)
		if err := os.Mkdir(filepath.Join(tmp, "f"), 0o700); err != nil {
			return nil, err
		}
		w, err := fill(filepath.Join(tmp, "f"))
		if err != nil {
			return nil, err
		}
		if err := saveIndex(filepath.Join(tmp, "index"), w.index); err != nil {
			return nil, err
		}
		w.dir = final
		s.opt.Log("layer %.19s from %s: %7.1f MB, %6d entries, %v", d.Digest, from, float64(d.Size)/1e6, len(w.index), time.Since(start).Round(time.Millisecond))
		return w, s.settle(&reserved, func() error {
			s.seenLayers[filepath.Base(final)] = layerDisk(w.index)
			return commit(tmp, final)
		})
	}
	if s.opt.Shared != "" && d.Size >= sharedMin {
		w, err := store("shared cache", func(dir string) (*layerWork, error) { return s.readPack(ctx, d.Digest, dir, charge) })
		if err == nil || ctx.Err() != nil {
			return w, err
		}
		if !errors.Is(err, os.ErrNotExist) {
			s.opt.Log("shared cache: layer %s: %v", d.Digest, err)
		}
		charged.Store(0)
	}
	w, err := store("registry", func(dir string) (*layerWork, error) {
		blob := rem.blob(ctx, d, window)
		defer blob.Close()
		index, skipped, err := extractLayer(blob, dir, charge)
		return &layerWork{index: index, skipped: skipped}, err
	})
	if err != nil {
		return nil, fmt.Errorf("layer %s: %w", d.Digest, err)
	}
	if d.Size < sharedMin {
		return w, nil
	}
	s.share(func() {
		held, err := hold(w.dir)
		if err != nil {
			return
		}
		defer held.Close()
		start := time.Now()
		if err := s.writePack(s.bgCtx, d.Digest, w); err != nil {
			s.opt.Log("shared cache: write layer %s: %v", d.Digest, err)
		} else {
			s.opt.Log("shared cache: wrote layer %.19s in %v", d.Digest, time.Since(start).Round(time.Millisecond))
		}
	})
	return w, nil
}

func (i *Image) setConfig(b []byte) error {
	var c struct {
		Architecture string `json:"architecture"`
		OS           string `json:"os"`
		Created      string `json:"created"`
		Config       struct {
			Env        []string
			WorkingDir string
			User       string
			Entrypoint []string
			Cmd        []string
		} `json:"config"`
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return fmt.Errorf("bad image config: %w", err)
	}
	if c.Architecture != "amd64" || c.OS != "linux" {
		return fmt.Errorf("image is for %.20q/%.20q, not linux/amd64", c.OS, c.Architecture)
	}
	i.Created, _ = time.Parse(time.RFC3339, c.Created)
	i.Env, i.WorkingDir, i.User, i.Entrypoint, i.Cmd = c.Config.Env, c.Config.WorkingDir, c.Config.User, c.Config.Entrypoint, c.Config.Cmd
	return nil
}

// removeAll is os.RemoveAll that also works for an unprivileged user on
// directories without write permission.
func removeAll(dir string) error {
	err := os.RemoveAll(dir)
	if err == nil || !unprivileged {
		return err
	}
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if d != nil && d.IsDir() {
			os.Chmod(p, 0o700)
		}
		return nil
	})
	return os.RemoveAll(dir)
}
