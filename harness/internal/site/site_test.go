package site

import (
	"os"
	"strings"
	"testing"

	"github.com/ericsssan/ts-conformance/harness/internal/score"
)

const commit = "0123456789abcdef0123456789abcdef01234567"

// hostile would be markup, an attribute break or a script if not escaped.
const hostile = `"'><script>alert(1)</script><img src=x onerror=a>&`

// madeUp is an input with made-up figures.
func madeUp(t *testing.T) *Input {
	t.Helper()
	readme, err := os.ReadFile("../../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	counts := score.Counts{N: 8, Covered: 4, Exact: 1, Normalised: 2}
	row := func(name string) Checker {
		return Checker{Name: name, Repository: "https://github.com/o/" + name, Version: "v1.2.3", Scope: "Scope of " + name + ".",
			Sandbox: "docker", Summary: score.Summary{All: counts, Unambiguous: counts, NoErrorTests: counts},
			Tests: 3, Statuses: map[string]int{"ok": 3}}
	}
	ref := row("tsgo")
	ref.Reference = true
	return &Input{Commit: commit, Readme: string(readme), Tag: "v7.0.2", TSCommit: commit, TimeoutSecs: 30, MemoryBytes: 1 << 32, ToolMinutes: 30,
		Checkers: []Checker{row("zed"), ref, row("alpha")}}
}

func build(t *testing.T, in *Input) map[string]string {
	t.Helper()
	files, err := Build(in)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for k, v := range files {
		out[k] = string(v)
	}
	return out
}

func TestEveryPage(t *testing.T) {
	pages := build(t, madeUp(t))
	for _, name := range []string{"index.html", "methodology.html", "checkers/alpha.html", "checkers/tsgo.html", "checkers/zed.html"} {
		p, ok := pages[name]
		if !ok {
			t.Fatalf("no %s", name)
		}
		for _, want := range []string{
			`<meta http-equiv="Content-Security-Policy" content="default-src &#39;none&#39;; script-src &#39;none&#39;; object-src &#39;none&#39;; base-uri &#39;none&#39;; form-action &#39;none&#39;; style-src &#39;self&#39;; img-src &#39;self&#39;">`,
			"ts-conformance is an independent project.",
			"welcome to criticise, correct or ask for changes",
			`<a href="https://github.com/ericsssan/ts-conformance/issues">issue</a>`,
			"git checkout " + commit,
			"harness/harness run --adapter ",
		} {
			if !strings.Contains(p, want) {
				t.Errorf("%s: no %q", name, want)
			}
		}
		// The disclaimer is above any result.
		if d, r := strings.Index(p, "independent project"), strings.Index(p, "<main>"); d > r {
			t.Errorf("%s: disclaimer after the content", name)
		}
		for _, bad := range []string{"<script", "style=", "http://"} {
			if strings.Contains(p, bad) {
				t.Errorf("%s: has %q", name, bad)
			}
		}
	}
	if len(pages) != 6 || pages["style.css"] == "" {
		t.Errorf("%d files", len(pages))
	}
}

func TestOverview(t *testing.T) {
	p := build(t, madeUp(t))["index.html"]
	ref, checkers := strings.Index(p, "<h2>Reference rows</h2>"), strings.Index(p, "<h2>Checkers</h2>")
	at := func(name string) int { return strings.Index(p, `href="checkers/`+name+`.html"`) }
	if !(0 <= ref && ref < at("tsgo") && at("tsgo") < checkers && checkers < at("alpha") && at("alpha") < at("zed")) {
		t.Errorf("rows out of order: %d %d %d %d %d", ref, at("tsgo"), checkers, at("alpha"), at("zed"))
	}
	for _, want := range []string{"Scope of alpha.", "<code>v1.2.3</code>", "50.00%", "12.50%", "25.00%", "4 declined",
		"/blob/" + commit + "/adapters/alpha/README.md"} {
		if !strings.Contains(p, want) {
			t.Errorf("no %q", want)
		}
	}
}

func TestEscaping(t *testing.T) {
	in := madeUp(t)
	in.Tag, in.TSCommit = hostile, hostile
	in.Readme = "## Disclaimer\n\nA & B \"c\" [x>\"](https://e.example/\"><script>)\n"
	c := &in.Checkers[0]
	c.Repository = "javascript:alert(1)"
	c.Version, c.Scope, c.Image, c.ParserVersion = hostile, hostile, hostile, hostile
	c.Summary.NormaliserVersion = hostile
	c.Summary.BySuite = map[string]score.Counts{hostile: c.Summary.All}
	c.Statuses = map[string]int{hostile: 1}
	for name, p := range build(t, in) {
		for _, bad := range []string{"<script", "<img", `href="javascript:`} {
			if strings.Contains(p, bad) {
				t.Errorf("%s: has %q", name, bad)
			}
		}
	}
}

func TestShellQuote(t *testing.T) {
	in := madeUp(t)
	c := &in.Checkers[0]
	c.Version = "a'; rm -rf / #"
	if got, want := reproduce(commit, c), `--checker-version 'a'\''; rm -rf / #' `; !strings.Contains(got, want) {
		t.Errorf("no %s in %s", want, got)
	}
}

// The command records what the checker page shows, on every page that has it.
func TestReproduceNormaliserImpact(t *testing.T) {
	in := madeUp(t)
	const want = " \\\n  --normaliser-impact --out \"$work/out\""
	for i := range in.Checkers {
		if got := reproduce(commit, &in.Checkers[i]); !strings.HasSuffix(got, want) {
			t.Errorf("no %q at the end of %s", want, got)
		}
	}
	for name, p := range build(t, in) {
		if runs := strings.Count(p, "harness/harness run --adapter "); strings.Count(p, "--normaliser-impact") != runs {
			t.Errorf("%s: %d runs, not all with --normaliser-impact", name, runs)
		}
	}
}

func TestRefused(t *testing.T) {
	for name, edit := range map[string]func(*Input){
		"commit":      func(in *Input) { in.Commit = "main" },
		"no checkers": func(in *Input) { in.Checkers = nil },
		"duplicate":   func(in *Input) { in.Checkers[0].Name = "alpha" },
		"path name":   func(in *Input) { in.Checkers[0].Name = "../x" },
		"no version":  func(in *Input) { in.Checkers[0].Version = "" },
		"no scope":    func(in *Input) { in.Checkers[0].Scope = " " },
		"local":       func(in *Input) { in.Checkers[0].Sandbox = "local" },
		"no section":  func(in *Input) { in.Readme = "# x\n" },
		"empty":       func(in *Input) { in.Readme = "## Disclaimer\n\n## Goal\n\ntext\n" },
		"markdown":    func(in *Input) { in.Readme = "## Disclaimer\n\n**bold**\n" },
		"list":        func(in *Input) { in.Readme = "## Disclaimer\n\n- one\n" },
		"link":        func(in *Input) { in.Readme = "## Disclaimer\n\n[a](http://e.example/)\n" },
	} {
		in := madeUp(t)
		edit(in)
		if _, err := Build(in); err == nil {
			t.Errorf("%s: built", name)
		}
	}
}

// A baselines adapter is not run or limited as a protocol one is.
func TestMethodologyBaselines(t *testing.T) {
	in := madeUp(t)
	const want = "zed has a baselines adapter and is run as <code>run --jobs 4</code>."
	if p := build(t, in)["methodology.html"]; strings.Contains(p, "has a baselines adapter") {
		t.Error("names a baselines adapter where there is none")
	}
	in.Checkers[0].Command = "run --jobs 4"
	p := build(t, in)["methodology.html"]
	for _, w := range []string{want, "stopped after 30 minutes", "no positions"} {
		if !strings.Contains(p, w) {
			t.Errorf("no %q", w)
		}
	}
}

func TestNormaliserImpact(t *testing.T) {
	in := madeUp(t)
	in.Checkers[0].Summary.NormaliserImpact = &score.NormaliserImpact{Whitespace: 5, MemberOrder: 0, Separators: 7}
	pages := build(t, in)
	const missing = "The normaliser impact was not recorded for this run."
	p := pages["checkers/zed.html"]
	for _, want := range []string{
		"The stages are cumulative",
		`<th scope="row">Whitespace</th><td>5</td>`,
		`<th scope="row">Member ordering</th><td>0</td>`,
		`<th scope="row">Separators</th><td>7</td>`,
	} {
		if !strings.Contains(p, want) {
			t.Errorf("no %q", want)
		}
	}
	if strings.Contains(p, missing) {
		t.Errorf("has %q", missing)
	}
	old := pages["checkers/alpha.html"]
	if !strings.Contains(old, missing) || strings.Contains(old, "Member ordering") {
		t.Error("a summary without the field is not shown as not recorded")
	}
}

// A checker without a result keeps its row, in order, and has no page.
func TestNoResult(t *testing.T) {
	in := madeUp(t)
	in.Checkers = append(in.Checkers, Checker{Name: "mid", Scope: hostile, NoResult: true})
	pages := build(t, in)
	index := pages["index.html"]
	a, m, z := strings.Index(index, "Scope of alpha."), strings.Index(index, "No result in this run."), strings.Index(index, "Scope of zed.")
	if !(a < m && m < z) {
		t.Errorf("rows at %d, %d, %d", a, m, z)
	}
	if _, ok := pages["checkers/mid.html"]; ok {
		t.Error("a page without a result")
	}
	for name, p := range pages {
		if strings.Contains(p, "<script") || strings.Contains(p, "--adapter mid ") {
			t.Errorf("%s: markup or a command for mid", name)
		}
	}
}
