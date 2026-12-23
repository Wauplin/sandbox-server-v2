package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Wauplin/sandbox-server-v2/internal/gateway"
)

const Version = "2.0.0-v0.4"

func New(cfg Config) (*Server, error) {
	for _, d := range []string{"r", "b", "s", "o", "oom"} {
		if err := os.MkdirAll(filepath.Join(cfg.StateDir, d), 0o700); err != nil {
			return nil, err
		}
	}
	s := &Server{cfg: cfg, boxes: map[string]*Sandbox{}, creations: map[string]*creation{}, snaps: map[string]*Snapshot{}, active: time.Now(), start: time.Now()}
	go s.guardMemory()
	if cfg.V1 == "pool" {
		go func() {
			for range time.Tick(time.Second) {
				s.evictIdle()
			}
		}()
	}
	if cfg.Idle > 0 {
		go s.idleLoop()
	}
	return s, nil
}

func (s *Server) idleLoop() {
	for range time.Tick(time.Second) {
		s.mu.Lock()
		busy := s.conns > 0 || s.pending > 0
		for _, b := range s.boxes {
			b.mu.Lock()
			// A pool goes on as long as it holds sandboxes: each has its own timeout.
			busy = busy || b.runningProc() || s.cfg.V1 == "pool"
			b.mu.Unlock()
		}
		if busy {
			s.active = time.Now()
		}
		idle := time.Since(s.active)
		s.mu.Unlock()
		if idle > s.cfg.Idle {
			s.cfg.OnIdle()
		}
	}
}

// runningProc needs b.mu.
func (b *Sandbox) runningProc() bool {
	for _, p := range b.procs {
		select {
		case <-p.done:
		default:
			return true
		}
	}
	return false
}

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, err error) {
	code := 500
	var br badRequest
	if errors.As(err, &br) {
		code = 400
	} else if errors.Is(err, errNotFound) {
		code = 404
	}
	reply(w, code, map[string]string{"error": err.Error()})
}

func same(a, b string) bool {
	return a != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	if s.cfg.V1 != "" {
		s.v1Routes(mux)
	}
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.V1 != "" {
			reply(w, 200, s.v1Health(r))
			return
		}
		reply(w, 200, map[string]any{"status": "ok", "version": Version, "uptime_ms": time.Since(s.start).Milliseconds()})
	})
	host := func(h func(http.ResponseWriter, *http.Request) error) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !same(r.Header.Get("X-Sandbox-Token"), s.cfg.Token) {
				reply(w, 401, map[string]string{"error": "invalid token"})
				return
			}
			s.track(w, func() error { return h(w, r) })
		}
	}
	box := func(h func(http.ResponseWriter, *http.Request, *Sandbox) error) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			tok := r.Header.Get("X-Sandbox-Token")
			s.mu.Lock()
			b := s.boxes[r.PathValue("id")]
			s.mu.Unlock()
			isHost := same(tok, s.cfg.Token)
			if !isHost && (b == nil || !same(tok, b.Token)) {
				reply(w, 401, map[string]string{"error": "invalid token"})
				return
			}
			s.track(w, func() error {
				if b == nil {
					return errNotFound
				}
				return h(w, r, b)
			})
		}
	}
	proc := func(h func(http.ResponseWriter, *http.Request, *Sandbox, *Proc) error) http.HandlerFunc {
		return box(func(w http.ResponseWriter, r *http.Request, b *Sandbox) error {
			b.mu.Lock()
			p := b.procs[r.PathValue("pid")]
			b.mu.Unlock()
			if p == nil {
				return errNotFound
			}
			return h(w, r, b, p)
		})
	}

	mux.HandleFunc("POST /v2/sandboxes", host(func(w http.ResponseWriter, r *http.Request) error {
		var req CreateRequest
		if err := decode(r, &req); err != nil {
			return err
		}
		id, c, err := s.Begin(req)
		if err != nil {
			return err
		}
		return awaitCreation(w, r, id, c)
	}))
	mux.HandleFunc("GET /v2/creations/{cid}", host(func(w http.ResponseWriter, r *http.Request) error {
		s.mu.Lock()
		c := s.creations[r.PathValue("cid")]
		s.mu.Unlock()
		if c == nil {
			return errNotFound
		}
		return awaitCreation(w, r, r.PathValue("cid"), c)
	}))
	mux.HandleFunc("GET /v2/sandboxes", host(func(w http.ResponseWriter, r *http.Request) error {
		s.mu.Lock()
		boxes := make([]*Sandbox, 0, len(s.boxes))
		for _, b := range s.boxes {
			boxes = append(boxes, b)
		}
		s.mu.Unlock()
		out := []any{}
		for _, b := range boxes {
			out = append(out, b.view(false))
		}
		reply(w, 200, out)
		return nil
	}))
	mux.HandleFunc("GET /v2/sandboxes/{id}", box(func(w http.ResponseWriter, r *http.Request, b *Sandbox) error {
		reply(w, 200, b.view(false))
		return nil
	}))
	mux.HandleFunc("DELETE /v2/sandboxes/{id}", box(func(w http.ResponseWriter, r *http.Request, b *Sandbox) error {
		s.Delete(b)
		w.WriteHeader(204)
		return nil
	}))
	mux.HandleFunc("POST /v2/sandboxes/{id}/snapshot", host(func(w http.ResponseWriter, r *http.Request) error {
		// Host token only: snapshots take disk space that no sandbox limit covers.
		s.mu.Lock()
		b := s.boxes[r.PathValue("id")]
		s.mu.Unlock()
		if b == nil {
			return errNotFound
		}
		sn, err := s.Snapshot(b)
		if err != nil {
			return err
		}
		reply(w, 201, sn)
		return nil
	}))
	mux.HandleFunc("DELETE /v2/snapshots/{id}", host(func(w http.ResponseWriter, r *http.Request) error {
		if !s.DeleteSnapshot(r.PathValue("id")) {
			return errNotFound
		}
		w.WriteHeader(204)
		return nil
	}))
	mux.HandleFunc("PUT /v2/sandboxes/{id}/network", host(func(w http.ResponseWriter, r *http.Request) error {
		// Host token only: whoever holds the sandbox's own token may be the agent.
		s.mu.Lock()
		b := s.boxes[r.PathValue("id")]
		s.mu.Unlock()
		if b == nil {
			return errNotFound
		}
		var p gateway.Policy
		if err := decode(r, &p); err != nil {
			return err
		}
		if err := s.SetNetwork(b, p); err != nil {
			return err
		}
		w.WriteHeader(204)
		return nil
	}))
	mux.HandleFunc("/v2/sandboxes/{id}/ports/{port}/{path...}", box(func(w http.ResponseWriter, r *http.Request, b *Sandbox) error {
		_, raw, _ := strings.Cut(strings.TrimPrefix(r.URL.EscapedPath(), "/v2/sandboxes/"), "/ports/")
		_, raw, _ = strings.Cut(raw, "/")
		return s.proxyPort(w, r, b, "/"+raw)
	}))
	mux.HandleFunc("POST /v2/sandboxes/{id}/exec", box(func(w http.ResponseWriter, r *http.Request, b *Sandbox) error {
		var req ExecRequest
		if err := decode(r, &req); err != nil {
			return err
		}
		p, err := s.Exec(b, req)
		if err != nil {
			return err
		}
		w.Header().Set("X-Process-Id", p.ID)
		if req.Background {
			reply(w, 201, map[string]string{"id": p.ID})
			return nil
		}
		streamTo(w, r, p, 0)
		return nil
	}))
	mux.HandleFunc("POST /v2/sandboxes/{id}/services", box(func(w http.ResponseWriter, r *http.Request, b *Sandbox) error {
		var req ExecRequest
		if err := decode(r, &req); err != nil {
			return err
		}
		svc, err := s.StartService(b, req)
		if err != nil {
			return err
		}
		reply(w, 201, svc)
		return nil
	}))
	mux.HandleFunc("GET /v2/sandboxes/{id}/processes", box(func(w http.ResponseWriter, r *http.Request, b *Sandbox) error {
		b.mu.Lock()
		defer b.mu.Unlock()
		out := []any{}
		for _, p := range b.procs {
			out = append(out, p.view())
		}
		reply(w, 200, out)
		return nil
	}))
	mux.HandleFunc("GET /v2/sandboxes/{id}/processes/{pid}", proc(func(w http.ResponseWriter, r *http.Request, b *Sandbox, p *Proc) error {
		reply(w, 200, p.view())
		return nil
	}))
	mux.HandleFunc("GET /v2/sandboxes/{id}/processes/{pid}/output", proc(func(w http.ResponseWriter, r *http.Request, b *Sandbox, p *Proc) error {
		off, _ := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
		if off < 0 {
			return bad("offset must be positive")
		}
		streamTo(w, r, p, off)
		return nil
	}))
	mux.HandleFunc("POST /v2/sandboxes/{id}/processes/{pid}/stdin", proc(func(w http.ResponseWriter, r *http.Request, b *Sandbox, p *Proc) error {
		if p.stdin == nil {
			return bad("process was not started with open_stdin")
		}
		_, err := io.Copy(p.stdin, r.Body)
		if r.URL.Query().Get("close") == "true" {
			p.stdin.Close()
		}
		if err != nil {
			return bad("stdin: %v", err)
		}
		w.WriteHeader(204)
		return nil
	}))
	mux.HandleFunc("POST /v2/sandboxes/{id}/processes/{pid}/kill", proc(func(w http.ResponseWriter, r *http.Request, b *Sandbox, p *Proc) error {
		sig := r.URL.Query().Get("signal")
		if sig == "" {
			sig = "KILL"
		}
		if err := s.Kill(b, p, sig); err != nil {
			return err
		}
		w.WriteHeader(204)
		return nil
	}))
	// Files: the helper runs inside the sandbox, so its kernel applies every rule.
	mux.HandleFunc("GET /v2/sandboxes/{id}/files/{op}", box(s.files))
	mux.HandleFunc("PUT /v2/sandboxes/{id}/files/{op}", box(s.files))
	mux.HandleFunc("POST /v2/sandboxes/{id}/files/{op}", box(s.files))
	return mux
}

// proxyPort forwards a request to a port of the sandbox; raw is the escaped path there.
func (s *Server) proxyPort(w http.ResponseWriter, r *http.Request, b *Sandbox, raw string) error {
	port, err := strconv.Atoi(r.PathValue("port"))
	if err != nil || port < 1 || port > 65535 {
		return bad("invalid port")
	}
	(&httputil.ReverseProxy{
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL.Scheme, p.Out.URL.Host = "http", "localhost:"+strconv.Itoa(port)
			p.Out.URL.Path, p.Out.URL.RawPath = "/"+r.PathValue("path"), raw
			p.Out.Host = p.Out.URL.Host
			p.Out.Header.Del("X-Sandbox-Token") // never shown to the sandbox
			p.Out.Header.Del("Authorization")
		},
		Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return s.dialPort(ctx, b, port)
		}},
		FlushInterval: -1,
	}).ServeHTTP(w, r)
	return nil
}

// files maps an operation to `guest <op> …`, streaming the body in and stdout out.
func (s *Server) files(w http.ResponseWriter, r *http.Request, b *Sandbox) error {
	q, op := r.URL.Query(), r.PathValue("op")
	reads := op == "read" || op == "list" || op == "stat" || op == "tar"
	writes := op == "write" || op == "untar" || op == "delete" || op == "mkdir"
	if !(reads && r.Method == "GET") && !(writes && r.Method != "GET") {
		return errNotFound
	}
	path := q.Get("path")
	if path == "" {
		return bad("path is required")
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(b.req.Workdir, path)
	}
	user := q.Get("user")
	if user == "" {
		user = b.req.User
	}
	args := []string{"exec", b.ID, s.cfg.Guest, "file", "-user", user, "-mode", q.Get("mode"), "-offset", def(q.Get("offset"), "0"), "-length", def(q.Get("length"), "-1"), "-truncate=" + def(q.Get("truncate"), "true"), "-follow=" + def(q.Get("follow"), "false"), op, path}
	return s.runHelper(w, r, writes, op == "read" || op == "tar", args)
}

// runFile runs a file operation as the user of the sandbox.
func (s *Server) runFile(w http.ResponseWriter, r *http.Request, b *Sandbox, writes, raw bool, args ...string) error {
	return s.runHelper(w, r, writes, raw, append([]string{"exec", b.ID, s.cfg.Guest, "file", "-user", b.req.User}, args...))
}

func (s *Server) runHelper(w http.ResponseWriter, r *http.Request, writes, raw bool, args []string) error {
	cmd := s.runscCtx(r.Context(), args...) // ends with the request
	if writes {
		cmd.Stdin = r.Body
	}
	var stderr lastBytes
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	// Decide the status on the first byte: errors come before any output.
	buf := make([]byte, 1<<20)
	n, rerr := io.ReadAtLeast(out, buf, 1)
	sent := false
	if n > 0 {
		sent = true
		w.Header().Set("Content-Type", map[bool]string{true: "application/octet-stream", false: "application/json"}[raw])
		w.Write(buf[:n])
	}
	if rerr == nil {
		io.CopyBuffer(struct{ io.Writer }{w}, out, buf)
	}
	err = cmd.Wait()
	msg := tail(stderr.b, 2000)
	switch {
	case err == nil && !sent:
		w.WriteHeader(200)
	case err != nil && sent:
		// The status has left already: a broken connection is the only way to say it.
		panic(http.ErrAbortHandler)
	case err != nil:
		if cmd.ProcessState.ExitCode() == 44 {
			reply(w, 404, map[string]string{"error": msg})
			return nil
		}
		return bad("%s", def(msg, err.Error()))
	}
	return nil
}

func def(a, b string) string {
	if a == "" {
		return b
	}
	return a
}

func (b *Sandbox) view(withToken bool) map[string]any {
	b.mu.Lock()
	defer b.mu.Unlock()
	v := map[string]any{"id": b.ID, "name": b.Name, "image": b.Image, "state": b.State, "reason": b.Reason, "created": b.Created, "startup_ms": b.StartupMS, "pull_ms": b.PullMS, "network": b.req.Network, "memory_mb": b.req.MemoryMB, "disk_mb": b.req.DiskMB, "cpus": b.req.CPUs, "gpu": b.gpu}
	if withToken {
		v["token"] = b.Token
	}
	return v
}

func (p *Proc) view() map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	return map[string]any{"id": p.ID, "cmd": p.Cmd, "user": p.User, "tag": p.Tag, "started": p.Started, "running": p.Exit == nil, "exit": p.Exit, "output_size": p.size + int64(len(p.last))}
}

func streamTo(w http.ResponseWriter, r *http.Request, p *Proc, off int64) {
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)
	f := http.NewResponseController(w)
	p.stream(w, func() { f.Flush() }, off, r.Context().Done())
}

// track counts an authenticated request as activity, for the idle timeout.
func (s *Server) track(w http.ResponseWriter, h func() error) {
	s.mu.Lock()
	s.conns++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.conns--
		s.active = time.Now()
		s.mu.Unlock()
	}()
	if err := h(); err != nil {
		fail(w, err)
	}
}

func awaitCreation(w http.ResponseWriter, r *http.Request, id string, c *creation) error {
	select {
	case <-c.done:
		if c.err != nil {
			return c.err
		}
		reply(w, 201, c.box.view(true))
	case <-time.After(20 * time.Second):
		reply(w, 202, map[string]string{"creation": id})
	case <-r.Context().Done():
	}
	return nil
}

func decode(r *http.Request, v any) error {
	d := json.NewDecoder(io.LimitReader(r.Body, 64<<20))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil && err != io.EOF {
		return bad("invalid request body: %v", err)
	}
	return nil
}
