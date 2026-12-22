package main

import (
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

// reapAsInit: sbxd is the Job's first process, so it inherits the orphans that
// every sandbox leaves. A child does the work, and this process only reaps:
// waiting for any pid inside sbxd would steal the exit codes of its commands.
func reapAsInit() {
	if os.Getpid() != 1 {
		return
	}
	c := exec.Command("/proc/self/exe")
	c.Args, c.Stdout, c.Stderr = os.Args, os.Stdout, os.Stderr
	if err := c.Start(); err != nil {
		panic(err)
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		for sig := range stop {
			c.Process.Signal(sig)
		}
	}()
	for {
		var st syscall.WaitStatus
		if pid, err := syscall.Wait4(-1, &st, 0, nil); err == nil && pid == c.Process.Pid {
			os.Exit(st.ExitStatus())
		}
	}
}
