package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLineIndex(t *testing.T) {
	li := newLineIndex("let é = 1;\nfoo(x)\n")
	for _, c := range []struct{ line, col, want int }{{1, 1, 0}, {1, 5, 4}, {1, 6, 6}, {1, 11, 11}, {2, 1, 12}, {2, 5, 16}, {2, 7, 18}, {3, 1, 19}} {
		if got, ok := li.offset(c.line, c.col); !ok || got != c.want {
			t.Errorf("%d:%d = %d %v, want %d", c.line, c.col, got, ok, c.want)
		}
	}
	if _, ok := li.offset(1, 12); ok {
		t.Error("past end of line accepted")
	}
	if _, ok := li.offset(4, 1); ok {
		t.Error("past last line accepted")
	}
}

func TestLocal(t *testing.T) {
	for _, bad := range []string{"a.ts", "/../x", "/a/../../x", "/", "/a\\b", "/a\x00"} {
		if _, err := local(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if r, err := local("/.src/a.ts"); err != nil || r != ".src/a.ts" {
		t.Errorf("%q %v", r, err)
	}
}

// TestHandle runs handle against a fake ez-checker (a shell script) that
// prints fixed JSON, checking the options it is given and the span mapping.
func TestHandle(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "ez")
	script := `#!/bin/sh
case "$*" in *--no-strict*--target\ es5*) ;; *) echo "bad args: $*" >&2; exit 2;; esac
printf '%s' '{"files":[{"file":".src/a.ts","errors":[],"expressions":[{"line":1,"column":5,"endLine":1,"endColumn":6,"text":"x","type":"number"},{"line":2,"column":1,"endLine":2,"endColumn":7,"text":"f(\"é\")","type":"string"}]}]}'
`
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	os.Chdir(t.TempDir())
	req := &request{Test: "compiler/a", Options: map[string]string{"target": "ES5", "strict": "false"},
		Files: []file{{Name: "/.src/a.ts", Text: "let x = 1;\nf(\"é\");\n"}, {Name: "/lib.d.ts", Lib: true}},
		Queries: []query{{ID: "q1", File: "/.src/a.ts", Start: 4, End: 5, Text: "x"},
			{ID: "q2", File: "/.src/a.ts", Start: 11, End: 18, Text: `f("é")`},
			{ID: "q3", File: "/.src/a.ts", Start: 8, End: 9, Text: "1"}}}
	rep := handle(req, fake, 5*time.Second)
	if rep.Status != "ok" || len(rep.Results) != 3 {
		t.Fatalf("%+v", rep)
	}
	if r := rep.Results[0]; r.Type == nil || *r.Type != "number" {
		t.Errorf("q1 %+v", r)
	}
	if r := rep.Results[1]; r.Type == nil || *r.Type != "string" {
		t.Errorf("q2 %+v", r)
	}
	if r := rep.Results[2]; r.Type != nil || r.Reason != "no-node" {
		t.Errorf("q3 %+v", r)
	}
	if ents, _ := os.ReadDir("."); len(ents) != 0 {
		t.Errorf("scratch directory left behind: %v", ents)
	}
	// No JSON and exit 1: parse-error.
	os.WriteFile(fake, []byte("#!/bin/sh\nexit 1\n"), 0o755)
	if rep := handle(req, fake, 5*time.Second); rep.Status != "parse-error" || len(rep.Results) != 0 {
		t.Errorf("%+v", rep)
	}
}
