package runner

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ericsssan/ts-conformance/harness/internal/config"
	"github.com/ericsssan/ts-conformance/harness/internal/score"
)

// The test binary doubles as a fake adapter: with RUNNER_FAKE set it reads
// requests and answers as the mode says.
func TestMain(m *testing.M) {
	if mode := os.Getenv("RUNNER_FAKE"); mode != "" {
		fake(mode)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func fake(mode string) {
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 1<<20), 64<<20)
	for in.Scan() {
		var req Request
		if err := json.Unmarshal(in.Bytes(), &req); err != nil {
			os.Exit(3)
		}
		mode := mode
		if req.Options["mode"] != "" {
			mode = req.Options["mode"]
		}
		reply := func(v any) {
			b, _ := json.Marshal(v)
			os.Stdout.Write(append(b, '\n'))
		}
		var res []score.Result
		for _, q := range req.Queries {
			t := "T:" + q.Text
			res = append(res, score.Result{ID: q.ID, Type: &t})
		}
		switch mode {
		case "ok":
			fmt.Fprint(os.Stderr, strings.Repeat("e", 100))
			reply(Reply{Test: req.Test, Status: "ok", Results: res})
		case "partial":
			reply(Reply{Test: req.Test, Status: "ok", Results: res[:1]})
		case "dup":
			reply(Reply{Test: req.Test, Status: "ok", Results: append(res, res[0])})
		case "wrongtest":
			reply(Reply{Test: "other", Status: "ok", Results: res})
		case "unknownfield":
			os.Stdout.WriteString(`{"test":"` + req.Test + `","status":"ok","results":[],"extra":1}` + "\n")
		case "badstatus":
			reply(Reply{Test: req.Test, Status: "fine"})
		case "crashstatus":
			reply(Reply{Test: req.Test, Status: "crash"})
		case "hang":
			time.Sleep(time.Hour)
		case "child":
			// A child in the same process group that would outlive us.
			c := exec.Command("sleep", "3600")
			c.Start()
			fmt.Fprintln(os.Stderr, c.Process.Pid)
			time.Sleep(time.Hour)
		case "longline":
			os.Stdout.WriteString(strings.Repeat("x", 4096) + "\n")
		case "exit":
			os.Exit(1)
		case "echoopts":
			b, _ := json.Marshal(req.Options)
			t := string(b)
			reply(Reply{Test: req.Test, Status: "ok", Results: []score.Result{{ID: req.Queries[0].ID, Type: &t}}})
		}
	}
}

var lim = Limits{Timeout: 2 * time.Second, MemoryBytes: 1 << 40, StdoutBytes: 1 << 20, LineBytes: 1024, StderrBytes: 10}

func newRunner(t *testing.T, mode string) *Runner {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r, err := New([]string{exe}, t.TempDir(), append(Env(), "RUNNER_FAKE="+mode), lim)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	return r
}

func req(test string, opts map[string]string) *Request {
	return &Request{Test: test, Options: opts, Files: []File{{Name: "/.src/a.ts", Text: "let x = 1;"}, {Name: "/lib/lib.d.ts", Lib: true}},
		Queries: []Query{{ID: "q1", File: "/.src/a.ts", Start: 4, End: 5, Text: "x"}, {ID: "q2", File: "/.src/a.ts", Start: 8, End: 9, Text: "1"}}}
}

func TestOK(t *testing.T) {
	r := newRunner(t, "ok")
	for i := 0; i < 3; i++ { // one process serves several tests
		o, err := r.Run(req("compiler/a", nil))
		if err != nil {
			t.Fatal(err)
		}
		if o.Status != "ok" || *o.Answers["q1"].Type != "T:x" || *o.Answers["q2"].Type != "T:1" {
			t.Fatalf("%+v", o)
		}
		// stderr is drained concurrently, so a test may see none of its
		// own yet, but never more than the cap.
		if len(o.Stderr) > 10 || strings.Trim(string(o.Stderr), "e") != "" {
			t.Errorf("stderr not capped per test: %q", o.Stderr)
		}
	}
}

func TestStatuses(t *testing.T) {
	r := newRunner(t, "ok")
	for mode, want := range map[string]string{
		"partial": "ok", "dup": "protocol-error", "wrongtest": "protocol-error", "unknownfield": "protocol-error",
		"badstatus": "protocol-error", "crashstatus": "crash", "longline": "output-limit", "exit": "crash", "hang": "timeout",
	} {
		o, err := r.Run(req("compiler/a", map[string]string{"mode": mode}))
		if err != nil {
			t.Fatal(err)
		}
		if o.Status != want {
			t.Errorf("%s: status %s (%s), want %s", mode, o.Status, o.Detail, want)
		}
		if mode == "partial" && (o.Answers["q2"].Type != nil || o.Answers["q2"].Reason != score.ReasonMissing) {
			t.Errorf("partial: q2 %+v", o.Answers["q2"])
		}
		if want != "ok" && o.Answers["q1"].Type != nil {
			t.Errorf("%s: answer kept", mode)
		}
		// The adapter is restarted and the next test works.
		if o, err := r.Run(req("compiler/b", map[string]string{"mode": "ok"})); err != nil || o.Status != "ok" {
			t.Errorf("after %s: %+v %v", mode, o, err)
		}
	}
}

func TestTimeoutKillsGroup(t *testing.T) {
	r := newRunner(t, "child")
	o, err := r.Run(req("compiler/a", nil))
	if err != nil || o.Status != "timeout" {
		t.Fatalf("%+v %v", o, err)
	}
	var pid int
	if _, err := fmt.Sscan(string(o.Stderr), &pid); err != nil {
		t.Fatalf("no child pid in %q", o.Stderr)
	}
	time.Sleep(100 * time.Millisecond)
	if err := syscall.Kill(pid, 0); err == nil {
		syscall.Kill(pid, syscall.SIGKILL)
		t.Error("child in the adapter's process group survived the kill")
	}
}

func TestMemoryCap(t *testing.T) {
	r := newRunner(t, "hang")
	r.sample = func(int) (int64, error) { return lim.MemoryBytes + 1, nil }
	o, err := r.Run(req("compiler/a", nil))
	if err != nil || o.Status != "oom" {
		t.Fatalf("%+v %v", o, err)
	}
}

func TestGroupRSS(t *testing.T) {
	// The harness's own group has a resident set.
	if n, err := groupRSS(syscall.Getpgrp()); err != nil || n <= 0 {
		t.Errorf("groupRSS: %d %v", n, err)
	}
}

func TestOptionsAsJSON(t *testing.T) {
	r := newRunner(t, "echoopts")
	v := `es5; rm -rf / $(x) "q"`
	o, err := r.Run(req("compiler/a", map[string]string{"target": v}))
	if err != nil || o.Status != "ok" {
		t.Fatalf("%+v %v", o, err)
	}
	var got map[string]string
	if err := json.Unmarshal([]byte(*o.Answers["q1"].Type), &got); err != nil || got["target"] != v {
		t.Errorf("option value changed on the way: %q", *o.Answers["q1"].Type)
	}
}

func TestValidateRequest(t *testing.T) {
	for name, mut := range map[string]func(*Request){
		"option name":    func(r *Request) { r.Options = map[string]string{"Bad Name": "x"} },
		"option newline": func(r *Request) { r.Options = map[string]string{"target": "es5\n{}"} },
		"relative file":  func(r *Request) { r.Files[0].Name = "a.ts" },
		"dotdot":         func(r *Request) { r.Files[0].Name = "/a/../../etc" },
		"backslash":      func(r *Request) { r.Queries[0].File = "/a\\b" },
		"symlink":        func(r *Request) { r.Symlinks = map[string]string{"/a": "/../b"} },
	} {
		q := req("compiler/a", nil)
		mut(q)
		if err := ValidateRequest(q); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if err := ValidateRequest(req("compiler/a", map[string]string{"target": "es5"})); err != nil {
		t.Error(err)
	}
}

func TestReadLine(t *testing.T) {
	br := bufio.NewReaderSize(strings.NewReader(strings.Repeat("a", 100)+"\nrest"), 16)
	if l, err := readLine(br, 100, 1000); err != nil || len(l) != 100 {
		t.Errorf("%d %v", len(l), err)
	}
	br = bufio.NewReaderSize(strings.NewReader(strings.Repeat("a", 101)+"\n"), 16)
	if _, err := readLine(br, 100, 1000); err == nil {
		t.Error("long line accepted")
	}
}

func TestLimitsFrom(t *testing.T) {
	l := LimitsFrom(config.Limits{TimeoutSeconds: 30, MemoryBytes: 4 << 30, StdoutBytes: 64 << 20, StdoutLineBytes: 1 << 20, StderrBytes: 1 << 20})
	if l.Timeout != 30*time.Second || l.MemoryBytes != 4<<30 || l.LineBytes != 1<<20 {
		t.Errorf("%+v", l)
	}
}

func TestCapBuffer(t *testing.T) {
	c := &capBuffer{max: 4}
	if n, err := c.Write([]byte("abc")); n != 3 || err != nil {
		t.Fatal(n, err)
	}
	if n, _ := c.Write([]byte("defgh")); n != 5 {
		t.Error("short write would stall the drain")
	}
	if string(c.bytes()) != "abcd" {
		t.Errorf("%q", c.bytes())
	}
	c.reset()
	c.Write([]byte("xy"))
	if string(c.bytes()) != "xy" {
		t.Errorf("after reset %q", c.bytes())
	}
}
