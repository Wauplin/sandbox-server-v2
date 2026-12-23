package server

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Output is a log of frames: [type u8][length u32 BE][payload]. The log file is
// exactly what clients stream, so a dropped connection resumes at a byte offset.
const (
	framePing   = 0
	frameStdout = 1
	frameStderr = 2
	frameExit   = 3 // JSON: ExitInfo
)

type ExitInfo struct {
	Code   int    `json:"code"`
	Reason string `json:"reason"` // exited, timeout, killed, out_of_memory, sandbox_died, start_failed
	Detail string `json:"detail,omitempty"`
}

type Proc struct {
	ID      string    `json:"id"`
	Cmd     []string  `json:"cmd"`
	User    string    `json:"user,omitempty"`
	Tag     string    `json:"tag,omitempty"`
	Started time.Time `json:"started"`
	Exit    *ExitInfo `json:"exit"`

	mu      sync.Mutex
	log     *os.File
	size    int64  // of the log
	last    []byte // the exit frame. In memory: it must not depend on free disk space
	budget  *atomic.Int64
	full    bool
	ended   time.Time
	changed chan struct{}
	reason  string
	killed  bool // a request sent it KILL or TERM
	stdin   io.WriteCloser
	pidFile string
	done    chan struct{}
	v1      *v1Proc // started in the background through the v1 API
}

func (p *Proc) append(kind byte, data []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.Exit != nil || p.full { // output of processes that outlive their command is dropped
		return
	}
	if p.budget != nil && p.budget.Add(-int64(len(data)+5)) < 0 {
		p.full = true
		p.budget.Add(int64(len(data) + 5))
		kind, data = frameStderr, []byte("\n[sbx: this sandbox reached its limit of kept output, the rest is dropped]\n")
	}
	p.write(kind, data)
}

func frame(kind byte, data []byte) []byte {
	buf := make([]byte, 5+len(data))
	buf[0] = kind
	binary.BigEndian.PutUint32(buf[1:], uint32(len(data)))
	copy(buf[5:], data)
	return buf
}

// cutFrame reads the first frame of b; n is 0 when it is not complete.
func cutFrame(b []byte) (kind byte, payload []byte, n int) {
	if len(b) < 5 {
		return 0, nil, 0
	}
	if n = 5 + int(binary.BigEndian.Uint32(b[1:])); len(b) < n {
		return 0, nil, 0
	}
	return b[0], b[5:n], n
}

func (p *Proc) write(kind byte, data []byte) {
	buf := frame(kind, data)
	n, _ := p.log.WriteAt(buf, p.size)
	if n == len(buf) {
		p.size += int64(n)
	}
	p.wake()
}

func (p *Proc) wake() {
	close(p.changed)
	p.changed = make(chan struct{})
}

func (p *Proc) finish(info ExitInfo) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.Exit != nil {
		return
	}
	if p.reason != "" {
		info.Reason = p.reason
	} else if p.killed && info.Reason == "exited" && (info.Code < 0 || info.Code >= 128) {
		info.Reason = "killed" // not when it handled TERM and ended by itself
	}
	b, _ := json.Marshal(info)
	p.last = frame(frameExit, b)
	p.Exit, p.ended = &info, time.Now()
	p.wake()
	close(p.done)
}

func (p *Proc) setReason(r string) {
	p.mu.Lock()
	if p.reason == "" {
		p.reason = r
	}
	p.mu.Unlock()
}

// stream copies the log from off to w until the process ends, with pings while idle.
func (p *Proc) stream(w io.Writer, flush func(), off int64, gone <-chan struct{}) {
	buf := make([]byte, 256<<10)
	for {
		p.mu.Lock()
		size, ch, ended, last := p.size, p.changed, p.Exit != nil, p.last
		p.mu.Unlock()
		for off < size {
			n, err := p.log.ReadAt(buf[:min(int64(len(buf)), size-off)], off)
			if n == 0 && err != nil {
				return
			}
			if _, err := w.Write(buf[:n]); err != nil {
				return
			}
			off += int64(n)
		}
		if ended {
			w.Write(last[min(int64(len(last)), max(0, off-size)):])
			flush()
			return
		}
		flush()
		select {
		case <-ch:
		case <-gone:
			return
		case <-time.After(15 * time.Second):
			if _, err := w.Write([]byte{framePing, 0, 0, 0, 0}); err != nil {
				return
			}
		}
	}
}

// start runs cmd (a `runsc exec`) and feeds its output to the log.
func (p *Proc) start(cmd *exec.Cmd, stdin io.Reader, openStdin bool, onExit func(*ExitInfo)) error {
	var readers sync.WaitGroup
	pump := func(kind byte) (*os.File, error) {
		r, w, err := os.Pipe()
		if err != nil {
			return nil, err
		}
		readers.Add(1)
		go func() {
			defer r.Close()
			first := true
			buf := make([]byte, 64<<10)
			for {
				n, err := r.Read(buf)
				if n > 0 {
					p.append(kind, buf[:n])
				}
				if err != nil {
					if first {
						readers.Done()
					}
					return
				}
			}
		}()
		return w, nil
	}
	o, err := pump(frameStdout)
	if err != nil {
		return err
	}
	defer o.Close()
	e, err := pump(frameStderr)
	if err != nil {
		return err
	}
	defer e.Close()
	cmd.Stdout, cmd.Stderr, cmd.Stdin = o, e, stdin
	if openStdin {
		r, w, err := os.Pipe()
		if err != nil {
			return err
		}
		defer r.Close()
		cmd.Stdin, p.stdin = r, w
	}
	cmd.WaitDelay = time.Second // a child may hold stdin without reading it
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		err := cmd.Wait()
		// Both pipes reach EOF at once unless a descendant still holds them:
		// then keep draining in the background (it must not get SIGPIPE), but
		// report the exit now.
		eof := make(chan struct{})
		go func() { readers.Wait(); close(eof) }()
		select {
		case <-eof:
		case <-time.After(100 * time.Millisecond):
		}
		code := cmd.ProcessState.ExitCode()
		info := ExitInfo{Code: code, Reason: "exited"}
		if err != nil && code < 0 {
			info.Detail = err.Error()
		}
		if p.stdin != nil {
			p.stdin.Close()
		}
		onExit(&info)
		p.finish(info)
	}()
	return nil
}
