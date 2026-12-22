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
