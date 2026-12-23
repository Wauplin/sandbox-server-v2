package guest

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"unsafe"
)

// runTTY runs argv on a new terminal and relays it to stdin and stdout.
// COLUMNS and LINES set its size.
func runTTY(user string, argv []string) error {
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return err
	}
	var n, unlock int32
	ioctl := func(fd uintptr, req uintptr, p unsafe.Pointer) error {
		if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(p)); e != 0 {
			return e
		}
		return nil
	}
	if err := ioctl(m.Fd(), syscall.TIOCSPTLCK, unsafe.Pointer(&unlock)); err != nil {
		return err
	}
	if err := ioctl(m.Fd(), syscall.TIOCGPTN, unsafe.Pointer(&n)); err != nil {
		return err
	}
	size := func(k string, d int) uint16 {
		if v, err := strconv.Atoi(os.Getenv(k)); err == nil && v > 0 {
			d = v
		}
		return uint16(d)
	}
	ws := [4]uint16{size("LINES", 40), size("COLUMNS", 120)}
	ioctl(m.Fd(), syscall.TIOCSWINSZ, unsafe.Pointer(&ws))
	t, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return err
	}
	if os.Getenv("TERM") == "" {
		os.Setenv("TERM", "xterm-256color")
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	c := exec.Command(self, append([]string{"exec", "-user", user, "--"}, argv...)...)
	c.Stdin, c.Stdout, c.Stderr = t, t, t
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := c.Start(); err != nil {
		return err
	}
	t.Close()
	go func() {
		io.Copy(m, os.Stdin)
	}()
	io.Copy(os.Stdout, m) // EIO once the last user of the terminal is gone
	err = c.Wait()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if st := ee.Sys().(syscall.WaitStatus); st.Signaled() {
			os.Exit(128 + int(st.Signal()))
		}
		os.Exit(ee.ExitCode())
	}
	return err
}
