package images

import (
	"archive/tar"
	"context"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"golang.org/x/sys/unix"
)

// The rootfs is computed in memory, then written once: a file replaced or
// deleted by an upper layer costs nothing, and names are map keys, so an
// archive cannot walk out through a symlink.

// inode is what one or more names (hard links) point to.
type inode struct {
	entry
	layer int
}

type node struct {
	*inode
	kids map[string]*node // directories only

	// Only while a layer is a tree of its own:
	implicit bool            // parent directory without an entry
	opaque   bool            // hides the lower directory's content
	gone     map[string]bool // names deleted from the lower directory
	hardlink string          // target not in this layer: look below
}

func (n *node) isDir() bool { return n.Type == tar.TypeDir }

func newDir(implicit bool) *node {
	return &node{inode: &inode{entry: entry{Type: tar.TypeDir, Mode: 0o755}}, kids: map[string]*node{}, implicit: implicit}
}

// walk finds the directory `path` from root, following symlinks inside root.
// It creates what is missing when create is set, else it returns nil.
func walk(root *node, path string, create bool) (*node, error) {
	stack := []*node{root}
	todo := splitPath(path)
	for links := 0; len(todo) > 0; {
		c := todo[0]
		todo = todo[1:]
		cur := stack[len(stack)-1]
		switch c {
		case "", ".":
			continue
		case "..": // from a symlink target; stops at the root like the kernel does
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
			continue
		}
		next := cur.kids[c]
		if next != nil && next.hardlink == "" && next.Type == tar.TypeSymlink {
			if links++; links > 40 {
				return nil, fmt.Errorf("%q: too many symlinks", path)
			}
			if strings.HasPrefix(next.Link, "/") {
				stack = stack[:1]
			}
			todo = append(splitPath(next.Link), todo...)
			continue
		}
		if next == nil || !next.isDir() {
			if !create {
				return nil, nil
			}
			next = newDir(true)
			cur.kids[c] = next
		}
		if stack = append(stack, next); len(stack) > maxDepth*2 {
			return nil, fmt.Errorf("%q: too deep", path)
		}
	}
	return stack[len(stack)-1], nil
}

func splitPath(p string) []string {
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
}

func splitLast(p string) (dir, name string) {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[:i], p[i+1:]
	}
	return "", p
}

// layerTree builds the tree of one layer, like an extraction into an empty
// directory would.
func layerTree(ctx context.Context, index []entry, layer int) (*node, error) {
	root := newDir(true)
	for i := range index {
		if i%1024 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		e := &index[i]
		if e.Path == "" {
			root.inode, root.implicit = &inode{*e, layer}, false
			continue
		}
		dir, name := splitLast(e.Path)
		if strings.HasPrefix(dir, ".wh.") || strings.Contains(dir, "/.wh.") {
			continue // content of an aufs bookkeeping directory
		}
		parent, err := walk(root, dir, true)
		if err != nil {
			return nil, err
		}
		if wh, ok := strings.CutPrefix(name, ".wh."); ok {
			switch {
			case wh == ".wh..opq":
				parent.opaque = true
			case strings.HasPrefix(wh, ".wh."): // aufs bookkeeping
			default:
				if parent.gone == nil {
					parent.gone = map[string]bool{}
				}
				parent.gone[wh] = true
			}
			continue
		}
		old := parent.kids[name]
		n := &node{inode: &inode{*e, layer}}
		switch e.Type {
		case tar.TypeDir:
			if old != nil && old.isDir() {
				old.inode, old.implicit = n.inode, false
				continue
			}
			n.kids = map[string]*node{}
		case tar.TypeLink:
			if e.Link == e.Path {
				return nil, fmt.Errorf("%q: hard link to itself", e.Path)
			}
			t, err := lookup(root, e.Link)
			if err != nil {
				return nil, err
			}
			if t == nil {
				n.hardlink = e.Link
			} else if t.isDir() {
				return nil, fmt.Errorf("%q: hard link to a directory", e.Path)
			} else {
				n.inode, n.hardlink = t.inode, t.hardlink
			}
		}
		parent.kids[name] = n
	}
	return root, nil
}

func lookup(root *node, path string) (*node, error) {
	dir, name := splitLast(path)
	d, err := walk(root, dir, false)
	if d == nil || err != nil {
		return nil, err
	}
	if name == "" {
		return d, nil
	}
	return d.kids[name], nil
}

// apply puts a layer over base with the rules of overlayfs: directories merge,
// anything else replaces.
func apply(base, layer *node) error {
	if err := resolveLinks(base, layer); err != nil {
		return err
	}
	merge(base, layer)
	return nil
}

func resolveLinks(base, n *node) error {
	for name, k := range n.kids {
		if k.hardlink != "" {
			t, err := lookup(base, k.hardlink)
			if err != nil {
				return err
			}
			if t == nil || t.isDir() {
				return fmt.Errorf("%q: hard link to %q, which is not a file of the image", name, k.hardlink)
			}
			k.inode, k.hardlink = t.inode, ""
		} else if k.isDir() {
			if err := resolveLinks(base, k); err != nil {
				return err
			}
		}
	}
	return nil
}

func merge(base, layer *node) {
	if !layer.implicit {
		base.inode = layer.inode
	}
	if layer.opaque {
		base.kids = map[string]*node{}
	}
	for name := range layer.gone {
		delete(base.kids, name)
	}
	for name, k := range layer.kids {
		if !k.isDir() {
			base.kids[name] = k
			continue
		}
		b := base.kids[name]
		if b == nil || !b.isDir() {
			b = newDir(true)
			base.kids[name] = b
		}
		merge(b, k)
	}
}

// builder writes a tree under a new directory. It works with directory
// descriptors and single names only, on directories it has just created.
type builder struct {
	layers []int // descriptor of each layer's content directory
	sem    chan struct{}
	wg     sync.WaitGroup
	err    atomic.Pointer[error]
	files  atomic.Int64
	ctx    context.Context
}

func (b *builder) fail(err error) {
	if err != nil {
		b.err.CompareAndSwap(nil, &err)
	}
}

// materialise fills the existing, empty directory rootfs with the tree. Files
// are hard links to the layers' content.
func materialise(ctx context.Context, root *node, rootfs string, layerDirs []string) (int64, error) {
	b := &builder{sem: make(chan struct{}, max(2, min(runtime.NumCPU(), 16))), ctx: ctx}
	defer func() {
		for _, fd := range b.layers {
			unix.Close(fd)
		}
	}()
	for _, d := range append(layerDirs, rootfs) {
		fd, err := unix.Open(d, unix.O_DIRECTORY|unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		if err != nil {
			return 0, fmt.Errorf("open %s: %w", d, err)
		}
		b.layers = append(b.layers, fd)
	}
	b.dir(b.layers[len(layerDirs)], root)
	b.wg.Wait()
	if e := b.err.Load(); e != nil {
		return 0, *e
	}
	return b.files.Load(), nil
}

// dir fills the open directory fd, then sets its metadata (last: adding names
// changes the time, and the mode could lock an unprivileged caller out).
func (b *builder) dir(fd int, n *node) {
	b.fail(b.ctx.Err())
	for name, k := range n.kids {
		if b.err.Load() != nil {
			return
		}
		b.files.Add(1)
		if !k.isDir() {
			if err := b.leaf(fd, name, k); err != nil {
				b.fail(fmt.Errorf("%q: %w", k.Path, err))
			}
			continue
		}
		if err := unix.Mkdirat(fd, name, 0o700); err != nil {
			b.fail(fmt.Errorf("mkdir %q: %w", k.Path, err))
			return
		}
		sub, err := unix.Openat(fd, name, unix.O_DIRECTORY|unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		if err != nil {
			b.fail(fmt.Errorf("open %q: %w", k.Path, err))
			return
		}
		select {
		case b.sem <- struct{}{}:
			b.wg.Add(1)
			go func() {
				defer func() { unix.Close(sub); <-b.sem; b.wg.Done() }()
				b.dir(sub, k)
			}()
		default:
			b.dir(sub, k)
			unix.Close(sub)
		}
	}
	b.fail(setMeta(fd, &n.entry))
}

func (b *builder) leaf(dirfd int, name string, n *node) error {
	switch n.Type {
	case tar.TypeReg:
		return unix.Linkat(b.layers[n.layer], fileName(n.File), dirfd, name, 0)
	case tar.TypeSymlink:
		if err := unix.Symlinkat(n.Link, dirfd, name); err != nil {
			return err
		}
	case tar.TypeFifo:
		if err := unix.Mkfifoat(dirfd, name, 0o600); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unexpected type %q", n.Type)
	}
	if !unprivileged {
		if err := unix.Fchownat(dirfd, name, int(n.UID), int(n.GID), unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return err
		}
	}
	if n.Type == tar.TypeFifo { // not a symlink, and nobody else writes here
		if err := unix.Fchmodat(dirfd, name, n.Mode, 0); err != nil {
			return err
		}
	}
	ts := []unix.Timespec{unix.NsecToTimespec(n.MTime), unix.NsecToTimespec(n.MTime)}
	return unix.UtimesNanoAt(dirfd, name, ts, unix.AT_SYMLINK_NOFOLLOW)
}
