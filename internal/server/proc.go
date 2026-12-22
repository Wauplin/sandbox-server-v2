package server

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"sync"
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
	Reason string `json:"reason"` // exited, timeout, killed, sandbox_died, start_failed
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
	size    int64
	changed chan struct{}
	reason  string
	stdin   io.WriteCloser
	pidFile string
	done    chan struct{}
}

func (p *Proc) append(kind byte, data []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.Exit != nil { // output of processes that outlive their command is dropped
		return
	}
	p.write(kind, data)
}

func (p *Proc) write(kind byte, data []byte) {
	buf := make([]byte, 5+len(data))
	buf[0] = kind
	binary.BigEndian.PutUint32(buf[1:], uint32(len(data)))
	copy(buf[5:], data)
	n, _ := p.log.WriteAt(buf, p.size)
	if n == len(buf) {
		p.size += int64(n)
	}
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
	}
	b, _ := json.Marshal(info)
	p.write(frameExit, b)
	p.Exit = &info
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
		size, ch, ended := p.size, p.changed, p.Exit != nil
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
		flush()
		if ended {
			return
		}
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
func (p *Proc) start(cmd *exec.Cmd, stdin io.Reader, onExit func()) error {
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
	if stdin == nil {
		if p.stdin != nil {
			// the caller asked for an open stdin
			r, w, err := os.Pipe()
			if err != nil {
				return err
			}
			defer r.Close()
			cmd.Stdin, p.stdin = r, w
		}
	}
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
		onExit()
		p.finish(info)
	}()
	return nil
}
