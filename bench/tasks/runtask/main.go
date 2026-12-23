// runtask runs inside a Job, as pid 1: one terminal-bench task, reference
// solution then verifier, with the paths, env and timeouts of Harbor's oracle
// agent (harbor 0.31, agents/oracle.py and verifier/verifier.py).
//
//	runtask native|gvisor|sbx <task.tar.gz> <gvisor binaries dir>
//
// It prints one line "@@RESULT <json>" and streams nothing else that matters.
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	work    = "/opt/tb"      // outside any path a task uses; hidden from an sbx sandbox
	taskDir = "/opt/tb-task" // seen by it
)

type phase struct {
	RC      int     `json:"rc"`
	Seconds float64 `json:"seconds"`
	Timeout bool    `json:"timeout,omitempty"`
}

type test struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
}

type result struct {
	Task      string `json:"task"`
	Setting   string `json:"setting"`
	Pass      bool   `json:"pass"`
	Reward    string `json:"reward"`
	Solve     phase  `json:"solve"`
	Verify    phase  `json:"verify"`
	BootMS    int64  `json:"boot_ms,omitempty"`
	Tests     []test `json:"tests,omitempty"`
	Error     string `json:"error,omitempty"`
	Flags     string `json:"runsc_flags,omitempty"`
	SolveTail string `json:"solve_tail,omitempty"`
	TestTail  string `json:"verify_tail,omitempty"`
	Extra     string `json:"extra,omitempty"`

	BeforeTests string `json:"before_tests,omitempty"`
}

var (
	gvisor  bool // inside a sandbox
	nested  bool // hardened build, network behind our gateway
	runsc   []string
	cwd     string
	env     []string
	dockerC = []string{"CAP_CHOWN", "CAP_DAC_OVERRIDE", "CAP_FSETID", "CAP_FOWNER", "CAP_MKNOD", "CAP_NET_RAW", "CAP_SETGID", "CAP_SETUID", "CAP_SETFCAP", "CAP_SETPCAP", "CAP_NET_BIND_SERVICE", "CAP_SYS_CHROOT", "CAP_KILL", "CAP_AUDIT_WRITE"}
)

func capSet() []string {
	if nested { // like the daemon: root is only root of the sandbox's own kernel
		return strings.Fields("CAP_CHOWN CAP_DAC_OVERRIDE CAP_DAC_READ_SEARCH CAP_FOWNER CAP_FSETID CAP_KILL CAP_SETGID CAP_SETUID CAP_SETPCAP CAP_NET_BIND_SERVICE CAP_NET_ADMIN CAP_NET_RAW CAP_IPC_LOCK CAP_IPC_OWNER CAP_SYS_CHROOT CAP_SYS_PTRACE CAP_SYS_ADMIN CAP_SYS_NICE CAP_SYS_RESOURCE CAP_SYS_TTY_CONFIG CAP_MKNOD CAP_AUDIT_WRITE CAP_SETFCAP")
	}
	if s := os.Getenv("TB_CAPS"); s != "" {
		return append(append([]string{}, dockerC...), strings.Split(s, ",")...)
	}
	return dockerC
}

func process(args, extraEnv []string) map[string]any {
	c := capSet()
	return map[string]any{
		"user": map[string]int{"uid": 0, "gid": 0}, "args": args, "env": append(append([]string{}, env...), extraEnv...), "cwd": cwd,
		"capabilities": map[string]any{"bounding": c, "effective": c, "permitted": c},
		"rlimits":      []map[string]any{{"type": "RLIMIT_NOFILE", "soft": 65536, "hard": 65536}},
	}
}

func boot() error {
	host, _ := os.Hostname()
	spec := map[string]any{
		"ociVersion": "1.0.0", "hostname": host,
		"process": process([]string{taskDir + "/runtask"}, nil),
		"root":    map[string]any{"path": "/"},
		"mounts": []map[string]any{
			{"destination": "/proc", "type": "proc"},
			{"destination": "/dev", "type": "tmpfs"},
			{"destination": "/dev/pts", "type": "devpts"},
			{"destination": "/dev/shm", "type": "tmpfs", "options": []string{"mode=1777"}},
			{"destination": "/sys", "type": "sysfs", "options": []string{"ro"}},
		},
		"linux": map[string]any{"namespaces": []map[string]string{{"type": "pid"}, {"type": "network"}, {"type": "mount"}, {"type": "ipc"}, {"type": "uts"}}},
	}
	os.MkdirAll(work+"/bundle", 0o755)
	if nested {
		if err := startGateway(); err != nil {
			return err
		}
		mounts := spec["mounts"].([]map[string]any)
		for name, content := range map[string]string{
			"resolv.conf": resolvConf,
			"hosts":       "127.0.0.1 localhost\n::1 localhost ip6-localhost ip6-loopback\n192.0.2.2 " + host + "\n",
			"hostname":    host + "\n",
		} {
			src := work + "/bundle/" + name
			if err := os.WriteFile(src, []byte(content), 0o644); err != nil {
				return err
			}
			mounts = append(mounts, map[string]any{"destination": "/etc/" + name, "type": "bind", "source": src, "options": []string{"rw"}})
		}
		spec["mounts"] = mounts
	}
	b, _ := json.Marshal(spec)
	if err := os.WriteFile(work+"/bundle/config.json", b, 0o644); err != nil {
		return err
	}
	cmd := exec.Command(runsc[0], append(runsc[1:], "run", "-detach", "-bundle", work+"/bundle", "tb")...)
	out, _ := os.Create(work + "/boot.log")
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Run(); err != nil {
		l, _ := os.ReadFile(work + "/boot.log")
		return fmt.Errorf("boot: %v: %s", err, tail(string(l), 1500))
	}
	return nil
}

var resolvConf string

// startGateway runs the sandbox's network (experiments/net/gwrun) next to it.
func startGateway() error {
	if err := copyTree("/dev2/bench-tasks/gwrun", work+"/gwrun"); err != nil {
		return err
	}
	log, _ := os.Create(work + "/gwrun.log")
	cmd := exec.Command(work+"/gwrun", work+"/net.sock", `{"mode":"all"}`)
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		return err
	}
	for i := 0; i < 100; i++ {
		time.Sleep(50 * time.Millisecond)
		if r, err := http.Get("http://127.0.0.1:7777/resolv.conf"); err == nil {
			b, _ := io.ReadAll(r.Body)
			r.Body.Close()
			resolvConf = string(b)
			return nil
		}
	}
	l, _ := os.ReadFile(work + "/gwrun.log")
	return fmt.Errorf("the gateway did not start: %s", tail(string(l), 500))
}

// run is Harbor's environment.exec: bash -c as root, in the image's workdir.
func run(command string, timeout time.Duration, stdout io.Writer, extraEnv ...string) phase {
	args := []string{"/bin/bash", "-c", command}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var cmd *exec.Cmd
	if gvisor {
		b, _ := json.Marshal(process(args, extraEnv))
		p := fmt.Sprintf("%s/process-%d.json", work, time.Now().UnixNano())
		os.WriteFile(p, b, 0o644)
		cmd = exec.CommandContext(ctx, runsc[0], append(append([]string{}, runsc[1:]...), "exec", "-process", p, "tb")...)
	} else {
		cmd = exec.CommandContext(ctx, args[0], args[1:]...)
		cmd.Dir, cmd.Env = cwd, append(append([]string{}, env...), extraEnv...)
	}
	cmd.Stdout, cmd.Stderr = stdout, stdout
	cmd.WaitDelay = 2 * time.Second // a daemon may keep the pipe open
	t := time.Now()
	err := cmd.Run()
	ph := phase{Seconds: float64(time.Since(t).Milliseconds()) / 1000, Timeout: ctx.Err() != nil}
	if cmd.ProcessState != nil {
		ph.RC = cmd.ProcessState.ExitCode()
	} else if err != nil {
		ph.RC = -1
		fmt.Println("exec error:", err)
	}
	return ph
}

func read(cmd string) string {
	var b bytes.Buffer
	run(cmd, 60*time.Second, &b)
	return b.String()
}

func tail(s string, n int) string {
	if len(s) > n {
		s = s[len(s)-n:]
	}
	return strings.ToValidUTF8(s, "?")
}

func untar(path, dst string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	z, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	for t := tar.NewReader(z); ; {
		h, err := t.Next()
		if err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		p := filepath.Join(dst, h.Name)
		switch h.Typeflag {
		case tar.TypeDir:
			os.MkdirAll(p, 0o755)
		case tar.TypeSymlink:
			os.Symlink(h.Linkname, p)
		case tar.TypeReg:
			os.MkdirAll(filepath.Dir(p), 0o755)
			o, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(h.Mode))
			if err != nil {
				return err
			}
			io.Copy(o, t)
			o.Close()
		}
	}
}

func copyTree(src, dst string) error {
	return filepath.Walk(src, func(p string, i os.FileInfo, err error) error {
		if err != nil || i.IsDir() {
			return err
		}
		r, _ := filepath.Rel(src, p)
		if r == "." { // src is a file
			r = ""
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		q := filepath.Join(dst, r)
		os.MkdirAll(filepath.Dir(q), 0o755)
		return os.WriteFile(q, b, 0o755)
	})
}

func secs(name string, mult float64) time.Duration {
	v, _ := strconv.ParseFloat(os.Getenv(name), 64)
	if v == 0 {
		v = 900
	}
	return time.Duration(v * mult * float64(time.Second))
}

// reap is what the first process of a container should do. Without it, an ended
// daemon stays as a zombie and a test finds it with pgrep.
func reap() {
	child := 0
	if len(os.Args) > 2 {
		c, err := os.StartProcess("/proc/self/exe", os.Args, &os.ProcAttr{Env: append(os.Environ(), "TB_CHILD=1"), Files: []*os.File{os.Stdin, os.Stdout, os.Stderr}})
		if err != nil {
			panic(err)
		}
		child = c.Pid
	}
	for {
		var st syscall.WaitStatus
		pid, err := syscall.Wait4(-1, &st, 0, nil)
		if pid > 0 && pid == child {
			os.Exit(st.ExitStatus())
		}
		if err == syscall.ECHILD {
			time.Sleep(100 * time.Millisecond) // only orphans arrive here
		}
	}
}

func main() {
	if os.Getenv("TB_CHILD") == "" {
		reap()
	}
	res := result{Setting: os.Args[1], Task: strings.TrimSuffix(filepath.Base(os.Args[2]), ".tar.gz")}
	gvisor = os.Args[1] != "native"
	nested = os.Args[1] == "sbx"
	cwd, _ = os.Getwd()
	home := false
	for _, e := range os.Environ() {
		if strings.HasPrefix(e, "TB_") {
			continue
		}
		home = home || strings.HasPrefix(e, "HOME=")
		env = append(env, e)
	}
	if !home {
		env = append(env, "HOME=/root")
	}
	mult, _ := strconv.ParseFloat(os.Getenv("TB_MULT"), 64)
	if mult == 0 {
		mult = 1
	}
	finish := func() {
		// Full logs go out as gzip+base64, so that the task's output cannot be
		// mistaken for the result line.
		for _, n := range []string{"/logs/agent/oracle.txt", "/logs/verifier/test-stdout.txt"} {
			var z bytes.Buffer
			w := gzip.NewWriter(&z)
			io.WriteString(w, tail(read("cat "+n+" 2>/dev/null"), 1<<20))
			w.Close()
			b := base64.StdEncoding.EncodeToString(z.Bytes())
			for len(b) > 0 {
				k := min(len(b), 4000)
				fmt.Println("@@LOG", filepath.Base(n), b[:k])
				b = b[k:]
			}
		}
		b, _ := json.Marshal(res)
		fmt.Println("\n@@RESULT " + string(b))
		os.Stdout.Sync()
		if gvisor {
			exec.Command(runsc[0], append(runsc[1:], "kill", "tb", "KILL")...).Run()
		}
		os.Exit(0)
	}
	os.MkdirAll(work, 0o755)
	if err := untar(os.Args[2], taskDir); err != nil {
		res.Error = "untar: " + err.Error()
		finish()
	}
	if gvisor {
		if err := copyTree("/runtask", taskDir+"/runtask"); err != nil {
			res.Error = err.Error()
			finish()
		}
		if err := copyTree(os.Args[3], work+"/gv"); err != nil {
			res.Error = err.Error()
			finish()
		}
		if !nested {
			os.Setenv("RUNSC_NO_NS", "1")
		}
		os.MkdirAll(work+"/overlay", 0o755)
		flags := os.Getenv("TB_RUNSC_FLAGS")
		res.Flags = flags
		runsc = append([]string{work + "/gv/runsc", "--root=" + work + "/run"}, strings.Fields(flags)...)
		t := time.Now()
		if err := boot(); err != nil {
			res.Error = err.Error()
			finish()
		}
		res.BootMS = time.Since(t).Milliseconds()
	}
	// What Harbor does, in its order.
	fmt.Println("## env", cwd, strings.TrimSpace(read("id; nproc; uname -a; free -m 2>/dev/null | head -2; df -h / | tail -1; ulimit -n")))
	run("mkdir -p /logs/agent /logs/verifier /logs/artifacts && chmod 777 /logs/agent /logs/verifier /logs/artifacts", time.Minute, os.Stdout)
	run("mkdir -p /solution && cp -r "+taskDir+"/solution/. /solution/ && chmod +x /solution/solve.sh", time.Minute, os.Stdout)
	res.Solve = run("(/solution/solve.sh) > /logs/agent/oracle.txt 2>&1", secs("TB_AGENT_TIMEOUT", mult), os.Stdout, "DEBIAN_FRONTEND=noninteractive")
	fmt.Println("## solve", res.Solve)
	if pre := os.Getenv("TB_BEFORE_TESTS"); pre != "" { // a repair of the image, not Harbor's
		res.BeforeTests = pre
		fmt.Println("## before tests", run(pre, 5*time.Minute, os.Stdout))
	}
	run("rm -f -- /logs/verifier/reward.txt /logs/verifier/reward.json", time.Minute, os.Stdout)
	run("mkdir -p /tests && cp -r "+taskDir+"/tests/. /tests/ && chmod +x /tests/test.sh", time.Minute, os.Stdout)
	res.Verify = run("(/tests/test.sh) > /logs/verifier/test-stdout.txt 2>&1", secs("TB_VERIFIER_TIMEOUT", mult), os.Stdout)
	fmt.Println("## verify", res.Verify)
	res.Reward = strings.TrimSpace(read("cat /logs/verifier/reward.txt 2>/dev/null"))
	v, _ := strconv.ParseFloat(res.Reward, 64)
	res.Pass = v == 1 && !res.Verify.Timeout
	var ctrf struct {
		Results struct {
			Tests []struct{ Name, Status, Message, Trace string } `json:"tests"`
		} `json:"results"`
	}
	json.Unmarshal([]byte(read("cat /logs/verifier/ctrf.json 2>/dev/null")), &ctrf)
	for _, t := range ctrf.Results.Tests {
		m := ""
		if t.Status != "passed" {
			m = tail(t.Message+" "+t.Trace, 1200)
		}
		res.Tests = append(res.Tests, test{t.Name, t.Status, m})
	}
	if !res.Pass {
		res.SolveTail = tail(read("cat /logs/agent/oracle.txt"), 1500)
		res.TestTail = tail(read("cat /logs/verifier/test-stdout.txt"), 1500)
	}
	if x := os.Getenv("TB_EXTRA"); x != "" { // a diagnostic to run at the end
		res.Extra = tail(read(x), 20000)
	}
	finish()
}
