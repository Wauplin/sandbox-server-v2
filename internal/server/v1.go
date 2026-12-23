package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Wauplin/sandbox-server-v2/internal/gateway"
)

// The HTTP API of huggingface/sandbox-server (protocol 3), so that the Sandbox and
// SandboxPool classes of huggingface_hub run on this server as they are.
// SBX_V1=dedicated serves one sandbox, the Job's own image, under /v1/*.
// SBX_V1=pool serves many under /v1/sandboxes/{id}/*.
const v1Protocol = 3

// proxyDir is where a server of the sandbox may listen on <port>.sock instead of a port.
const proxyDir = "/run/sbx-proxy"

type v1Box struct {
	idle   time.Duration // 0: never deleted
	active time.Time
	conns  int
}

type v1Proc struct {
	cmd json.RawMessage // as the client sent it
	pid int
}

// v1Env takes numbers and booleans too: clients send the values as they got them.
type v1Env map[string]string

func (e *v1Env) UnmarshalJSON(b []byte) error {
	raw := map[string]json.RawMessage{}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	*e = v1Env{}
	for k, v := range raw {
		var s string
		if json.Unmarshal(v, &s) != nil {
			s = string(v)
		}
		(*e)[k] = s
	}
	return nil
}

// v1Policy translates "none" and {"allow": […]}.
func v1Policy(raw json.RawMessage) (*gateway.Policy, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	p := gateway.Policy{Mode: "allow"}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if s != "none" {
			return nil, bad(`network: %q is neither "none" nor {"allow": […]}`, s)
		}
		p.Mode = "none"
	} else {
		var allow struct {
			Allow *[]string `json:"allow"`
		}
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if err := d.Decode(&allow); err != nil || allow.Allow == nil {
			return nil, bad(`network must be "none" or {"allow": […]}`)
		}
		p.Allow = *allow.Allow
	}
	if err := p.Validate(); err != nil {
		return nil, bad("%v", err)
	}
	return &p, nil
}

func (s *Server) v1Create(env map[string]string, network json.RawMessage, idle time.Duration) (*Sandbox, error) {
	policy, err := v1Policy(network)
	if err != nil {
		return nil, err
	}
	all := map[string]string{"SBX_PROXY_DIR": proxyDir}
	for k, v := range env {
		all[k] = v
	}
	req := CreateRequest{Env: all, Network: policy}
	if wd, _ := os.Getwd(); wd == "/" || wd == "" {
		// Relative paths of the file API and commands start in the same folder.
		if req.Workdir = os.Getenv("HOME"); req.Workdir == "" || req.Workdir == "/" {
			req.Workdir = "/root"
		}
	}
	_, c, err := s.Begin(req)
	if err != nil {
		return nil, err
	}
	<-c.done
	if c.err != nil {
		return nil, c.err
	}
	b := c.box
	b.mu.Lock()
	b.v1 = v1Box{idle: idle, active: time.Now()}
	b.mu.Unlock()
	return b, nil
}

// StartDedicated makes the one sandbox of a dedicated Job.
func (s *Server) StartDedicated() error {
	raw := os.Getenv("SBX_NETWORK")
	if raw != "" && !json.Valid([]byte(raw)) {
		return errors.New("SBX_NETWORK is not JSON")
	}
	b, err := s.v1Create(nil, json.RawMessage(raw), 0)
	s.dedicated = b
	return err
}

// evictIdle deletes the sandboxes of a pool that nobody uses.
func (s *Server) evictIdle() {
	s.mu.Lock()
	boxes := make([]*Sandbox, 0, len(s.boxes))
	for _, b := range s.boxes {
		boxes = append(boxes, b)
	}
	s.mu.Unlock()
	for _, b := range boxes {
		b.mu.Lock()
		busy := b.v1.conns > 0 || b.runningProc()
		if busy {
			b.v1.active = time.Now()
		}
		idle := b.v1.idle > 0 && time.Since(b.v1.active) > b.v1.idle
		b.mu.Unlock()
		if idle {
			s.Delete(b)
		}
	}
}

func (s *Server) v1Routes(mux *http.ServeMux) {
	pool := s.cfg.V1 == "pool"
	prefix := "/v1"
	if pool {
		prefix = "/v1/sandboxes/{id}"
	}
	deny := func(w http.ResponseWriter) { reply(w, 401, map[string]string{"error": "invalid token"}) }
	host := func(h func(http.ResponseWriter, *http.Request) error) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !same(r.Header.Get("X-Sandbox-Token"), s.cfg.Token) {
				deny(w)
				return
			}
			if err := h(w, r); err != nil {
				fail(w, err)
			}
		}
	}
	// In a pool, only a sandbox's own token opens it: not the token of the host.
	box := func(h func(http.ResponseWriter, *http.Request, *Sandbox) error) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			b, want := s.dedicated, s.cfg.Token
			if pool {
				s.mu.Lock()
				b = s.boxes[r.PathValue("id")]
				s.mu.Unlock()
				if b == nil {
					if same(r.Header.Get("X-Sandbox-Token"), s.cfg.Token) {
						fail(w, errNotFound)
					} else {
						deny(w)
					}
					return
				}
				want = b.Token
			}
			if !same(r.Header.Get("X-Sandbox-Token"), want) {
				deny(w)
				return
			}
			b.mu.Lock()
			b.v1.conns++
			b.mu.Unlock()
			defer func() {
				b.mu.Lock()
				b.v1.conns--
				b.v1.active = time.Now()
				b.mu.Unlock()
			}()
			s.track(w, func() error { return h(w, r, b) })
		}
	}

	if pool {
		mux.HandleFunc("GET /v1/sandboxes", host(s.v1List))
		mux.HandleFunc("POST /v1/sandboxes", host(s.v1CreateMany))
		mux.HandleFunc("DELETE /v1/sandboxes", host(func(w http.ResponseWriter, r *http.Request) error {
			s.mu.Lock()
			boxes := make([]*Sandbox, 0, len(s.boxes))
			for _, b := range s.boxes {
				boxes = append(boxes, b)
			}
			s.mu.Unlock()
			for _, b := range boxes {
				s.Delete(b)
			}
			reply(w, 200, map[string]int{"deleted": len(boxes)})
			return nil
		}))
		mux.HandleFunc("GET /v1/sandboxes/{id}/token", host(func(w http.ResponseWriter, r *http.Request) error {
			s.mu.Lock()
			b := s.boxes[r.PathValue("id")]
			s.mu.Unlock()
			if b == nil {
				return errNotFound
			}
			reply(w, 200, map[string]string{"id": b.ID, "token": b.Token})
			return nil
		}))
		mux.HandleFunc("DELETE /v1/sandboxes/{id}", box(func(w http.ResponseWriter, r *http.Request, b *Sandbox) error {
			s.Delete(b)
			reply(w, 200, map[string]any{"id": b.ID, "deleted": true})
			return nil
		}))
	}
	mux.HandleFunc("POST "+prefix+"/exec", box(s.v1Exec))
	mux.HandleFunc("POST "+prefix+"/processes", box(func(w http.ResponseWriter, r *http.Request, b *Sandbox) error {
		req, cmd, err := v1ExecRequest(r)
		if err != nil {
			return err
		}
		return s.v1Background(w, b, req, cmd)
	}))
	mux.HandleFunc("GET "+prefix+"/processes", box(s.v1Processes))
	mux.HandleFunc("DELETE "+prefix+"/processes/{pid}", box(func(w http.ResponseWriter, r *http.Request, b *Sandbox) error {
		b.mu.Lock()
		p := b.procs[r.PathValue("pid")]
		b.mu.Unlock()
		killed := false
		if p != nil && p.v1 != nil {
			select {
			case <-p.done:
			default:
				if err := s.Kill(b, p, "KILL"); err != nil {
					return err
				}
				killed = true
			}
			b.forget(p)
		}
		reply(w, 200, map[string]any{"id": r.PathValue("pid"), "killed": killed})
		return nil
	}))
	mux.HandleFunc("GET "+prefix+"/files/{op}", box(s.v1Files))
	mux.HandleFunc("PUT "+prefix+"/files/{op}", box(s.v1Files))
	mux.HandleFunc("POST "+prefix+"/files/{op}", box(s.v1Files))
	mux.HandleFunc("DELETE "+prefix+"/files/{op}", box(s.v1Files))
	proxy := box(func(w http.ResponseWriter, r *http.Request, b *Sandbox) error {
		_, rest, _ := strings.Cut(r.URL.EscapedPath(), "/proxy/")
		_, raw, _ := strings.Cut(rest, "/")
		return s.proxyPort(w, r, b, "/"+raw)
	})
	mux.HandleFunc(prefix+"/proxy/{port}", proxy)
	mux.HandleFunc(prefix+"/proxy/{port}/{path...}", proxy)
}

func (s *Server) v1Health(r *http.Request) map[string]any {
	v := map[string]any{"status": "ok", "protocol": v1Protocol}
	if same(r.Header.Get("X-Sandbox-Token"), s.cfg.Token) {
		s.mu.Lock()
		v["sandboxes"] = len(s.boxes)
		s.mu.Unlock()
		v["version"], v["uptime_ms"], v["mode"] = Version, time.Since(s.start).Milliseconds(), s.cfg.V1
		if raw := os.Getenv("SBX_NETWORK"); raw != "" && s.cfg.V1 == "dedicated" {
			v["network"] = json.RawMessage(raw) // as asked: the client compares
		}
	}
	return v
}

func (s *Server) v1List(w http.ResponseWriter, r *http.Request) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []any{}
	for _, b := range s.boxes {
		b.mu.Lock()
		if b.State == "running" {
			out = append(out, map[string]any{"id": b.ID, "created_at_ms": b.Created.UnixMilli()})
		}
		b.mu.Unlock()
	}
	reply(w, 200, out)
	return nil
}

func (s *Server) v1CreateMany(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Count   int             `json:"count"`
		Env     v1Env           `json:"env"`
		Idle    float64         `json:"idle_timeout_secs"`
		Network json.RawMessage `json:"network"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		return bad("invalid request body: %v", err)
	}
	count, made := max(req.Count, 1), []any{}
	for len(made) < count {
		b, err := s.v1Create(req.Env, req.Network, time.Duration(req.Idle*float64(time.Second)))
		if errors.Is(err, errFull) {
			break // not an error: the client places the rest on another host
		} else if err != nil {
			return err
		}
		item := map[string]any{"id": b.ID, "token": b.Token, "home": b.req.Workdir, "confinement": "gvisor"}
		if len(req.Network) > 0 {
			item["network"] = req.Network
		}
		made = append(made, item)
	}
	reply(w, 200, map[string]any{"sandboxes": made, "rejected": count - len(made)})
	return nil
}

func v1ExecRequest(r *http.Request) (ExecRequest, json.RawMessage, error) {
	var req struct {
		Cmd        json.RawMessage `json:"cmd"`
		Shell      *bool           `json:"shell"`
		Env        v1Env           `json:"env"`
		Cwd        string          `json:"cwd"`
		Timeout    float64         `json:"timeout"`
		Stdin      string          `json:"stdin"`
		Background bool            `json:"background"`
		Tag        string          `json:"tag"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 16<<20)).Decode(&req); err != nil {
		return ExecRequest{}, nil, bad("invalid JSON body: %v", err)
	}
	text := len(req.Cmd) > 0 && req.Cmd[0] == '"'
	if req.Shell != nil && *req.Shell != text {
		return ExecRequest{}, nil, bad("shell=%v does not match the type of 'cmd'", *req.Shell)
	}
	return ExecRequest{Cmd: req.Cmd, Env: req.Env, Cwd: req.Cwd, Timeout: req.Timeout, Stdin: req.Stdin, Background: req.Background, Tag: req.Tag}, req.Cmd, nil
}

func (s *Server) v1Exec(w http.ResponseWriter, r *http.Request, b *Sandbox) error {
	req, cmd, err := v1ExecRequest(r)
	if err != nil {
		return err
	}
	if req.Background {
		return s.v1Background(w, b, req, cmd)
	}
	p, err := s.Exec(b, req)
	if err != nil {
		return err
	}
	defer b.forget(p) // nobody can ask for its output again
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)
	f := http.NewResponseController(w)
	p.stream(&v1Writer{w: w, p: p}, func() { f.Flush() }, 0, r.Context().Done())
	select {
	case <-p.done:
	default: // the client left, and nothing can attach to this command again
		s.Kill(b, p, "KILL")
	}
	return nil
}

func (s *Server) v1Background(w http.ResponseWriter, b *Sandbox, req ExecRequest, cmd json.RawMessage) error {
	req.Timeout, req.Stdin = 0, ""
	p, err := s.Exec(b, req)
	if err != nil {
		return err
	}
	pid := 0
	for i := 0; i < 1000 && pid == 0; i++ {
		raw, _ := os.ReadFile(p.pidFile)
		if pid, _ = strconv.Atoi(strings.TrimSpace(string(raw))); pid != 0 {
			break
		}
		select {
		case <-p.done:
			i = 1000 // over before we could read it
		case <-time.After(5 * time.Millisecond):
		}
	}
	b.mu.Lock()
	p.v1 = &v1Proc{cmd: cmd, pid: pid}
	b.mu.Unlock()
	out := map[string]any{"id": p.ID, "pid": pid, "cmd": cmd, "tag": nil}
	if p.Tag != "" {
		out["tag"] = p.Tag
	}
	reply(w, 200, out)
	return nil
}

func (s *Server) v1Processes(w http.ResponseWriter, r *http.Request, b *Sandbox) error {
	b.mu.Lock()
	procs := []*Proc{}
	for _, p := range b.procs {
		if p.v1 != nil {
			procs = append(procs, p)
		}
	}
	b.mu.Unlock()
	sort.Slice(procs, func(i, j int) bool { return procs[i].Started.Before(procs[j].Started) })
	out := []any{}
	for _, p := range procs {
		p.mu.Lock()
		v := map[string]any{"id": p.ID, "pid": p.v1.pid, "cmd": p.v1.cmd, "tag": nil, "started_at_ms": p.Started.UnixMilli(), "running": p.Exit == nil, "exit_code": nil}
		if p.Tag != "" {
			v["tag"] = p.Tag
		}
		if p.Exit != nil && p.Exit.Code >= 0 {
			v["exit_code"] = p.Exit.Code
		}
		p.mu.Unlock()
		out = append(out, v)
	}
	reply(w, 200, out)
	return nil
}

// v1Writer turns the frames of a process into lines of JSON.
type v1Writer struct {
	w    http.ResponseWriter
	p    *Proc
	buf  []byte    // a frame not complete yet
	text [2][]byte // of stdout and stderr: a character cut between two frames
}

func (v *v1Writer) event(e map[string]any) error {
	raw, _ := json.Marshal(e)
	_, err := v.w.Write(append(raw, '\n'))
	return err
}

// cutUTF8 splits off the start of a character whose end is not there yet.
func cutUTF8(b []byte) (whole, rest []byte) {
	for i := 1; i <= utf8.UTFMax-1 && i <= len(b); i++ {
		if c := b[len(b)-i]; utf8.RuneStart(c) {
			if !utf8.FullRune(b[len(b)-i:]) {
				return b[:len(b)-i], b[len(b)-i:]
			}
			break
		}
	}
	return b, nil
}

func (v *v1Writer) output(kind byte, data []byte, last bool) error {
	i := kind - frameStdout
	data = append(v.text[i], data...)
	v.text[i] = nil
	if !last {
		whole, rest := cutUTF8(data)
		data, v.text[i] = whole, append([]byte(nil), rest...)
	}
	if len(data) == 0 {
		return nil
	}
	return v.event(map[string]any{"event": []string{"stdout", "stderr"}[i], "data": string(data)})
}

func (v *v1Writer) Write(b []byte) (int, error) {
	v.buf = append(v.buf, b...)
	for {
		kind, payload, n := cutFrame(v.buf)
		if n == 0 {
			return len(b), nil
		}
		var err error
		switch kind {
		case framePing:
			err = v.event(map[string]any{"event": "ping"})
		case frameStdout, frameStderr:
			err = v.output(kind, payload, false)
		case frameExit:
			err = v.exit(payload)
		}
		if err != nil {
			return 0, err
		}
		v.buf = v.buf[n:]
	}
}

func (v *v1Writer) exit(payload []byte) error {
	var info ExitInfo
	json.Unmarshal(payload, &info)
	v.output(frameStdout, nil, true)
	switch info.Reason { // this API has no field for them
	case "out_of_memory", "sandbox_died", "start_failed":
		v.output(frameStderr, []byte("[sbx: "+strings.ReplaceAll(info.Reason, "_", " ")+": "+info.Detail+"]\n"), true)
	default:
		v.output(frameStderr, nil, true)
	}
	v.p.mu.Lock()
	took := v.p.ended.Sub(v.p.Started)
	v.p.mu.Unlock()
	e := map[string]any{"event": "exit", "exit_code": info.Code, "signal": nil, "timed_out": info.Reason == "timeout", "duration_ms": took.Milliseconds()}
	if info.Reason == "timeout" {
		e["exit_code"], e["signal"] = nil, 9
	} else if info.Code < 0 {
		e["exit_code"] = nil
	}
	return v.event(e)
}

var v1Ops = map[string]string{"read": "GET", "list": "GET", "stat": "GET", "write": "PUT", "mkdir": "POST", "delete": "DELETE"}

func (s *Server) v1Files(w http.ResponseWriter, r *http.Request, b *Sandbox) error {
	q, op := r.URL.Query(), r.PathValue("op")
	if v1Ops[op] != r.Method {
		return errNotFound
	}
	path := q.Get("path")
	if path == "" {
		return bad("missing 'path' query parameter")
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(b.req.Workdir, path)
	}
	args := []string{}
	for _, k := range []string{"offset", "length", "truncate_to"} {
		if v := q.Get(k); v != "" {
			if n, err := strconv.ParseInt(v, 10, 64); err != nil || n < 0 {
				return bad("%s must be a positive number", k)
			}
			args = append(args, "-"+strings.ReplaceAll(k, "_", "-"), v)
		}
	}
	switch op {
	case "read":
		return s.runFile(w, r, b, false, true, append(args, op, path)...)
	case "write":
		args = append(args, "-mode", q.Get("mode"), "-truncate="+strconv.FormatBool(q.Get("offset") == ""))
	case "delete":
		recursive, _ := strconv.ParseBool(q.Get("recursive"))
		args = append(args, "-recursive="+strconv.FormatBool(recursive))
	}
	// The answers of the others are small, and need another shape.
	rec := &recorder{header: http.Header{}, code: 200}
	if err := s.runFile(rec, r, b, op == "write", false, append(args, op, path)...); err != nil {
		return err
	}
	if rec.code != 200 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(rec.code)
		w.Write(rec.body.Bytes())
		return nil
	}
	switch op {
	case "stat":
		var e v1Entry
		if err := json.Unmarshal(rec.body.Bytes(), &e); err != nil {
			return bad("stat: %v", err)
		}
		reply(w, 200, e.view())
	case "list":
		var es []v1Entry
		if err := json.Unmarshal(rec.body.Bytes(), &es); err != nil {
			return bad("list: %v", err)
		}
		limit, _ := strconv.Atoi(q.Get("limit"))
		reply(w, 200, v1Page(es, q.Get("after"), limit))
	default:
		reply(w, 200, map[string]string{"path": path})
	}
	return nil
}

// recorder keeps an answer. Its size is bounded: a program of the sandbox writes it.
type recorder struct {
	header http.Header
	code   int
	body   bytes.Buffer
}

func (r *recorder) Header() http.Header { return r.header }
func (r *recorder) WriteHeader(c int)   { r.code = c }
func (r *recorder) Write(b []byte) (int, error) {
	if r.body.Len()+len(b) > 256<<20 {
		return 0, errors.New("the answer is too large")
	}
	return r.body.Write(b)
}

type v1Entry struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Type    string `json:"type"`
	Size    int64  `json:"size"`
	Mode    string `json:"mode"`
	MTimeMS int64  `json:"mtime_ms"`
}

// view has exactly the fields that the client knows.
func (e v1Entry) view() v1Entry {
	if e.Type == "other" {
		e.Type = "file"
	}
	if e.Mode = strings.TrimLeft(e.Mode, "0"); e.Mode == "" {
		e.Mode = "0"
	}
	return e
}

func v1Page(es []v1Entry, after string, limit int) map[string]any {
	if limit <= 0 {
		limit = 10000
	}
	sort.Slice(es, func(i, j int) bool { return es[i].Name < es[j].Name })
	es = es[sort.Search(len(es), func(i int) bool { return es[i].Name > after }):]
	var next any
	if limit = min(limit, 50000); len(es) > limit {
		es = es[:limit]
		next = es[limit-1].Name
	}
	out := make([]v1Entry, len(es))
	for i, e := range es {
		out[i] = e.view()
	}
	return map[string]any{"entries": out, "truncated": next != nil, "next": next}
}
