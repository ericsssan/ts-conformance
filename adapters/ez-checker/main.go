// Command ez-checker-adapter drives the ez-checker CLI over the ts-conformance
// protocol (DESIGN.md 3.2). For each request it writes the test's files under
// a fresh directory in its working directory, runs
//
//	ez-checker types --json --root <dir> [--no-strict] [--target <es>] <files>
//
// and answers each span query with the type of the expression whose span is
// exactly the query's. It only translates: types are passed through as
// ez-checker prints them. Standard library only.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"
)

type request struct {
	Test     string            `json:"test"`
	Options  map[string]string `json:"options"`
	Files    []file            `json:"files"`
	Symlinks map[string]string `json:"symlinks"`
	Queries  []query           `json:"queries"`
}

type file struct {
	Name string `json:"name"`
	Text string `json:"text"`
	Lib  bool   `json:"lib"`
}

type query struct {
	ID    string `json:"id"`
	File  string `json:"file"`
	Start int    `json:"start"`
	End   int    `json:"end"`
	Line  int    `json:"line"`
	Text  string `json:"text"`
}

type result struct {
	ID     string  `json:"id"`
	Type   *string `json:"type"`
	Reason string  `json:"reason,omitempty"`
}

type reply struct {
	Test    string   `json:"test"`
	Status  string   `json:"status"`
	Results []result `json:"results"`
}

// ezOutput is `ez-checker types --json`.
type ezOutput struct {
	Files []struct {
		File        string `json:"file"`
		Expressions []struct {
			Line      int    `json:"line"`
			Column    int    `json:"column"`
			EndLine   int    `json:"endLine"`
			EndColumn int    `json:"endColumn"`
			Text      string `json:"text"`
			Type      string `json:"type"`
		} `json:"expressions"`
	} `json:"files"`
}

// checked lists the extensions ez-checker checks; other files (JSON,
// package.json, ...) are written to disk for imports but not named.
var checked = []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"}

// targets ez-checker accepts for --target.
var targets = map[string]bool{"es5": true, "es2015": true, "es2016": true, "es2017": true, "es2018": true, "es2019": true,
	"es2020": true, "es2021": true, "es2022": true, "es2023": true, "esnext": true}

func main() {
	ez := flag.String("ez-checker", "ez-checker", "path to the ez-checker binary")
	timeout := flag.Duration("timeout", 25*time.Second, "time limit per ez-checker run (the harness's own limit is the real one)")
	flag.Parse()
	in := bufio.NewReaderSize(os.Stdin, 1<<20)
	out := bufio.NewWriter(os.Stdout)
	for {
		line, err := in.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var req request
			var rep reply
			if jerr := json.Unmarshal(line, &req); jerr != nil {
				fmt.Fprintln(os.Stderr, "bad request:", jerr)
				os.Exit(2)
			}
			rep = handle(&req, *ez, *timeout)
			b, _ := json.Marshal(&rep)
			out.Write(append(b, '\n'))
			out.Flush()
		}
		if err != nil {
			return
		}
	}
}

func handle(req *request, ez string, timeout time.Duration) reply {
	rep := reply{Test: req.Test, Status: "ok", Results: []result{}}
	dir, err := os.MkdirTemp(".", "t-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "mkdir:", err)
		rep.Status = "crash"
		return rep
	}
	defer os.RemoveAll(dir)
	abs, _ := filepath.Abs(dir)
	var names []string
	for _, f := range req.Files {
		if f.Lib {
			continue // ez-checker ships its own lib types
		}
		rel, err := local(f.Name)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			rep.Status = "crash"
			return rep
		}
		p := filepath.Join(abs, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err == nil {
			err = os.WriteFile(p, []byte(f.Text), 0o644)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "write:", err)
			rep.Status = "crash"
			return rep
		}
		if isChecked(rel) {
			names = append(names, rel)
		}
	}
	types := map[span]string{}
	if len(names) > 0 {
		args := []string{"types", "--json", "--root", abs}
		if !isTrue(req.Options["strict"]) {
			args = append(args, "--no-strict")
		}
		if t := firstValue(req.Options["target"]); targets[t] {
			args = append(args, "--target", t)
		}
		args = append(args, "--")
		args = append(args, names...)
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, ez, args...)
		cmd.Dir = abs
		cmd.Stderr = &limitedStderr{max: 4096}
		stdout, runErr := cmd.Output()
		var o ezOutput
		if jerr := json.Unmarshal(stdout, &o); jerr != nil {
			// Exit 1 still prints types for what parsed; no JSON at all
			// means ez-checker could not check this test.
			var ee *exec.ExitError
			if errors.As(runErr, &ee) && ee.ExitCode() == 1 {
				rep.Status = "parse-error"
			} else {
				fmt.Fprintln(os.Stderr, "ez-checker:", runErr)
				rep.Status = "crash"
			}
			return rep
		}
		texts := map[string]string{}
		for _, f := range req.Files {
			if rel, err := local(f.Name); err == nil {
				texts[rel] = f.Text
			}
		}
		for _, f := range o.Files {
			rel := path.Clean(filepath.ToSlash(f.File))
			if r, err := filepath.Rel(abs, f.File); err == nil && filepath.IsAbs(f.File) {
				rel = filepath.ToSlash(r)
			}
			text, ok := texts[rel]
			if !ok {
				continue
			}
			li := newLineIndex(text)
			for _, e := range f.Expressions {
				s, ok1 := li.offset(e.Line, e.Column)
				t, ok2 := li.offset(e.EndLine, e.EndColumn)
				if !ok1 || !ok2 {
					continue
				}
				k := span{"/" + rel, s, t}
				if _, dup := types[k]; !dup { // outer expressions come first
					types[k] = e.Type
				}
			}
		}
	}
	for _, q := range req.Queries {
		rel, err := local(q.File)
		if err != nil {
			rep.Results = append(rep.Results, result{ID: q.ID, Reason: "no-node"})
			continue
		}
		if t, ok := types[span{"/" + rel, q.Start, q.End}]; ok {
			t := t
			rep.Results = append(rep.Results, result{ID: q.ID, Type: &t})
		} else {
			rep.Results = append(rep.Results, result{ID: q.ID, Reason: "no-node"})
		}
	}
	return rep
}

type span struct {
	file       string
	start, end int
}

// local turns an absolute virtual path into a relative one, refusing `..`
// (the harness already does; this adapter never writes outside its
// directory either way).
func local(p string) (string, error) {
	if !strings.HasPrefix(p, "/") || strings.ContainsAny(p, "\x00\\") {
		return "", fmt.Errorf("bad path %q", p)
	}
	rel := strings.TrimPrefix(path.Clean(p), "/")
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return "", fmt.Errorf("bad path %q", p)
		}
	}
	if rel == "" || !filepath.IsLocal(filepath.FromSlash(rel)) {
		return "", fmt.Errorf("bad path %q", p)
	}
	return rel, nil
}

func isChecked(name string) bool {
	for _, e := range checked {
		if strings.HasSuffix(strings.ToLower(name), e) {
			return true
		}
	}
	return false
}

func isTrue(v string) bool { return strings.EqualFold(strings.TrimSpace(v), "true") }

func firstValue(v string) string {
	v, _, _ = strings.Cut(v, ",")
	return strings.ToLower(strings.TrimSpace(v))
}

// lineIndex maps ez-checker's 1-based line and column (lines split at '\n',
// columns counting code points) to a byte offset, as its LineIndex.offset.
type lineIndex struct {
	src    string
	starts []int
}

func newLineIndex(src string) *lineIndex {
	li := &lineIndex{src: src, starts: []int{0}}
	for i := 0; i < len(src); i++ {
		if src[i] == '\n' {
			li.starts = append(li.starts, i+1)
		}
	}
	return li
}

func (li *lineIndex) offset(line, col int) (int, bool) {
	if line < 1 || line > len(li.starts) || col < 1 {
		return 0, false
	}
	ls := li.starts[line-1]
	le := len(li.src)
	if line < len(li.starts) {
		le = li.starts[line] - 1
	}
	c := 1
	for i := ls; i < le; i++ {
		if li.src[i]&0xC0 == 0x80 {
			continue
		}
		if c == col {
			return i, true
		}
		c++
	}
	if c == col {
		return le, true
	}
	return 0, false
}

// limitedStderr passes the first max bytes of ez-checker's stderr to ours
// (the harness caps and escapes it) and drops the rest.
type limitedStderr struct{ max, n int }

func (l *limitedStderr) Write(p []byte) (int, error) {
	if room := l.max - l.n; room > 0 {
		k := min(room, len(p))
		os.Stderr.Write(p[:k])
		l.n += k
	}
	return len(p), nil
}
