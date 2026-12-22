package images

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"golang.org/x/sys/unix"
)

// ---- a registry in memory

type registry struct {
	*httptest.Server
	mu        sync.Mutex
	blobs     map[string][]byte // blobs and manifests by digest
	tags      map[string]string
	auth      bool
	noRange   bool
	status    int // when set, the answer to every request
	gets      map[string]int
	gate      chan struct{} // when set, layer requests wait for it
	manifests atomic.Int64
}

func newRegistry(t testing.TB) *registry {
	r := &registry{blobs: map[string][]byte{}, tags: map[string]string{}, gets: map[string]int{}}
	r.Server = httptest.NewServer(r)
	t.Cleanup(r.Server.Close)
	return r
}

func (r *registry) ServeHTTP(w http.ResponseWriter, q *http.Request) {
	if q.URL.Path == "/token" {
		if u, p, _ := q.BasicAuth(); u != "me" || p != "secret" || q.URL.Query().Get("scope") != "repository:a/b:pull" {
			w.WriteHeader(401)
			return
		}
		io.WriteString(w, `{"token":"tok"}`)
		return
	}
	r.mu.Lock()
	status, gate := r.status, r.gate
	name := q.URL.Path[strings.LastIndex(q.URL.Path, "/")+1:]
	if q.Method == "GET" {
		r.gets[name]++
	}
	isManifest := strings.Contains(q.URL.Path, "/manifests/")
	if d, ok := r.tags[name]; ok && isManifest {
		name = d
	}
	b, ok := r.blobs[name]
	r.mu.Unlock()
	switch {
	case status != 0:
		w.WriteHeader(status)
	case r.auth && q.Header.Get("Authorization") != "Bearer tok":
		w.Header().Set("WWW-Authenticate", `Bearer realm="`+r.URL+`/token",service="x"`)
		w.WriteHeader(401)
	case !ok:
		w.WriteHeader(404)
	case isManifest:
		if q.Method == "GET" {
			r.manifests.Add(1)
		}
		w.Header().Set("Docker-Content-Digest", name)
		w.Write(b)
	default:
		if gate != nil {
			<-gate
		}
		if r.noRange {
			w.Write(b)
			return
		}
		http.ServeContent(w, q, "", time.Time{}, bytes.NewReader(b))
	}
}

func (r *registry) put(b []byte) descriptor {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := digestOf(b)
	r.blobs[d] = b
	return descriptor{Digest: d, Size: int64(len(b))}
}

// image publishes layers as a/b:<tag>, behind an index of two platforms.
func (r *registry) image(tag string, layers ...[]byte) string {
	cfg := r.put([]byte(`{"architecture":"amd64","os":"linux","config":{"Env":["A=1"],"User":"bob","WorkingDir":"/w","Cmd":["sh"],"Entrypoint":["/e"]}}`))
	m := map[string]any{"schemaVersion": 2, "config": cfg}
	ds := []descriptor{}
	for _, l := range layers {
		ds = append(ds, r.put(l))
	}
	m["layers"] = ds
	b, _ := json.Marshal(m)
	md := r.put(b)
	idx := fmt.Sprintf(`{"schemaVersion":2,"manifests":[
		{"digest":"sha256:%064d","size":1,"platform":{"os":"linux","architecture":"arm64"}},
		{"digest":%q,"size":%d,"platform":{"os":"linux","architecture":"amd64"}}]}`, 0, md.Digest, md.Size)
	top := r.put([]byte(idx))
	r.mu.Lock()
	r.tags[tag] = top.Digest
	r.mu.Unlock()
	return strings.TrimPrefix(r.URL, "http://") + "/a/b:" + tag
}

func open(t testing.TB, dir string, change func(*Options)) *Store {
	t.Helper()
	opt := Options{AllowPrivate: true, Mirrors: map[string][]string{}, Log: t.Logf}
	if change != nil {
		change(&opt)
	}
	s, err := Open(dir, opt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close(); removeAll(dir) })
	return s
}

// ---- archives

type m struct { // a member; the type follows from the name and the fields
	name, body, link, sym string
	mode                  int64
	uid                   int
	typ                   byte
	size                  int64
	pax                   map[string]string
}

var mtime = time.Date(2024, 5, 6, 7, 8, 9, 0, time.UTC)

func rawTar(ms ...m) []byte {
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, f := range ms {
		h := &tar.Header{Name: f.name, Mode: f.mode, Uid: f.uid, Gid: f.uid, ModTime: mtime, Typeflag: tar.TypeReg, Size: int64(len(f.body)), PAXRecords: f.pax}
		if h.Mode == 0 {
			h.Mode = 0o644
		}
		switch {
		case f.typ != 0:
			h.Typeflag = f.typ
		case f.link != "":
			h.Typeflag, h.Linkname = tar.TypeLink, f.link
		case f.sym != "":
			h.Typeflag, h.Linkname = tar.TypeSymlink, f.sym
		case strings.HasSuffix(f.name, "/"):
			h.Typeflag = tar.TypeDir
			if f.mode == 0 {
				h.Mode = 0o755
			}
		}
		if f.size != 0 {
			h.Size = f.size
		}
		if err := w.WriteHeader(h); err != nil {
			panic(err)
		}
		io.WriteString(w, f.body)
	}
	w.Flush()
	b.Write(make([]byte, 1024))
	return b.Bytes()
}

func gz(b []byte) []byte {
	var o bytes.Buffer
	w := gzip.NewWriter(&o)
	w.Write(b)
	w.Close()
	return o.Bytes()
}

func zst(b []byte) []byte {
	e, _ := zstd.NewWriter(nil)
	return e.EncodeAll(b, nil)
}

func layer(ms ...m) []byte { return gz(rawTar(ms...)) }

// list describes a rootfs: one "path type[mode] content" line each.
func list(t testing.TB, root string) string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		var st unix.Stat_t
		if err := unix.Lstat(p, &st); err != nil {
			return err
		}
		s := fmt.Sprintf("%s %o", rel, st.Mode&0o7777)
		switch st.Mode & unix.S_IFMT {
		case unix.S_IFDIR:
			s += " dir"
		case unix.S_IFLNK:
			l, _ := os.Readlink(p)
			s = rel + " -> " + l
		case unix.S_IFREG:
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			if len(b) > 40 {
				b = []byte(digestOf(b))
			}
			s += " " + string(b)
		default:
			s += " special"
		}
		out = append(out, s)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

func want(t testing.TB, got string, lines ...string) {
	t.Helper()
	sort.Strings(lines)
	if w := strings.Join(lines, "\n"); got != w {
		t.Fatalf("got:\n%s\nwant:\n%s", got, w)
	}
}

// ---- tests

func TestParseRef(t *testing.T) {
	d := "sha256:" + strings.Repeat("a", 64)
	for in, out := range map[string]string{
		"ubuntu":                      "docker.io/library/ubuntu:latest",
		"python:3.12":                 "docker.io/library/python:3.12",
		"pytorch/pytorch":             "docker.io/pytorch/pytorch:latest",
		"docker.io/ubuntu:24.04":      "docker.io/library/ubuntu:24.04",
		"ghcr.io/a/b/c:v1":            "ghcr.io/a/b/c:v1",
		"localhost:5000/x":            "localhost:5000/x:latest",
		"localhost/x":                 "localhost/x:latest",
		"ubuntu@" + d:                 "docker.io/library/ubuntu@" + d,
		"ghcr.io/a/b:t@" + d:          "ghcr.io/a/b@" + d,
		"":                            "",
		"Ubuntu":                      "",
		"a/../b":                      "",
		"evil.com/a?x=1":              "",
		"user:pw@evil.com/a":          "",
		"a:b:c":                       "",
		"ubuntu@sha512:00":            "",
		"registry.example.com:99999/": "",
	} {
		r, err := parseRef(in)
		if out == "" {
			if err == nil {
				t.Errorf("%q: accepted as %s", in, r)
			}
		} else if err != nil || r.String() != out {
			t.Errorf("%q: got %s, %v", in, r, err)
		}
	}
}

func TestPullMergesLayers(t *testing.T) {
	r := newRegistry(t)
	big := strings.Repeat("0123456789abcdef", 100_000) // over smallFile
	ref := r.image("x",
		layer(
			m{name: "./", mode: 0o755}, m{name: "etc/"}, m{name: "etc/passwd", body: "root"}, m{name: "etc/old", body: "old"},
			m{name: "usr/lib/"}, m{name: "lib", sym: "usr/lib"}, m{name: "lib/through", body: "link"}, // a parent that is a symlink
			m{name: "cache/"}, m{name: "cache/a", body: "a"}, m{name: "cache/sub/b", body: "b"},
			m{name: "bin/sudo", body: "sudo", mode: 0o4755}, m{name: "bin/hard", link: "bin/sudo"},
			m{name: "becomes-dir", body: "f"}, m{name: "becomes-file/x", body: "x"},
			m{name: "tmp/", mode: 0o1777}, m{name: "ro/", mode: 0o555}, m{name: "ro/f", body: "r", mode: 0o400},
			m{name: "dev/null", typ: tar.TypeChar}, m{name: "pipe", typ: tar.TypeFifo, mode: 0o600},
			m{name: "twice", body: "1"}, m{name: "twice", body: "2"},
		),
		zst(rawTar(
			m{name: "etc/.wh.old"}, m{name: "etc/new", body: "new"},
			m{name: "cache/new", body: "kept"}, m{name: "cache/.wh..wh..opq"}, // opaque spares its own layer, in any order
			m{name: "bin/late", link: "bin/hard"}, // target only in the layer below
			m{name: "becomes-dir/"}, m{name: "becomes-dir/y", body: "y"}, m{name: "becomes-file", body: "now a file"},
			m{name: "big", body: big},
			m{name: ".wh.pipe"}, m{name: ".wh.missing"}, m{name: ".wh..wh.plnk/x", body: "aufs"},
		)),
		rawTar(m{name: "etc/.wh.new"}, m{name: "etc/new/"}, m{name: "etc/new/in", body: "dir replaces"}),
	)
	s := open(t, t.TempDir(), nil)
	img, err := s.Pull(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	expect := []string{
		". 755 dir", "etc 755 dir", "etc/passwd 644 root", "etc/new 755 dir", "etc/new/in 644 dir replaces",
		"usr 755 dir", "usr/lib 755 dir", "usr/lib/through 644 link", "lib -> usr/lib",
		"cache 755 dir", "cache/new 644 kept", "bin 755 dir", "bin/sudo 4755 sudo", "bin/hard 4755 sudo", "bin/late 4755 sudo",
		"becomes-dir 755 dir", "becomes-dir/y 644 y", "becomes-file 644 now a file", "big 644 " + digestOf([]byte(big)),
		"tmp 1777 dir", "ro 555 dir", "ro/f 400 r", "twice 644 2",
	}
	want(t, list(t, img.Rootfs), expect...)
	if img.Skipped != 1 || img.User != "bob" || img.WorkingDir != "/w" || img.Env[0] != "A=1" || img.Cmd[0] != "sh" || img.Entrypoint[0] != "/e" {
		t.Errorf("image: %+v", img)
	}
	a, _ := os.Stat(img.Rootfs + "/bin/sudo")
	b, _ := os.Stat(img.Rootfs + "/bin/late")
	if !os.SameFile(a, b) {
		t.Error("hard links are copies")
	}
	for _, p := range []string{"bin/sudo", "ro"} { // the time of a directory survives the creation of its files
		if st, _ := os.Stat(filepath.Join(img.Rootfs, p)); !st.ModTime().Equal(mtime) {
			t.Errorf("%s: time %v", p, st.ModTime())
		}
	}
}

func TestOwnersAndCapabilitiesAsRoot(t *testing.T) {
	if unprivileged {
		t.Skip("needs root (experiments/images/tests-root.sh)")
	}
	capNetRaw := "\x01\x00\x00\x02\x00\x20\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00"
	r := newRegistry(t)
	s := open(t, t.TempDir(), nil)
	img, err := s.Pull(context.Background(), r.image("x", layer(m{name: "d/", uid: 5}, m{name: "l", sym: "x", uid: 6}, m{name: "p", typ: tar.TypeFifo, uid: 8},
		m{name: "f", body: "x", uid: 60000, mode: 0o6755, pax: map[string]string{"SCHILY.xattr.security.capability": capNetRaw, "SCHILY.xattr.user.k": "v"}})))
	if err != nil {
		t.Fatal(err)
	}
	for p, uid := range map[string]uint32{"d": 5, "l": 6, "p": 8, "f": 60000} {
		var st unix.Stat_t
		if err := unix.Lstat(filepath.Join(img.Rootfs, p), &st); err != nil || st.Uid != uid || st.Gid != uid {
			t.Errorf("%s: %d:%d %v", p, st.Uid, st.Gid, err)
		}
		if p == "f" && st.Mode&0o7777 != 0o6755 {
			t.Errorf("mode %o", st.Mode)
		}
	}
	b := make([]byte, 64)
	if n, err := unix.Getxattr(img.Rootfs+"/f", "security.capability", b); err != nil || string(b[:n]) != capNetRaw {
		t.Errorf("capability: %x %v", b[:max(n, 0)], err)
	}
}

func TestSharedCacheGivesTheSameRootfs(t *testing.T) {
	defer func(n int64) { sharedMin = n }(sharedMin)
	sharedMin = 0
	rnd := func(n int) string {
		b := make([]byte, n)
		x := uint32(n)
		for i := range b {
			x = x*1664525 + 1013904223
			b[i] = byte(x >> 24)
		}
		return string(b)
	}
	ms := []m{{name: "empty0"}, {name: "exact", body: rnd(frameSize)}, {name: "empty1"}, {name: "span", body: rnd(2*frameSize + 77), mode: 0o4711},
		{name: "zeros", body: strings.Repeat("\x00", 2*frameSize)}, {name: "l", sym: "/x"}, {name: "h", link: "span"}}
	for i := range 2500 {
		ms = append(ms, m{name: fmt.Sprintf("d%d/f%d", i%7, i), body: rnd(i * 7)})
	}
	ms = append(ms, m{name: "empty2"})
	r := newRegistry(t)
	l := layer(ms...)
	ref := r.image("x", l)
	shared := t.TempDir()
	s := open(t, t.TempDir(), func(o *Options) { o.Shared = shared })
	img, err := s.Pull(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	s.Flush()
	gets := r.gets[digestOf(l)]
	ro := func(o *Options) { o.Shared, o.SharedReadOnly = shared, true }
	img2, err := open(t, t.TempDir(), ro).Pull(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	if list(t, img.Rootfs) != list(t, img2.Rootfs) {
		t.Error("different rootfs")
	}
	if n := r.gets[digestOf(l)]; n != gets {
		t.Errorf("the layer was downloaded again (%d, %d)", gets, n)
	}
	if n := r.manifests.Load(); n != 2 {
		t.Errorf("%d manifest downloads, want the 2 of the first pull", n)
	}
	// A damaged pack falls back to the registry.
	pack := s.packName(digestOf(l))
	b, _ := os.ReadFile(pack)
	for name, bad := range map[string][]byte{"cut": b[:len(b)/2], "flipped": append(append([]byte{}, b[:1000]...), append([]byte{b[1000] ^ 1}, b[1001:]...)...), "empty": {}} {
		os.WriteFile(pack, bad, 0o600)
		img3, err := open(t, t.TempDir(), ro).Pull(context.Background(), ref)
		if err != nil || list(t, img3.Rootfs) != list(t, img.Rootfs) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestMaliciousLayers(t *testing.T) {
	for name, c := range map[string]struct {
		ms   []m
		want []string // nil: refused
	}{
		"dotdot":             {[]m{{name: "../evil", body: "x"}}, nil},
		"dotdot inside":      {[]m{{name: "a/../../evil", body: "x"}}, nil},
		"hard link out":      {[]m{{name: "h", link: "../../canary"}}, nil},
		"hard link absolute": {[]m{{name: "h", link: "/etc/passwd"}}, nil}, // resolved inside the image, where it is missing
		"hard link to dir":   {[]m{{name: "d/"}, {name: "h", link: "d"}}, nil},
		"hard link itself":   {[]m{{name: "h", link: "h"}}, nil},
		"root is a symlink":  {[]m{{name: "./", sym: "/"}}, nil},
		"symlink loop":       {[]m{{name: "a", sym: "b"}, {name: "b", sym: "a"}, {name: "a/x", body: "x"}}, nil},
		"negative owner":     {[]m{{name: "f", uid: 1<<32 - 1}}, nil},
		"huge":               {[]m{{name: "f", size: 1 << 50}}, nil},
		"absolute":           {[]m{{name: "/abs", body: "x"}}, []string{". 755 dir", "abs 644 x"}},
		"symlinked parent": {[]m{{name: "out", sym: "../../../../../../../../tmp"}, {name: "out/f", body: "x"}},
			[]string{". 755 dir", "out -> ../../../../../../../../tmp", "tmp 755 dir", "tmp/f 644 x"}},
		"absolute symlinked parent": {[]m{{name: "out", sym: "/etc"}, {name: "out/f", body: "x"}},
			[]string{". 755 dir", "out -> /etc", "etc 755 dir", "etc/f 644 x"}},
		"symlink replaced by its child": {[]m{{name: "d/"}, {name: "d", sym: "/tmp"}, {name: "d/", mode: 0o700}},
			[]string{". 755 dir", "d 700 dir"}},
		"file over a symlink": {[]m{{name: "l", sym: "CANARY"}, {name: "l", body: "x"}}, []string{". 755 dir", "l 644 x"}},
		"whiteout of dotdot":  {[]m{{name: ".wh..."}, {name: ".wh.."}, {name: ".wh."}}, []string{". 755 dir"}},
		"overlay attributes": {[]m{{name: "f", body: "x", pax: map[string]string{"SCHILY.xattr.trusted.overlay.opaque": "y", "SCHILY.xattr.user.overlay.redirect": "/etc"}}},
			[]string{". 755 dir", "f 644 x"}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			canary := filepath.Join(dir, "canary")
			os.WriteFile(canary, []byte("safe"), 0o600)
			for i := range c.ms {
				if c.ms[i].sym == "CANARY" {
					c.ms[i].sym = canary
				}
			}
			r := newRegistry(t)
			s := open(t, filepath.Join(dir, "c"), nil)
			img, err := s.Pull(context.Background(), r.image("x", layer(c.ms...)))
			if b, _ := os.ReadFile(canary); string(b) != "safe" {
				t.Fatal("ESCAPED")
			}
			if es, _ := os.ReadDir(dir); len(es) != 2 {
				t.Fatal("ESCAPED")
			}
			if c.want == nil {
				if err == nil {
					t.Fatalf("accepted:\n%s", list(t, img.Rootfs))
				}
				if es, _ := os.ReadDir(filepath.Join(dir, "c", "layers")); !strings.Contains(name, "hard link") && name != "symlink loop" && len(es) != 0 {
					t.Error("a refused layer was kept")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want(t, list(t, img.Rootfs), c.want...)
		})
	}
}

func TestOpenStaysInside(t *testing.T) {
	r := newRegistry(t)
	s := open(t, t.TempDir(), nil)
	img, err := s.Pull(context.Background(), r.image("x", layer(
		m{name: "real", body: "in the image"}, m{name: "etc/passwd", sym: "/real"}, m{name: "etc/up", sym: "../../../../../../real"},
		m{name: "etc/host", sym: "/proc/version"}, m{name: "fifo", typ: tar.TypeFifo})))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"etc/passwd", "/etc/passwd", "etc/up"} {
		f, err := img.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		if b, _ := io.ReadAll(f); string(b) != "in the image" {
			t.Errorf("%s: %q", p, b)
		}
		f.Close()
	}
	for _, p := range []string{"etc/host", "fifo", "etc"} {
		if f, err := img.Open(p); err == nil {
			f.Close()
			t.Errorf("%s: opened", p)
		}
	}
}

func TestDigestMismatch(t *testing.T) {
	r := newRegistry(t)
	l := layer(m{name: "f", body: "x"})
	ref := r.image("x", l)
	r.blobs[digestOf(l)] = append(layer(m{name: "f", body: "y"}), make([]byte, 100)...)[:len(l)]
	s := open(t, t.TempDir(), nil)
	if _, err := s.Pull(context.Background(), ref); err == nil || !strings.Contains(err.Error(), "digest mismatch") {
		t.Fatalf("got %v", err)
	}
	if es, _ := os.ReadDir(filepath.Join(s.dir, "layers")); len(es) != 0 {
		t.Error("the layer was kept")
	}
	r.blobs[digestOf(l)] = l
	if _, err := s.Pull(context.Background(), ref); err != nil {
		t.Fatal(err)
	}
}

func TestLargeLayerInParts(t *testing.T) {
	for _, noRange := range []bool{false, true} {
		r := newRegistry(t)
		r.noRange = noRange
		b := make([]byte, 3*partSize+123)
		x := uint32(1)
		for i := range b {
			x = x*1664525 + 1013904223
			b[i] = byte(x >> 24)
		}
		img, err := open(t, t.TempDir(), nil).Pull(context.Background(), r.image("x", rawTar(m{name: "f", body: string(b)})))
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(img.Rootfs + "/f"); !bytes.Equal(got, b) {
			t.Error("different content")
		}
	}
}

func TestSizeLimit(t *testing.T) {
	r := newRegistry(t)
	small := func(o *Options) { o.MaxSize = 1 << 20 }
	bomb := layer(m{name: "f", body: strings.Repeat("\x00", 4<<20)})
	many := []m{}
	for i := range 1000 {
		many = append(many, m{name: fmt.Sprint(i)})
	}
	half := func(n string) []byte { return layer(m{name: n, body: strings.Repeat("x", 600<<10)}) }
	for name, ref := range map[string]string{
		"size": r.image("a", bomb), "names": r.image("b", layer(many...)), "sum of layers": r.image("c", half("1"), half("2")),
	} {
		if _, err := open(t, t.TempDir(), small).Pull(context.Background(), ref); err == nil || !strings.Contains(err.Error(), "larger than the limit") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := open(t, t.TempDir(), small).Pull(context.Background(), r.image("d", half("1"))); err != nil {
		t.Error(err)
	}
}

func TestConcurrentPullsShareTheWork(t *testing.T) {
	r := newRegistry(t)
	base, top := layer(m{name: "base", body: "b"}), layer(m{name: "top", body: "t"})
	a, b := r.image("a", base), r.image("b", base, top)
	r.gate = make(chan struct{})
	s := open(t, t.TempDir(), nil)
	// The first caller gives up: the others must still get the image.
	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan error)
	go func() { _, err := s.Pull(ctx, a); first <- err }()
	time.Sleep(50 * time.Millisecond)
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			if _, err := s.Pull(context.Background(), []string{a, b}[i%2]); err != nil {
				t.Error(err)
			}
		})
	}
	time.Sleep(50 * time.Millisecond)
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled caller got %v", err)
	}
	close(r.gate)
	wg.Wait()
	if n := r.gets[digestOf(base)]; n != 1 {
		t.Errorf("base layer downloaded %d times", n)
	}
}

func TestCancelStopsTheWork(t *testing.T) {
	r := newRegistry(t)
	ref := r.image("a", layer(m{name: "f", body: "x"}))
	r.gate = make(chan struct{})
	dir := t.TempDir()
	s := open(t, dir, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := s.Pull(ctx, ref); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	close(r.gate)
	for range 100 {
		if es, _ := os.ReadDir(s.tmp); len(es) == 1 { // the lock
			if _, err := s.Pull(context.Background(), ref); err != nil {
				t.Error(err)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("temporary files left")
}

func TestCacheMirrorAndRateLimit(t *testing.T) {
	r, mirror := newRegistry(t), newRegistry(t)
	l := layer(m{name: "f", body: "x"})
	ref := r.image("x", l)
	mirror.image("x", l)
	host := strings.TrimPrefix(r.URL, "http://")
	dir := t.TempDir()
	s := open(t, dir, nil)
	img, err := s.Pull(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	gets := r.manifests.Load()
	if _, err := s.Pull(context.Background(), ref); err != nil || r.manifests.Load() != gets {
		t.Errorf("a cached tag costs a pull: %v", err)
	}
	r.status = 429
	s2 := open(t, dir, nil) // another process
	if again, err := s2.Pull(context.Background(), ref); err != nil || again.Digest != img.Digest {
		t.Errorf("cached tag under a rate limit: %v", err)
	}
	_, err = open(t, t.TempDir(), nil).Pull(context.Background(), ref)
	var se *StatusError
	if !errors.As(err, &se) || se.Code != 429 {
		t.Errorf("want a StatusError 429, got %v", err)
	}
	if _, err := open(t, t.TempDir(), func(o *Options) { o.Mirrors = map[string][]string{host: {mirror.URL}} }).Pull(context.Background(), ref); err != nil {
		t.Errorf("mirror: %v", err)
	}
	r.status = 0
	r.image("x", layer(m{name: "f", body: "newer"}))
	if newer, err := s.Pull(context.Background(), ref); err != nil || newer.Digest == img.Digest {
		t.Errorf("a moved tag was not followed: %v", err)
	}
}

func TestCredentials(t *testing.T) {
	r := newRegistry(t)
	r.auth = true
	ref := r.image("x", layer(m{name: "f"}))
	if _, err := open(t, t.TempDir(), nil).Pull(context.Background(), ref); err == nil {
		t.Error("pulled without credentials")
	}
	asked := ""
	s := open(t, t.TempDir(), func(o *Options) {
		o.Credentials = func(h string) (string, string) { asked = h; return "me", "secret" }
	})
	if _, err := s.Pull(context.Background(), ref); err != nil {
		t.Error(err)
	}
	if asked != strings.TrimPrefix(r.URL, "http://") {
		t.Errorf("asked credentials for %q", asked)
	}
}

func TestCrashedPullIsCleaned(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, nil)
	dead := filepath.Join(dir, "tmp", "dead")
	os.MkdirAll(filepath.Join(dead, "layer1", "f"), 0o700)
	os.WriteFile(filepath.Join(dead, "lock"), nil, 0o600)
	open(t, dir, nil)
	if _, err := os.Stat(dead); err == nil {
		t.Error("left behind")
	}
	if _, err := os.Stat(s.tmp); err != nil {
		t.Error("removed the files of a live process")
	}
}

func TestPublicOnly(t *testing.T) {
	for a, ok := range map[string]bool{
		"8.8.8.8:443": true, "[2606:4700::1]:443": true,
		"127.0.0.1:80": false, "10.0.0.1:443": false, "169.254.169.254:80": false, "172.20.0.1:1": false, "100.64.1.1:1": false,
		"[::1]:80": false, "[fd00::1]:1": false, "[fe80::1]:1": false, "[::ffff:10.0.0.1]:1": false, "0.0.0.0:1": false, "[64:ff9b::a00:1]:1": false,
	} {
		if err := publicOnly("tcp", a, nil); (err == nil) != ok {
			t.Errorf("%s: %v", a, err)
		}
	}
	r := newRegistry(t)
	s := open(t, t.TempDir(), func(o *Options) { o.AllowPrivate = false })
	if _, err := s.Pull(context.Background(), r.image("x", layer())); err == nil {
		t.Error("connected to localhost")
	}
}

// FuzzLayer feeds archives through extraction, merge and materialisation:
// whatever happens, nothing may appear or change outside of the rootfs.
func FuzzLayer(f *testing.F) {
	f.Add(rawTar(m{name: "a/"}, m{name: "a/b", body: "x"}, m{name: "l", sym: "../../o"}, m{name: "l/c", body: "y"}, m{name: "h", link: "a/b"}))
	f.Add(rawTar(m{name: "l", sym: "/o"}, m{name: ".wh..wh..opq"}, m{name: "l/.wh.a"}, m{name: "l", body: "f"}))
	f.Fuzz(func(t *testing.T, b []byte) {
		dir := t.TempDir()
		defer removeAll(filepath.Join(dir, "r"))
		os.WriteFile(filepath.Join(dir, "o"), []byte("safe"), 0o600)
		os.Mkdir(filepath.Join(dir, "f"), 0o700)
		os.Mkdir(filepath.Join(dir, "r"), 0o700)
		left := int64(8 << 20)
		index, _, err := extractLayer(bytes.NewReader(b), filepath.Join(dir, "f"), func(n int64) error {
			if left -= n; left < 0 {
				return errors.New("too large")
			}
			return nil
		})
		if err == nil {
			root := newDir(true)
			var tr *node
			for i := 0; i < 2 && err == nil; i++ { // twice: the second finds the first below it
				if tr, err = layerTree(context.Background(), index, i); err == nil {
					err = apply(root, tr)
				}
			}
			if err == nil {
				_, err = materialise(context.Background(), root, filepath.Join(dir, "r"), []string{filepath.Join(dir, "f"), filepath.Join(dir, "f")})
			}
		}
		if b, _ := os.ReadFile(filepath.Join(dir, "o")); string(b) != "safe" {
			t.Fatal("escaped")
		}
		if es, _ := os.ReadDir(dir); len(es) != 3 {
			t.Fatal("escaped")
		}
	})
}

func TestTagTTL(t *testing.T) {
	r, dir := newRegistry(t), t.TempDir()
	ref := r.image("x", layer(m{name: "f", body: "old"}))
	s := open(t, dir, func(o *Options) { o.TagTTL = time.Hour })
	digest := func() string {
		img, err := s.Pull(context.Background(), ref)
		if err != nil {
			t.Fatal(err)
		}
		return img.Digest
	}
	old := digest()
	r.image("x", layer(m{name: "f", body: "new"}))
	if digest() != old {
		t.Error("the registry was asked again before the tag expired")
	}
	s.opt.TagTTL = 0
	if digest() == old {
		t.Error("an expired tag was not resolved again")
	}
}
