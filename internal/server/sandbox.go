package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Wauplin/sandbox-server-v2/internal/gateway"
	"github.com/Wauplin/sandbox-server-v2/internal/guest"
	"github.com/Wauplin/sandbox-server-v2/internal/images"
)

type Config struct {
	Runsc     string   // path of the runsc binary
	Guest     string   // path of the helper, inside every sandbox
	StateDir  string   // logs, bundles, snapshots, overlays
	Flags     []string // extra runsc flags
	Token     string
	MaxBoxes  int
	Idle      time.Duration
	OnIdle    func()
	HostImage string // name of the image the Job runs
	Show      string // where the user mounted volumes in the Job
	Images    *images.Store
	V1        string // "dedicated" or "pool": also serve the API of sandbox-server v1
}

type CreateRequest struct {
	Image    string            `json:"image,omitempty"` // empty: the Job's own image
	Env      map[string]string `json:"env,omitempty"`
	Workdir  string            `json:"workdir,omitempty"`
	User     string            `json:"user,omitempty"`
	Network  *gateway.Policy   `json:"network,omitempty"`  // default: all
	Packages string            `json:"packages,omitempty"` // a date, or "image": the package archives as of then
	Snapshot string            `json:"snapshot,omitempty"`
	Name     string            `json:"name,omitempty"`
	MemoryMB int               `json:"memory_mb,omitempty"`
	CPUs     float64           `json:"cpus,omitempty"`
	DiskMB   int               `json:"disk_mb,omitempty"`
	MaxPids  int               `json:"max_pids,omitempty"`
	GPU      *bool             `json:"gpu,omitempty"`     // default: when the Job has one
	Volumes  *bool             `json:"volumes,omitempty"` // the Job's volumes; default: yes
	Key      string            `json:"key,omitempty"`     // names the creation: a repeated request is the same one
}

type ExecRequest struct {
	Cmd        json.RawMessage   `json:"cmd"` // string (sh -c) or argv
	Env        map[string]string `json:"env,omitempty"`
	Cwd        string            `json:"cwd,omitempty"`
	User       string            `json:"user,omitempty"`
	Timeout    float64           `json:"timeout,omitempty"`
	Stdin      string            `json:"stdin,omitempty"`
	OpenStdin  bool              `json:"open_stdin,omitempty"`
	TTY        bool              `json:"tty,omitempty"`
	Background bool              `json:"background,omitempty"`
	Tag        string            `json:"tag,omitempty"`
	ID         string            `json:"id,omitempty"` // of the process: a repeated request is the same one
}

type Sandbox struct {
	ID        string    `json:"id"`
	Name      string    `json:"name,omitempty"`
	Image     string    `json:"image"`
	State     string    `json:"state"` // running, dead
	Reason    string    `json:"reason,omitempty"`
	Created   time.Time `json:"created"`
	StartupMS float64   `json:"startup_ms"`
	PullMS    float64   `json:"pull_ms"`
	Token     string    `json:"token,omitempty"`
	req       CreateRequest
	rootfs    string
	image     *images.Image // held while the sandbox exists; nil: the Job's own
	env       []string
	mu        sync.Mutex
	procs     map[string]*Proc
	dir       string
	net       *gateway.Gateway
	gpu       bool
	logTotal  int64        // bytes of output that may be kept
	logBudget atomic.Int64 // what is left of them
	v1        v1Box
}

type Server struct {
	cfg       Config
	mu        sync.Mutex
	boxes     map[string]*Sandbox
	creations map[string]*creation
	pending   int // creations not over yet
	snaps     map[string]*Snapshot
	active    time.Time
	conns     int
	start     time.Time
	gpuOnce   sync.Once
	gpuErr    error
	dedicated *Sandbox // the one of SBX_V1=dedicated
}

type Snapshot struct {
	ID      string        `json:"id"`
	From    string        `json:"from"`
	Created time.Time     `json:"created"`
	SizeKB  int64         `json:"size_kb"`
	Req     CreateRequest `json:"-"`
	rootfs  string
	image   *images.Image // held
	env     []string
	inUse   sync.RWMutex // read-held while a sandbox is restored from it
}

var (
	errNotFound = errors.New("not found")
	errFull     = errors.New("host is full")
)

// maxLogMB of command output is kept per sandbox.
const maxLogMB = 2048

// maxSnapshotsMB: past it a host takes no new snapshot. The Job's `df` shows the
// disk of the whole node, so free space cannot be the rule.
const maxSnapshotsMB = 10 << 10

var keyRE = regexp.MustCompile("^[0-9a-f]{16,64}$")

type badRequest struct{ error }

func (b badRequest) Unwrap() error { return b.error }

func bad(f string, a ...any) error { return badRequest{fmt.Errorf(f, a...)} }

func newID(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Server) runsc(args ...string) *exec.Cmd {
	return s.runscCtx(context.Background(), args...)
}

func (s *Server) runscCtx(ctx context.Context, args ...string) *exec.Cmd {
	base := append([]string{"--root=" + s.cfg.StateDir + "/r"}, s.cfg.Flags...)
	cmd := exec.CommandContext(ctx, s.cfg.Runsc, append(base, args...)...)
	cmd.WaitDelay = time.Second
	return cmd
}

// lastBytes keeps the end of what a sandbox prints. The helper is a file of the
// sandbox, so its output may be hostile, and endless.
type lastBytes struct{ b []byte }

func (l *lastBytes) Write(p []byte) (int, error) {
	l.b = append(l.b, p...)
	if len(l.b) > 128<<10 {
		l.b = append([]byte(nil), l.b[len(l.b)-64<<10:]...)
	}
	return len(p), nil
}

// helper runs a short command of the helper in a sandbox, as root.
func (s *Server) helper(b *Sandbox, stdin []byte, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := s.runscCtx(ctx, append([]string{"exec", b.ID, s.cfg.Guest}, args...)...)
	var out, errs lastBytes
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(stdin), &out, &errs
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s: %v: %s", args[0], err, tail(errs.b, 300))
	}
	return tail(out.b, 1000), nil
}

var allCaps = strings.Fields("CAP_CHOWN CAP_DAC_OVERRIDE CAP_DAC_READ_SEARCH CAP_FOWNER CAP_FSETID CAP_KILL CAP_SETGID CAP_SETUID CAP_SETPCAP CAP_NET_BIND_SERVICE CAP_NET_ADMIN CAP_NET_RAW CAP_IPC_LOCK CAP_IPC_OWNER CAP_SYS_CHROOT CAP_SYS_PTRACE CAP_SYS_ADMIN CAP_SYS_NICE CAP_SYS_RESOURCE CAP_SYS_TTY_CONFIG CAP_MKNOD CAP_AUDIT_WRITE CAP_SETFCAP")

func (b *Sandbox) hostname() string {
	if b.Name != "" {
		return b.Name
	}
	return "sandbox"
}

// setup: the platform mounts its own versions of these files in the Job, which
// the sandbox does not see.
func (s *Server) setup(b *Sandbox) error {
	files := map[string]string{
		"/etc/resolv.conf": gateway.ResolvConf,
		"/etc/hosts":       "127.0.0.1 localhost\n::1 localhost ip6-localhost ip6-loopback\n192.0.2.2 " + b.hostname() + "\n",
		"/etc/hostname":    b.hostname() + "\n",
	}
	if date := packagesDate(b.req.Packages); !date.IsZero() {
		if err := gateway.ArchiveFiles(date, files); err != nil {
			return err
		}
	}
	body, _ := json.Marshal(files)
	_, err := s.helper(b, body, "setup", b.req.Workdir)
	return err
}

// packagesDate reads what create wrote: "", or a time.
func packagesDate(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

// resolvePackages turns "image" or a day into a time. A day is over at its end.
func resolvePackages(s string, image time.Time) (string, error) {
	t, err := time.Parse(time.RFC3339, s)
	if s == "image" {
		if image.Year() < 2015 { // reproducible builds say 1970
			return "", bad("packages: the image does not say when it was built; give a date")
		}
		t = image
	} else if err != nil {
		if t, err = time.Parse(time.DateOnly, s); err != nil {
			return "", bad(`packages: %q is neither "image" nor a date like 2025-10-31`, s)
		}
		t = t.Add(24*time.Hour - time.Second)
	}
	if t.After(time.Now()) {
		return "", bad("packages: %s is in the future", s)
	}
	return t.UTC().Format(time.RFC3339), nil
}

func (s *Server) writeBundle(b *Sandbox) error {
	type m = map[string]any
	mounts := []m{
		{"destination": "/proc", "type": "proc"},
		{"destination": "/sys", "type": "sysfs"},
		{"destination": "/dev", "type": "tmpfs"},
		{"destination": "/dev/shm", "type": "tmpfs"},
	}
	spec := m{
		"ociVersion": "1.0.0", "hostname": b.hostname(),
		"root": m{"path": b.rootfs},
		"process": m{
			"user": m{"uid": 0, "gid": 0}, "cwd": "/", "env": b.env,
			// The first process only reaps orphans; commands are separate execs.
			"args": []string{s.cfg.Guest, "init"},
			// Root is only root of the sandbox's own kernel, so it may have it all.
			"capabilities": m{"bounding": allCaps, "effective": allCaps, "permitted": allCaps, "inheritable": allCaps},
		},
		"mounts": mounts,
		"linux":  m{"namespaces": []m{{"type": "pid"}, {"type": "network"}, {"type": "mount"}, {"type": "ipc"}, {"type": "uts"}}},
	}
	linux := spec["linux"].(m)
	linux["resources"] = s.resources(&b.req)
	if b.gpu {
		devs := []m{}
		for _, d := range gpuDevices() {
			var st syscall.Stat_t
			if err := syscall.Stat(d, &st); err != nil {
				continue
			}
			devs = append(devs, m{"path": d, "type": "c", "major": unix.Major(st.Rdev), "minor": unix.Minor(st.Rdev), "fileMode": 0o666})
		}
		linux["devices"] = devs
		if b.rootfs != "/" {
			dir, err := s.gpuLibs()
			if err != nil {
				return err
			}
			mounts = append(mounts, m{"destination": gpuDir, "type": "bind", "source": dir, "options": []string{"ro"}})
			spec["mounts"] = mounts
		}
	}
	// A write to the root goes to the sandbox's own overlay: only a mount of its
	// own lets it reach the volume.
	if volumes := s.volumes(b); len(volumes) > 0 {
		for _, v := range volumes {
			mode := "rw"
			var fs unix.Statfs_t
			if err := unix.Statfs(v, &fs); err != nil {
				return fmt.Errorf("volume %s: %v", v, err)
			} else if fs.Flags&unix.ST_RDONLY != 0 {
				mode = "ro"
			}
			mounts = append(mounts, m{"destination": v, "type": "bind", "source": v, "options": []string{mode}})
		}
		spec["mounts"] = mounts
	}
	raw, _ := json.Marshal(spec)
	return os.WriteFile(filepath.Join(b.dir, "config.json"), raw, 0o600)
}

// volumes are the paths of the Job's volumes that the sandbox gets.
func (s *Server) volumes(b *Sandbox) []string {
	if s.cfg.Show == "" || b.req.Volumes != nil && !*b.req.Volumes {
		return nil
	}
	return strings.Split(s.cfg.Show, ",")
}

func envList(over map[string]string) []string {
	keys := make([]string, 0, len(over))
	for k := range over {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(over))
	for _, k := range keys {
		out = append(out, k+"="+over[k])
	}
	return out
}

func mergeEnv(base []string, over map[string]string) []string {
	m := map[string]string{}
	for _, kv := range base {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	for k, v := range over {
		m[k] = v
	}
	return envList(m)
}

// hostEnv is the Job's environment without what belongs to the platform or to us.
func hostEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "SBX_") || k == "HOSTNAME" || strings.HasPrefix(k, "KUBERNETES_") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

const defaultPath = "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// installGuest adds the helper to an image. os.Root: the image is untrusted and
// may hold a symlink there.
func (s *Server) installGuest(rootfs string) error {
	root, err := os.OpenRoot(rootfs)
	if err != nil {
		return err
	}
	defer root.Close()
	name := strings.TrimPrefix(s.cfg.Guest, "/")
	if _, err := root.Lstat(name); err == nil {
		return nil
	}
	src, err := os.Open(s.cfg.Guest)
	if err != nil {
		return err
	}
	defer src.Close()
	if err := root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	tmp := name + "." + newID(4)
	dst, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return root.Rename(tmp, name)
}

// SetNetwork changes the policy of a running sandbox, open connections included.
func (s *Server) SetNetwork(b *Sandbox, p gateway.Policy) error {
	if err := b.net.SetPolicy(p); err != nil {
		return bad("network: %v", err)
	}
	b.mu.Lock()
	b.req.Network = &p
	b.mu.Unlock()
	return nil
}

// creation is a sandbox being made. A large image takes longer to pull than a
// request may last, so clients poll it.
type creation struct {
	done chan struct{}
	box  *Sandbox
	err  error
}

func (s *Server) Begin(req CreateRequest) (string, *creation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.creations[req.Key]; c != nil { // the client asks again after a lost answer
		return req.Key, c, nil
	}
	if len(s.boxes)+s.pending >= s.cfg.MaxBoxes {
		return "", nil, badRequest{fmt.Errorf("%w (%d sandboxes)", errFull, s.cfg.MaxBoxes)}
	}
	s.pending++
	id := req.Key
	if !keyRE.MatchString(id) {
		id = newID(16)
	}
	c := &creation{done: make(chan struct{})}
	s.creations[id] = c
	go func() {
		c.box, c.err = s.create(context.Background(), req)
		s.mu.Lock()
		s.pending--
		s.mu.Unlock()
		close(c.done)
		time.AfterFunc(10*time.Minute, func() {
			s.mu.Lock()
			delete(s.creations, id)
			s.mu.Unlock()
		})
	}()
	return id, c, nil
}

func (s *Server) create(ctx context.Context, req CreateRequest) (_ *Sandbox, err error) {
	t0 := time.Now()
	b := &Sandbox{ID: newID(6), Name: req.Name, Image: req.Image, State: "starting", Created: t0, Token: newID(32), procs: map[string]*Proc{}, req: req}
	defer func() {
		if err != nil {
			b.image.Release()
		}
	}()
	var snap *Snapshot
	switch {
	case req.Snapshot != "":
		s.mu.Lock()
		snap = s.snaps[req.Snapshot]
		s.mu.Unlock()
		if snap == nil {
			return nil, bad("unknown snapshot %q", req.Snapshot)
		}
		if b.image, err = snap.image.Hold(); err != nil {
			return nil, err
		}
		b.Image, b.rootfs, b.env = snap.Req.Image, snap.rootfs, mergeEnv(snap.env, req.Env)
		if req.Workdir == "" {
			b.req.Workdir = snap.Req.Workdir
		}
		if req.User == "" {
			b.req.User = snap.Req.User
		}
		for _, l := range [][2]*int{{&b.req.MemoryMB, &snap.Req.MemoryMB}, {&b.req.DiskMB, &snap.Req.DiskMB}, {&b.req.MaxPids, &snap.Req.MaxPids}} {
			if *l[0] == 0 {
				*l[0] = *l[1]
			}
		}
		if req.CPUs == 0 {
			b.req.CPUs = snap.Req.CPUs
		}
		b.req.Packages = snap.Req.Packages // its files say so
		b.req.Volumes = snap.Req.Volumes   // its open files need the same mounts
	case req.Image == "" || req.Image == s.cfg.HostImage:
		b.Image, b.rootfs, b.env = s.cfg.HostImage, "/", mergeEnv(hostEnv(), req.Env)
		if b.req.Workdir == "" {
			b.req.Workdir, _ = os.Getwd()
		}
	default:
		if s.cfg.Images == nil {
			return nil, bad("image %q: this host only runs its own image", req.Image)
		}
		img, err := s.cfg.Images.Pull(ctx, req.Image)
		if err != nil {
			return nil, bad("pulling %s: %v", req.Image, err)
		}
		b.image = img
		if err := s.installGuest(img.Rootfs); err != nil {
			return nil, err
		}
		b.rootfs, b.env = img.Rootfs, mergeEnv(append([]string{defaultPath}, img.Env...), req.Env)
		if b.req.Workdir == "" {
			b.req.Workdir = img.WorkingDir
		}
		if b.req.User == "" {
			b.req.User = img.User
		}
	}
	if req.Packages != "" && snap == nil {
		var built time.Time
		if b.image != nil {
			built = b.image.Created
		}
		if b.req.Packages, err = resolvePackages(req.Packages, built); err != nil {
			return nil, err
		}
	}
	b.PullMS = float64(time.Since(t0).Microseconds()) / 1000
	if b.req.Workdir == "" {
		b.req.Workdir = "/"
	}
	if _, chosen := req.Env["OMP_NUM_THREADS"]; b.rootfs == "/" && req.CPUs > 0 && !chosen {
		// Jobs set it to the CPUs of the flavor, and nproc obeys it.
		b.env = mergeEnv(b.env, map[string]string{"OMP_NUM_THREADS": strconv.Itoa(int(math.Ceil(req.CPUs)))})
	}
	hasGPU := len(gpuDevices()) > 0
	b.gpu = hasGPU
	if req.GPU != nil {
		if *req.GPU && !hasGPU {
			return nil, bad("this Job has no GPU")
		}
		b.gpu = *req.GPU
	}
	if snap != nil {
		b.gpu = false // never in a snapshot
	}
	if b.gpu && b.rootfs != "/" {
		env := map[string]string{"LD_LIBRARY_PATH": gpuDir}
		for _, kv := range b.env {
			if k, v, _ := strings.Cut(kv, "="); k == "LD_LIBRARY_PATH" && v != "" {
				env[k] = v + ":" + gpuDir
			} else if k == "PATH" {
				env[k] = v + ":" + gpuDir
			}
		}
		b.env = mergeEnv(b.env, env)
	}
	fail := func(err error) (*Sandbox, error) {
		s.runsc("delete", "-force", b.ID).Run()
		if b.net != nil {
			b.net.Close()
		}
		os.RemoveAll(b.dir)
		return nil, err
	}
	b.dir = filepath.Join(s.cfg.StateDir, "b", b.ID)
	if err := os.MkdirAll(b.dir, 0o700); err != nil {
		return fail(err)
	}
	if err := s.writeBundle(b); err != nil {
		return fail(err)
	}
	policy := gateway.Policy{Mode: "all"}
	if req.Network != nil {
		policy = *req.Network
	} else if snap != nil && snap.Req.Network != nil {
		policy = *snap.Req.Network // a fork is never less confined than its source by accident
	}
	b.req.Network = &policy
	sock := filepath.Join(b.dir, "net.sock")
	if b.net, err = gateway.New(policy, packagesDate(b.req.Packages), sock); err != nil {
		return fail(bad("network: %v", err))
	}
	args := []string{"run", "-detach", "-bundle", b.dir}
	if snap != nil {
		snap.inUse.RLock()
		defer snap.inUse.RUnlock()
		args = []string{"restore", "-detach", "-bundle", b.dir, "-image-path", filepath.Join(s.cfg.StateDir, "s", snap.ID)}
	}
	// The sentry inherits these descriptors: files, not pipes, or Wait would block.
	log, err := os.Create(filepath.Join(b.dir, "runsc.log"))
	if err != nil {
		return fail(err)
	}
	defer log.Close()
	flags := []string{"--network=sandbox", "--network-proxy-path=" + sock, s.overlayFlag(&b.req)}
	if s.cfg.MaxBoxes <= 8 {
		// The default cache holds fewer files than an ordinary image. Each cached
		// file costs descriptors and ~10 KB, too much for a crowded host.
		flags = append(flags, "--dcache=50000")
	}
	show := s.volumes(b) // every other mount of the Job is hidden
	if b.gpu {
		flags = append(flags, "--nvproxy")
		if b.rootfs == "/" {
			show = append(show, "/usr/lib64", "/usr/lib/x86_64-linux-gnu", "/usr/bin", "/usr/lib/firmware")
		}
	}
	if len(show) > 0 {
		flags = append(flags, "--nested-show="+strings.Join(show, ","))
	}
	cmd := s.runsc(append(append(flags, args...), b.ID)...)
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Run(); err != nil {
		out, _ := os.ReadFile(log.Name())
		return fail(fmt.Errorf("starting sandbox: %v: %s", err, tail(out, 600)))
	}
	if snap == nil {
		if err := s.setup(b); err != nil {
			return fail(fmt.Errorf("starting sandbox: %v", err))
		}
	}
	b.logTotal = int64(min(b.req.DiskMB, maxLogMB)) << 20
	b.logBudget.Store(b.logTotal)
	b.mu.Lock()
	b.State, b.StartupMS = "running", float64(time.Since(t0).Microseconds())/1000
	b.mu.Unlock()
	s.mu.Lock()
	s.boxes[b.ID] = b
	s.mu.Unlock()
	go s.watch(b)
	return b, nil
}

func tail(b []byte, n int) string {
	if len(b) > n {
		b = b[len(b)-n:]
	}
	return strings.TrimSpace(string(b))
}

// watch notices a sandbox kernel that goes away on its own.
func (s *Server) watch(b *Sandbox) {
	out, err := s.runsc("wait", b.ID).CombinedOutput()
	b.mu.Lock()
	if b.State == "running" {
		b.State = "dead"
		if evs := s.oomEvents(b); b.Reason == "" && len(evs) > 0 && evs[len(evs)-1].Init {
			b.Reason = fmt.Sprintf("out of memory: over the sandbox's limit of %d MB", b.req.MemoryMB)
		}
		if b.Reason == "" {
			b.Reason = "the sandbox kernel exited"
			if err != nil {
				b.Reason += ": " + tail(out, 300)
			}
		}
	}
	procs := make([]*Proc, 0, len(b.procs))
	for _, p := range b.procs {
		procs = append(procs, p)
	}
	reason := b.Reason
	b.mu.Unlock()
	for _, p := range procs {
		p.finish(ExitInfo{Code: -1, Reason: "sandbox_died", Detail: reason})
	}
}

func (s *Server) Delete(b *Sandbox) {
	b.mu.Lock()
	b.State, b.Reason = "deleted", "deleted"
	b.mu.Unlock()
	s.runsc("delete", "-force", b.ID).Run()
	b.net.Close()
	b.image.Release()
	s.mu.Lock()
	delete(s.boxes, b.ID)
	s.mu.Unlock()
	os.RemoveAll(b.dir)
	time.AfterFunc(time.Minute, func() { // readers may still be at the end of a log
		b.mu.Lock()
		defer b.mu.Unlock()
		for id, p := range b.procs {
			p.log.Close()
			delete(b.procs, id)
		}
	})
	os.Remove(filepath.Join(s.cfg.StateDir, "oom", b.ID+".json"))
}

// prune forgets the oldest finished commands, to bound descriptors and disk. It needs b.mu.
func (b *Sandbox) prune() {
	var old []*Proc
	for _, p := range b.procs {
		p.mu.Lock()
		if p.Exit != nil && time.Since(p.ended) > 5*time.Minute {
			old = append(old, p)
		}
		p.mu.Unlock()
	}
	sort.Slice(old, func(i, j int) bool { return old[i].ended.Before(old[j].ended) })
	for _, p := range old {
		if len(b.procs) < 256 && b.logBudget.Load() > b.logTotal/2 {
			return
		}
		p.log.Close()
		b.logBudget.Add(p.size)
		delete(b.procs, p.ID)
	}
}

// forget drops a finished command and the output kept of it.
func (b *Sandbox) forget(p *Proc) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.procs[p.ID] == p {
		p.log.Close()
		b.logBudget.Add(p.size)
		delete(b.procs, p.ID)
	}
}

func (s *Server) DeleteSnapshot(id string) bool {
	s.mu.Lock()
	sn := s.snaps[id]
	delete(s.snaps, id)
	s.mu.Unlock()
	if sn == nil {
		return false
	}
	sn.inUse.Lock() // sandboxes being restored from it
	defer sn.inUse.Unlock()
	os.RemoveAll(filepath.Join(s.cfg.StateDir, "s", id))
	sn.image.Release()
	return true
}

func (s *Server) Snapshot(b *Sandbox) (_ *Snapshot, err error) {
	if b.gpu {
		// A checkpoint while CUDA is in use fails and ends the sandbox.
		return nil, bad("a sandbox with a GPU cannot be snapshotted: create it with gpu=false")
	}
	full := func() error { // needs s.mu
		kept := int64(0)
		for _, sn := range s.snaps {
			kept += sn.SizeKB
		}
		if kept > maxSnapshotsMB<<10 {
			return bad("the snapshots of this host use %d MB: delete some", kept>>10)
		}
		return nil
	}
	s.mu.Lock()
	err = full()
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	sn := &Snapshot{ID: newID(6), From: b.ID, Created: time.Now(), Req: b.req, rootfs: b.rootfs, env: b.env}
	sn.Req.Image = b.Image
	if sn.image, err = b.image.Hold(); err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			sn.image.Release()
		}
	}()
	dir := filepath.Join(s.cfg.StateDir, "s", sn.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if out, err := s.runsc("checkpoint", "-leave-running", "-image-path", dir, b.ID).CombinedOutput(); err != nil {
		os.RemoveAll(dir)
		return nil, fmt.Errorf("snapshot: %v: %s", err, tail(out, 600))
	}
	filepath.Walk(dir, func(_ string, fi os.FileInfo, err error) error {
		if err == nil {
			sn.SizeKB += fi.Size() / 1024
		}
		return nil
	})
	s.mu.Lock()
	err = full() // others may have been taken meanwhile
	if err == nil {
		s.snaps[sn.ID] = sn
	}
	s.mu.Unlock()
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	return sn, nil
}

func (r *ExecRequest) argv() ([]string, error) {
	var str string
	if json.Unmarshal(r.Cmd, &str) == nil && str != "" {
		return []string{"/bin/sh", "-c", str}, nil
	}
	var argv []string
	if json.Unmarshal(r.Cmd, &argv) == nil && len(argv) > 0 {
		return argv, nil
	}
	return nil, bad("cmd must be a non-empty string or list of strings")
}

func (b *Sandbox) deadReason() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Reason
}

func (s *Server) Exec(b *Sandbox, r ExecRequest) (*Proc, error) {
	argv, err := r.argv()
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	state, reason := b.State, b.Reason
	b.mu.Unlock()
	if state != "running" {
		return nil, bad("sandbox is %s: %s", state, reason)
	}
	id := r.ID
	if id == "" {
		id = newID(6)
	} else if !keyRE.MatchString(id) {
		return nil, bad("id must be 16 to 64 hexadecimal digits")
	}
	p := &Proc{ID: id, budget: &b.logBudget, Cmd: argv, User: r.User, Tag: r.Tag, Started: time.Now(), changed: make(chan struct{}), done: make(chan struct{})}
	p.pidFile = filepath.Join(b.dir, p.ID+".pid")
	b.mu.Lock()
	if same := b.procs[p.ID]; same != nil { // the client asks again after a lost answer
		b.mu.Unlock()
		return same, nil
	}
	b.prune()
	if p.log, err = os.Create(filepath.Join(b.dir, p.ID+".log")); err == nil {
		b.procs[p.ID] = p
	}
	b.mu.Unlock()
	if err != nil {
		return nil, err
	}
	cwd := r.Cwd
	if cwd == "" {
		cwd = b.req.Workdir
	} else if !filepath.IsAbs(cwd) {
		cwd = filepath.Join(b.req.Workdir, cwd)
	}
	user := r.User
	if user == "" {
		user = b.req.User
	}
	args := []string{"exec", "-cwd", cwd, "-internal-pid-file", p.pidFile}
	for _, kv := range mergeEnv(b.env, r.Env) {
		args = append(args, "-env", kv)
	}
	args = append(args, b.ID)
	if (user != "" && user != "root" && user != "0") || r.TTY {
		// The helper resolves names and groups with the sandbox's own files.
		args = append(args, s.cfg.Guest, "exec", "-user", user, "-tty="+strconv.FormatBool(r.TTY), "--")
	}
	var stdin io.Reader
	if r.Stdin != "" {
		stdin = strings.NewReader(r.Stdin)
	}
	cmd := s.runsc(append(args, argv...)...)
	ooms := len(s.oomEvents(b))
	if err := p.start(cmd, stdin, r.OpenStdin && stdin == nil, func(info *ExitInfo) {
		os.Remove(p.pidFile)
		dead := b.deadReason()
		// The end of the sandbox reaches us a moment after that of its commands.
		for i := 0; i < 10 && dead == "" && (info.Code < 0 || info.Code >= 128); i++ {
			time.Sleep(20 * time.Millisecond)
			dead = b.deadReason()
		}
		if dead != "" { // its kernel was ended, and took the command with it
			*info = ExitInfo{Code: -1, Reason: "sandbox_died", Detail: dead}
			return
		}
		if evs := s.oomEvents(b); len(evs) > ooms && info.Code != 0 {
			e := evs[len(evs)-1]
			info.Reason = "out_of_memory"
			info.Detail = fmt.Sprintf("%s was killed using %d MB; the sandbox may use %d MB", e.Process, e.RSS>>20, b.req.MemoryMB)
		}
	}); err != nil {
		p.finish(ExitInfo{Code: -1, Reason: "start_failed", Detail: err.Error()})
	}
	if r.Timeout > 0 {
		go func() {
			select {
			case <-p.done:
			case <-time.After(time.Duration(r.Timeout * float64(time.Second))):
				p.setReason("timeout")
				for i := 0; i < 5; i++ {
					s.Kill(b, p, "KILL")
					select {
					case <-p.done:
						return
					case <-time.After(200 * time.Millisecond):
					}
				}
				p.finish(ExitInfo{Code: -1})
			}
		}()
	}
	return p, nil
}

// StartService runs a command as a child of the sandbox's init, so that it goes
// on in snapshots and forks. Its output goes to a file of the sandbox.
func (s *Server) StartService(b *Sandbox, r ExecRequest) (map[string]any, error) {
	argv, err := r.argv()
	if err != nil {
		return nil, err
	}
	svc := guest.Service{Argv: argv, Env: mergeEnv(b.env, r.Env), Cwd: r.Cwd, User: r.User, Log: "/var/log/sbx/" + newID(6) + ".log"}
	if !filepath.IsAbs(svc.Cwd) {
		svc.Cwd = filepath.Join(b.req.Workdir, svc.Cwd)
	}
	if svc.User == "" {
		svc.User = b.req.User
	}
	in, _ := json.Marshal(svc)
	out, err := s.helper(b, in, "spawn")
	if err != nil {
		return nil, bad("starting service: %v", err)
	}
	pid, _ := strconv.Atoi(out)
	return map[string]any{"pid": pid, "log": svc.Log}, nil
}

// dialPort connects to a port of the sandbox: through its network interface, or
// from inside when the server listens on loopback only.
func (s *Server) dialPort(ctx context.Context, b *Sandbox, port int) (net.Conn, error) {
	if c, err := b.net.Dial(ctx, port); err == nil {
		return c, nil
	}
	cmd := s.runsc("exec", b.ID, s.cfg.Guest, "connect", strconv.Itoa(port))
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	hello := make([]byte, 1)
	stop := context.AfterFunc(ctx, func() { cmd.Process.Kill() })
	slow := time.AfterFunc(10*time.Second, func() { cmd.Process.Kill() })
	_, err = io.ReadFull(out, hello)
	slow.Stop()
	if stop(); err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return nil, fmt.Errorf("nothing listens on port %d", port)
	}
	ours, theirs := net.Pipe()
	go func() { io.Copy(in, theirs); cmd.Process.Kill() }() // `ours` was closed
	go func() { io.Copy(theirs, out); theirs.Close(); cmd.Process.Kill(); cmd.Wait() }()
	return ours, nil
}

// Kill signals the process and all its descendants, also those that left its
// group or session.
func (s *Server) Kill(b *Sandbox, p *Proc, sig string) error {
	over := func(wait time.Duration) bool {
		select {
		case <-p.done:
			return true
		case <-time.After(wait):
			return false
		}
	}
	if sig == "KILL" || sig == "TERM" {
		p.mu.Lock()
		p.killed = true
		p.mu.Unlock()
	}
	// On a busy host a command takes a while to get its pid.
	pid := ""
	for t0 := time.Now(); pid == ""; {
		raw, _ := os.ReadFile(p.pidFile)
		if pid = strings.TrimSpace(string(raw)); pid != "" {
			break
		}
		if over(10 * time.Millisecond) {
			return nil
		}
		if time.Since(t0) > 20*time.Second {
			return errors.New("the process has not started yet")
		}
	}
	_, err := s.helper(b, nil, "kill", sig, pid)
	for i := 0; sig == "KILL" && i < 10; i++ {
		if over(300 * time.Millisecond) {
			return nil
		}
		// The sandbox may have replaced the helper: its kernel has the last word.
		// It fails for a process that is gone, whose end may not have reached us yet.
		err = s.runsc("kill", "-pid", pid, b.ID, "KILL").Run()
	}
	if err != nil && over(300*time.Millisecond) {
		return nil // it ended on its own
	}
	return err
}
