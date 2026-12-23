package server

import (
	"bytes"
	"os"
	"os/exec"
	"testing"
	"time"
)

func newProc(t *testing.T) *Proc {
	f, err := os.CreateTemp(t.TempDir(), "log")
	if err != nil {
		t.Fatal(err)
	}
	return &Proc{ID: "p", log: f, changed: make(chan struct{}), done: make(chan struct{})}
}

func read(p *Proc, off int64) []byte {
	var b bytes.Buffer
	p.stream(&b, func() {}, off, nil)
	return b.Bytes()
}

// A client that lost its connection must get exactly the rest.
func TestStreamResumesAtAnyOffset(t *testing.T) {
	p := newProc(t)
	if err := p.start(exec.Command("sh", "-c", "echo a; sleep .05; echo b >&2; exit 3"), nil, false, func(*ExitInfo) {}); err != nil {
		t.Fatal(err)
	}
	full := read(p, 0)
	for off := range full {
		if got := read(p, int64(off)); !bytes.Equal(got, full[off:]) {
			t.Fatalf("offset %d: got %q", off, got)
		}
	}
	if p.Exit.Code != 3 || !bytes.Contains(full, []byte("a\n")) || !bytes.Contains(full, []byte("b\n")) {
		t.Fatalf("exit %+v, output %q", p.Exit, full)
	}
}

// `server &` must neither hold the command open nor lose its stdout.
func TestDetachedChildDoesNotBlockExit(t *testing.T) {
	p, start, mark := newProc(t), time.Now(), t.TempDir()+"/alive"
	cmd := exec.Command("sh", "-c", `(sleep .5; echo late; echo ok > "$0") & echo now`, mark)
	if err := p.start(cmd, nil, false, func(*ExitInfo) {}); err != nil {
		t.Fatal(err)
	}
	if <-p.done; time.Since(start) > 400*time.Millisecond {
		t.Fatal("waited for the detached child")
	}
	time.Sleep(800 * time.Millisecond)
	if _, err := os.Stat(mark); err != nil {
		t.Fatal("the detached child died writing to its stdout")
	}
}

// A small disk_mb must not make results vanish: what counts is the sandbox's own budget.
func TestPruneKeepsResultsOnSmallDisks(t *testing.T) {
	for _, mb := range []int64{100, 1000, 2048} {
		b := &Sandbox{procs: map[string]*Proc{}, logTotal: mb << 20}
		b.logBudget.Store(b.logTotal)
		p := newProc(t)
		p.budget, b.procs["p"] = &b.logBudget, p
		p.append(frameStdout, []byte("result"))
		p.finish(ExitInfo{})
		p.ended = time.Now().Add(-6 * time.Minute)
		if b.prune(); b.procs["p"] == nil {
			t.Fatalf("disk_mb %d: the result is gone", mb)
		}
		b.logBudget.Store(b.logTotal / 4)
		if b.prune(); b.procs["p"] != nil {
			t.Fatalf("disk_mb %d: nothing was freed", mb)
		}
	}
}

func TestKilledOnlyWhenASignalEndedIt(t *testing.T) {
	for code, want := range map[int]string{0: "exited", 3: "exited", 143: "killed", 137: "killed"} {
		p := newProc(t)
		p.killed = true
		if p.finish(ExitInfo{Code: code, Reason: "exited"}); p.Exit.Reason != want {
			t.Fatalf("exit code %d: %s", code, p.Exit.Reason)
		}
	}
}
