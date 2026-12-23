package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestV1Writer(t *testing.T) {
	log := append(frame(frameStdout, []byte("h\xc3")), frame(frameStderr, []byte("err"))...)
	log = append(log, frame(framePing, nil)...)
	log = append(log, frame(frameStdout, []byte("\xa9\xff!"))...)
	exit, _ := json.Marshal(ExitInfo{Code: 137, Reason: "timeout"})
	log = append(log, frame(frameExit, exit)...)
	rec := httptest.NewRecorder()
	p := &Proc{Started: time.Now()}
	p.ended = p.Started.Add(1500 * time.Millisecond)
	w := &v1Writer{w: rec, p: p}
	for _, b := range log { // cut everywhere
		if _, err := w.Write([]byte{b}); err != nil {
			t.Fatal(err)
		}
	}
	out, last := map[string]string{}, map[string]any{}
	for _, l := range strings.Split(strings.TrimSpace(rec.Body.String()), "\n") {
		last = map[string]any{}
		if err := json.Unmarshal([]byte(l), &last); err != nil {
			t.Fatal(err)
		}
		if d, ok := last["data"].(string); ok {
			out[last["event"].(string)] += d
		}
	}
	if out["stdout"] != "hé\uFFFD!" || out["stderr"] != "err" {
		t.Fatalf("%q", out)
	}
	if last["event"] != "exit" || last["exit_code"] != nil || last["timed_out"] != true || last["signal"] != 9.0 || last["duration_ms"] != 1500.0 {
		t.Fatal(last)
	}
}

func TestV1Policy(t *testing.T) {
	for raw, mode := range map[string]string{`"none"`: "none", `{"allow":["huggingface.co:443"]}`: "allow", `{"allow":[]}`: "allow"} {
		p, err := v1Policy(json.RawMessage(raw))
		if err != nil || p == nil || p.Mode != mode {
			t.Errorf("%s: %v %v", raw, p, err)
		}
	}
	if p, err := v1Policy(nil); p != nil || err != nil {
		t.Error(p, err)
	}
	// Anything else must not mean "all".
	for _, raw := range []string{`"all"`, `{}`, `{"mode":"all"}`, `{"allow":["x"],"deny":[]}`, `3`} {
		if p, err := v1Policy(json.RawMessage(raw)); err == nil {
			t.Errorf("%s was accepted: %v", raw, p)
		}
	}
}

func TestV1Page(t *testing.T) {
	es := []v1Entry{{Name: "c", Type: "other", Mode: "0644"}, {Name: "a"}, {Name: "b"}}
	page := v1Page(es, "", 2)
	if got := page["entries"].([]v1Entry); len(got) != 2 || got[0].Name != "a" || page["next"] != "b" {
		t.Fatal(page)
	}
	page = v1Page(es, "b", 2)
	if got := page["entries"].([]v1Entry); len(got) != 1 || got[0].Type != "file" || got[0].Mode != "644" || page["next"] != nil {
		t.Fatal(page)
	}
}

func TestV1Env(t *testing.T) {
	var e v1Env
	if err := json.Unmarshal([]byte(`{"A":"x","B":1,"C":true,"D":1.5}`), &e); err != nil || e["A"] != "x" || e["B"] != "1" || e["C"] != "true" || e["D"] != "1.5" {
		t.Fatal(e, err)
	}
}
