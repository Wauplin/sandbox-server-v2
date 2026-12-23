package guest

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
)

// Services are children of the sandbox's first process. gVisor restores only
// those: a command started by `runsc exec` does not survive a snapshot.
const socket = "@sbx-init" // abstract, so it needs no writable directory

type Service struct {
	Argv []string `json:"argv"`
	Env  []string `json:"env"`
	Cwd  string   `json:"cwd"`
	User string   `json:"user"`
	Log  string   `json:"log"`
}

func serve() {
	l, err := net.Listen("unix", socket)
	if err != nil {
		fmt.Fprintln(os.Stderr, "services are off:", err)
		return
	}
	for {
		c, err := l.Accept()
		if err != nil {
			continue
		}
		go func() {
			defer c.Close()
			if !fromRoot(c) {
				return
			}
			var s Service
			if err := json.NewDecoder(c).Decode(&s); err != nil {
				return
			}
			pid, err := s.start()
			if err != nil {
				fmt.Fprintf(c, "error %v", err)
				return
			}
			fmt.Fprintf(c, "%d", pid)
		}()
	}
}

// fromRoot: other users of the sandbox must not get root through init.
func fromRoot(c net.Conn) bool {
	raw, err := c.(*net.UnixConn).SyscallConn()
	if err != nil {
		return false
	}
	ok := false
	raw.Control(func(fd uintptr) {
		cred, err := syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
		ok = err == nil && cred.Uid == 0
	})
	return ok
}

func (s *Service) start() (int, error) {
	if err := os.MkdirAll(filepath.Dir(s.Log), 0o755); err != nil {
		return 0, err
	}
	out, err := os.OpenFile(s.Log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return 0, err
	}
	defer out.Close()
	self, err := os.Executable()
	if err != nil {
		return 0, err
	}
	c := exec.Command(self, append([]string{"exec", "-user", s.User, "--"}, s.Argv...)...)
	c.Env, c.Dir, c.Stdout, c.Stderr = s.Env, s.Cwd, out, out
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		return 0, err
	}
	return c.Process.Pid, nil // reap collects it
}

// spawn passes the service described on stdin to init and prints its pid.
func spawn() error {
	c, err := net.Dial("unix", socket)
	if err != nil {
		return err
	}
	if _, err := io.Copy(c, os.Stdin); err != nil {
		return err
	}
	c.(*net.UnixConn).CloseWrite()
	b, err := io.ReadAll(c)
	if err != nil {
		return err
	}
	if _, err := strconv.Atoi(string(b)); err != nil {
		return fmt.Errorf("init: %s", b)
	}
	fmt.Print(string(b))
	return nil
}

// connect relays stdin and stdout to a port of the sandbox's loopback.
func connect(port string) error {
	c, err := net.Dial("tcp", "localhost:"+port)
	if dir := os.Getenv("SBX_PROXY_DIR"); err != nil && dir != "" {
		c, err = net.Dial("unix", filepath.Join(dir, port+".sock"))
	}
	if err != nil {
		return err
	}
	fmt.Fprint(os.Stdout, "+") // connected
	go func() {
		io.Copy(c, os.Stdin)
		c.(interface{ CloseWrite() error }).CloseWrite()
	}()
	_, err = io.Copy(os.Stdout, c)
	return err
}
