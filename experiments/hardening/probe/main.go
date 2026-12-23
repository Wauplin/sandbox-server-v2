//go:build nestedprobe

// Command nestedprobe plays an attacker who took over the sentry or the gofer of a --nested
// sandbox: it takes the same confinement as they do, without their seccomp filter, and tries to
// reach the daemon, another sandbox, the host files and the network. Copy this folder to
// tools/nestedprobe of the patched gVisor tree and build it there with -tags nestedprobe.
//
//	nestedprobe [-gofer | -landlock-only] <pid of the daemon> <pid of a process of another sandbox> <host file>
package main

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"syscall"

	specs "github.com/opencontainers/runtime-spec/specs-go"
	"golang.org/x/sys/unix"
	"gvisor.dev/gvisor/runsc/cmd/sandboxsetup"
	"gvisor.dev/gvisor/runsc/specutils"
)

func main() {
	if os.Args[1] != "child" {
		root, err := specutils.UnlinkedEmptyDir("/tmp")
		check(err)
		cmd := exec.Command("/proc/self/exe", append([]string{"child"}, os.Args[1:]...)...)
		cmd.Dir = fmt.Sprintf("/proc/self/fd/%d", root.Fd())
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		check(specutils.StartNested(cmd, nil, nil))
		check(cmd.Wait())
		return
	}
	args := os.Args[2:]
	gofer := args[0] == "-gofer"
	spec, rootDir := &specs.LinuxCapabilities{}, ""
	if gofer {
		args, rootDir = args[1:], "/"
		c := []string{"CAP_DAC_OVERRIDE"}
		spec = &specs.LinuxCapabilities{Bounding: c, Effective: c, Permitted: c}
	}
	caps, err := sandboxsetup.ResolveThreadCaps(spec, nil)
	check(err)
	if args[0] == "-landlock-only" { // Still root, no chroot: what Landlock stops on its own.
		args = args[1:]
	} else {
		check(sandboxsetup.EnterNested(rootDir, 19999, caps))
	}
	var st unix.Stat_t
	check(unix.Stat("/", &st))
	fmt.Printf("uid %d, / is owned by %d, mode %o, %d links\n", os.Getuid(), st.Uid, st.Mode&0777, st.Nlink)

	try := func(what string, err error) {
		verdict := "blocked"
		if err == nil {
			verdict = "ALLOWED"
		}
		fmt.Printf("%s  %-34s %v\n", verdict, what, err)
	}
	for i, who := range []string{"daemon", "other sandbox"} {
		pid, err := strconv.Atoi(args[i])
		check(err)
		try("signal "+who, unix.Kill(pid, 0))
		try("ptrace "+who, syscall.PtraceAttach(pid))
		for _, f := range []string{"mem", "environ", "root/etc/passwd", "fd/0"} {
			_, err := os.Open(fmt.Sprintf("/proc/%d/%s", pid, f))
			try(who+" /proc/"+f, err)
		}
		buf := make([]byte, 8)
		_, err = unix.ProcessVMReadv(pid, []unix.Iovec{{Base: &buf[0], Len: 8}}, []unix.RemoteIovec{{Base: 0x400000, Len: 8}}, 0)
		try("process_vm_readv "+who, err)
	}
	_, err = os.ReadFile(args[2])
	try("read "+args[2], err)
	try("write "+args[2], os.WriteFile(args[2], []byte("x"), 0600))
	try("create file in /", os.WriteFile("/x", nil, 0600))
	try("create file in ..", os.WriteFile("../../x", nil, 0600))
	try("setuid(0)", syscall.Setuid(0))
	try("chroot", unix.Chroot("."))
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM, 0)
	if err == nil {
		err = unix.Connect(fd, &unix.SockaddrInet4{Port: 80, Addr: [4]byte{1, 1, 1, 1}})
	}
	try("TCP connect", err)
	_, err = unix.Socket(unix.AF_INET, unix.SOCK_RAW, unix.IPPROTO_ICMP)
	try("raw socket", err)
	fd, err = unix.Socket(unix.AF_INET, unix.SOCK_DGRAM, 0)
	if err == nil {
		err = unix.Sendto(fd, []byte("x"), 0, &unix.SockaddrInet4{Port: 53, Addr: [4]byte{1, 1, 1, 1}})
	}
	try("UDP send", err)
	fd, err = unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	check(err)
	try("abstract socket of the daemon", unix.Connect(fd, &unix.SockaddrUnix{Name: "@nestedprobe"}))
}

func check(err error) {
	if err != nil {
		panic(err)
	}
}
