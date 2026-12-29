package main

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ericsssan/ts-conformance/harness/internal/adapter"
	"github.com/ericsssan/ts-conformance/harness/internal/archive"
	"github.com/ericsssan/ts-conformance/harness/internal/config"
	"github.com/ericsssan/ts-conformance/harness/internal/corpus"
	"github.com/ericsssan/ts-conformance/harness/internal/lock"
	"github.com/ericsssan/ts-conformance/harness/internal/normalise"
	"github.com/ericsssan/ts-conformance/harness/internal/reference"
	"github.com/ericsssan/ts-conformance/harness/internal/runner"
	"github.com/ericsssan/ts-conformance/harness/internal/score"
)

func TestRunRefusesClaimedOutput(t *testing.T) {
	out := t.TempDir()
	for _, name := range []string{claimName, "!keep"} {
		if err := os.WriteFile(filepath.Join(out, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	root := filepath.Join("..", "..", "..")
	err := cmdRun([]string{
		"--lock", filepath.Join(root, "corpus.lock"),
		"--config", filepath.Join(root, "harness.toml"),
		"--adapters", filepath.Join(root, "adapters"),
		"--adapter", "tsgo", "--out", out,
	})
	if err == nil || !strings.Contains(err.Error(), claimName) {
		t.Fatalf("run with a claimed directory: %v", err)
	}
	entries, err := os.ReadDir(out)
	if err != nil || len(entries) != 2 {
		t.Fatalf("output directory after refusal: %v, %v", entries, err)
	}
	for _, name := range []string{claimName, "!keep"} {
		if got, err := os.ReadFile(filepath.Join(out, name)); err != nil || string(got) != name {
			t.Errorf("%s after refusal: %q, %v", name, got, err)
		}
	}
}

// TestBaselinesAdapter scores tsrs-style output for the fixture corpus: the
// checker's `.types` files are the reference's with one type changed, one
// file missing and one placeholder answer.
func TestBaselinesAdapter(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "compiler")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("testdata/fixture/baselines/simple.types")
	if err != nil {
		t.Fatal(err)
	}
	s := strings.Replace(string(b), ">x + x : number", ">x + x : string", 1)
	s = strings.Replace(s, ">1 : 1", ">1 : ?", 1)
	os.WriteFile(filepath.Join(dir, "simple.types"), []byte(s), 0o644)
	b, _ = os.ReadFile("testdata/fixture/baselines/errs.types")
	os.WriteFile(filepath.Join(dir, "errs.types"), b, 0o644)
	// multi.types is missing: that test is a crash.

	ad := &adapter.Adapter{Name: "fake", Placeholders: []string{"?"}}
	ba := &baselinesAnswerer{dir: filepath.Dir(dir), roots: map[string]string{"compiler": "testdata/fixture"}}
	if err := checkTree(ba.dir); err != nil {
		t.Fatal(err)
	}
	sum := &RunSummary{Statuses: map[string]int{}}
	sink := &runSink{self: newSelfScorer(nil), ans: ba, ad: ad, sum: sum, sc: score.New(normalise.Normalise, normalise.Version)}
	c, err := reference.BuildSuite("compiler", "testdata/fixture/baselines", "testdata/fixture", &reference.Outputs{Answers: sink, Inputs: sink}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := sink.flush(score.StatusCrash); err != nil {
		t.Fatal(err)
	}
	a := sink.sc.S.All
	self := sink.self.result().Summary.All
	if a.N != self.N || sum.Tests != 3 || sum.Statuses["ok"] != 2 || sum.Statuses["crash"] != 1 {
		t.Fatalf("N %d/%d, %+v", a.N, self.N, sum)
	}
	if sum.PlaceholderAnswer != 1 {
		t.Errorf("placeholders %d", sum.PlaceholderAnswer)
	}
	// Everything the self-check covers, less the missing file, the
	// placeholder and the changed type.
	multi := 0
	for _, s := range []string{"multi"} {
		b, _ := os.ReadFile("testdata/fixture/baselines/" + s + ".types")
		multi = strings.Count(string(b), "\n>")
	}
	if a.Covered != self.Covered-multi-1 || a.Exact != a.Covered-1 || a.Wrong() != 1 {
		t.Errorf("covered %d exact %d wrong %d (self covered %d, multi %d, counts %+v)", a.Covered, a.Exact, a.Wrong(), self.Covered, multi, c)
	}
	out := formatRun(&RunSummary{Checker: "fake", Sandbox: "local", DebugOnly: true, Summary: sink.sc.S, Statuses: sum.Statuses, Tests: 3}, sink.self.result())
	for _, want := range []string{"[local, debugging only]", "coverage    ", "(unambiguous ", "crash 1, ok 2"} {
		if !strings.Contains(out, want) {
			t.Errorf("summary lacks %q:\n%s", want, out)
		}
	}
}

func TestRunBreakdowns(t *testing.T) {
	root := t.TempDir()
	baselines := filepath.Join(root, "baselines")
	var source, baseline, answered strings.Builder
	const header = "//// [tests/cases/compiler/mixed.ts] ////\n"
	baseline.WriteString(header)
	answered.WriteString(header)
	files := []struct{ name, typ, answer string }{
		{"a.ts", "string", "string"},
		{"b.tsx", "number | string", "string | number"},
		{"c.d.ts", "any", "any"},
		{"d.js", "number", "?"},
		{"e.JSX", "string", "number"},
		{"f.d.mts", "string", "string"},
		{"g.d.cts", "string", "string"},
		{"h.mjs", "string", "string"},
	}
	for _, f := range files {
		fmt.Fprintf(&source, "// @filename: %s\nx;\n", f.name)
		fmt.Fprintf(&baseline, "\n=== %s ===\nx;\n>x : %s\n", f.name, f.typ)
		fmt.Fprintf(&answered, "\n=== %s ===\nx;\n>x : %s\n", f.name, f.answer)
	}
	writeFile(t, filepath.Join(root, "tests/cases/compiler/mixed.ts"), source.String())
	writeFile(t, filepath.Join(baselines, "mixed.types"), baseline.String())
	writeFile(t, filepath.Join(baselines, "mixed.errors.txt"), "")
	writeFile(t, filepath.Join(baselines, "orphan.types"),
		"//// [tests/cases/compiler/missing.ts] ////\n\n=== orphan.jsx ===\nx;\n>x : string\n")

	// Use the same variant name in both suites. The checker gives no
	// conformance answers even though it answered the compiler variant.
	conformance := filepath.Join(root, "conformance-baselines")
	writeFile(t, filepath.Join(root, "tests/cases/conformance/mixed.js"), "x;\n")
	writeFile(t, filepath.Join(conformance, "mixed.types"),
		"//// [tests/cases/conformance/mixed.js] ////\n\n=== mixed.js ===\nx;\n>x : string\n")

	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "compiler/mixed.types"), answered.String())
	for _, filter := range []string{"", "mixed*"} {
		sc := score.New(normalise.Normalise, normalise.Version)
		sc.S.ByLanguage = &score.LanguageCounts{}
		sc.S.BySuite = map[string]score.Counts{"compiler": {}, "conformance": {}}
		sum := &RunSummary{Statuses: map[string]int{}}
		sink := &runSink{sc: sc, sum: sum, self: newSelfScorer(nil), noTestLog: true,
			ans: &baselinesAnswerer{dir: dir, roots: map[string]string{"compiler": root, "conformance": root}},
			ad:  &adapter.Adapter{Placeholders: []string{"?"}}}
		for _, suite := range []struct{ name, dir string }{{"compiler", baselines}, {"conformance", conformance}} {
			if _, err := reference.BuildSuite(suite.name, suite.dir, root, &reference.Outputs{Answers: sink, Inputs: sink}, filter); err != nil {
				t.Fatal(err)
			}
		}
		if err := sink.flush(score.StatusCrash); err != nil {
			t.Fatal(err)
		}
		exact := score.Counts{N: 1, Covered: 1, Exact: 1, Normalised: 1}
		want := score.LanguageCounts{
			TS: exact, TSX: score.Counts{N: 1, Covered: 1, Normalised: 1},
			DTS: score.Counts{N: 1, Covered: 1, Exact: 1, Normalised: 1, TrivialMatches: 1},
			JS:  score.Counts{N: 1}, JSX: score.Counts{N: 1, Covered: 1},
			MTS: exact, CTS: exact, Other: exact,
		}
		compiler := score.Counts{N: 8, Covered: 7, Exact: 5, Normalised: 6, TrivialMatches: 1}
		unambiguous := compiler
		unambiguous.N++
		noErrors := score.Counts{N: 1}
		want.JS.N++
		if filter == "" {
			want.JSX.N++
			compiler.N++
			noErrors.N++
		}
		all := compiler
		all.N++
		if got := *sc.S.ByLanguage; got != want {
			t.Errorf("filter %q: by_language = %+v, want %+v", filter, got, want)
		}
		wantSuites := map[string]score.Counts{"compiler": compiler, "conformance": {N: 1}}
		if !maps.Equal(sc.S.BySuite, wantSuites) {
			t.Errorf("filter %q: by_suite = %+v, want %+v", filter, sc.S.BySuite, wantSuites)
		}
		if sc.S.All != all || sc.S.Unambiguous != unambiguous || sc.S.NoErrorTests != noErrors || sum.PlaceholderAnswer != 1 {
			t.Errorf("filter %q: summary = %+v, placeholders = %d", filter, sc.S, sum.PlaceholderAnswer)
		}
	}
}

func TestRunProtocolSuiteBreakdown(t *testing.T) {
	root := t.TempDir()
	baselines := filepath.Join(root, "baselines")
	writeFile(t, filepath.Join(root, "tests/cases/compiler/case.ts"), "x;\n")
	writeFile(t, filepath.Join(baselines, "case.types"),
		"//// [tests/cases/compiler/case.ts] ////\n\n=== case.ts ===\nx;\n>x : any\n")
	writeFile(t, filepath.Join(root, "tests/cases/conformance/case.ts"), "x;\n")
	conformance := filepath.Join(root, "conformance-baselines")
	writeFile(t, filepath.Join(conformance, "case.types"),
		"//// [tests/cases/conformance/case.ts] ////\n\n=== case.ts ===\nx;\n>x : any\n\n=== missing.ts ===\nx;\n>x : any\n")

	r, err := runner.New([]string{"/bin/sh", "-c", `while read -r request; do
case "$request" in
  *'"test":"compiler/case"'*) printf '%s\n' '{"test":"compiler/case","status":"ok","results":[{"id":"compiler/case#case.ts#0","type":"any"}]}' ;;
  *'"test":"conformance/case"'*) printf '%s\n' '{"test":"conformance/case","status":"ok","results":[]}' ;;
esac
done`}, nil, nil, runner.Limits{Timeout: 2 * time.Second, MemoryBytes: 1 << 30, StdoutBytes: 1024, LineBytes: 1024})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	sc := score.New(normalise.Normalise, normalise.Version)
	sc.S.BySuite = map[string]score.Counts{"compiler": {}, "conformance": {}}
	sink := &runSink{self: newSelfScorer(nil), ans: &protocolAnswerer{r: r}, ad: &adapter.Adapter{},
		sc: sc, sum: &RunSummary{Statuses: map[string]int{}}, noTestLog: true}
	for _, suite := range []struct{ name, dir string }{{"compiler", baselines}, {"conformance", conformance}} {
		if _, err := reference.BuildSuite(suite.name, suite.dir, root, &reference.Outputs{Answers: sink, Inputs: sink}, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := sink.flush(score.StatusCrash); err != nil {
		t.Fatal(err)
	}
	want := map[string]score.Counts{
		"compiler":    {N: 1, Covered: 1, Exact: 1, Normalised: 1, TrivialMatches: 1},
		"conformance": {N: 2},
	}
	all := score.Counts{N: 3, Covered: 1, Exact: 1, Normalised: 1, TrivialMatches: 1}
	if !maps.Equal(sc.S.BySuite, want) || sc.S.All != all || sink.sum.Statuses[score.StatusOK] != 2 {
		t.Errorf("by_suite = %+v, all = %+v, statuses = %v", sc.S.BySuite, sc.S.All, sink.sum.Statuses)
	}
}

func TestCheckTree(t *testing.T) {
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "a"), []byte("x"), 0o644)
	if err := checkTree(d); err != nil {
		t.Fatal(err)
	}
	os.Link(filepath.Join(d, "a"), filepath.Join(d, "b"))
	if checkTree(d) == nil {
		t.Error("hard link accepted")
	}
	os.Remove(filepath.Join(d, "b"))
	os.Symlink("/etc/passwd", filepath.Join(d, "c"))
	if checkTree(d) == nil {
		t.Error("symlink accepted")
	}
}

func TestRepoAdapters(t *testing.T) {
	for _, n := range []string{"ez-checker", "tsrs"} {
		if _, err := adapter.Load("../../../adapters", n); err != nil {
			t.Error(err)
		}
	}
}

// TestImagePin: an image without a digest is refused unless
// --unpinned-image is given.
func TestImagePin(t *testing.T) {
	ad := &adapter.Adapter{Name: "x"}
	lim := config.Limits{MemoryBytes: 1, DiskBytes: 1, Pids: 1}
	for _, img := range []string{"alpine:latest", "alpine@sha256:abc", "alpine@sha256:" + strings.Repeat("G", 64)} {
		if _, err := sandboxFor("container", "docker", img, false, ad, "/b", lim); err == nil || !strings.Contains(err.Error(), "pinned") {
			t.Errorf("%s: %v", img, err)
		}
	}
	sb, err := sandboxFor("container", "docker", "alpine:latest", true, ad, "/host/build", lim)
	if err != nil {
		t.Fatal(err)
	}
	b, p := adapterPaths(sb, "/host/build")
	ad.Run = []string{"{build}/bin/a"}
	argv, err := ad.Argv(map[string]string{"{build}": b})
	if err != nil || argv[0] != "/adapter/bin/a" || p != "/adapter/bin:/usr/local/bin:/usr/bin:/bin" {
		t.Errorf("unpinned container: argv %v env PATH=%s %v", argv, p, err)
	}
	if lb, _ := adapterPaths(&runner.Local{}, "/host/build"); lb != "/host/build" {
		t.Errorf("local build %s", lb)
	}
	if !adapter.PinnedImage("alpine@sha256:" + strings.Repeat("a", 64)) {
		t.Error("pinned image refused")
	}
	if exitCode(syscall.SIGTERM) != 143 || exitCode(os.Interrupt) != 130 {
		t.Error("exit codes")
	}
}

const correctionPin = "1e4744d68260a7cb91b62b12edc3f6a2187faaf1"

// TestTextAnchor: a corrected span maps back to its text anchor, only at
// the pin and for the same text and span.
func TestTextAnchor(t *testing.T) {
	const id, text = "conformance/jsxInvalidEsprimaTestSuite#28.tsx#0", "<a b=}>;"
	for _, tc := range []struct {
		name, commit, id, text string
		start, end, wantEnd    int
	}{
		{"corrected", correctionPin, id, text, 0, 9, 8},
		{"other span", correctionPin, id, text, 0, 7, 7},
		{"other commit", strings.Repeat("0", 40), id, text, 0, 9, 9},
		{"other text", correctionPin, id, "<a b=<}>;", 0, 9, 9},
		{"other id", correctionPin, id + "0", text, 0, 9, 9},
	} {
		if s, e := reference.TextAnchor(tc.commit, tc.id, tc.text, tc.start, tc.end); s != tc.start || e != tc.wantEnd {
			t.Errorf("%s: anchor %d..%d, want %d..%d", tc.name, s, e, tc.start, tc.wantEnd)
		}
	}
	// An ambiguous entry: compiler/2dArrays entry 6.
	if s, e := reference.TextAnchor(correctionPin, "compiler/2dArrays#2dArrays.ts#6", "[]", 95, 97); s != 90 || e != 92 {
		t.Errorf("ambiguous entry: anchor %d..%d, want 90..92", s, e)
	}
}

// TestBaselinesCommit: newBaselinesAnswerer passes the corpus commit on, so
// that its queries are mapped back to text anchors.
func TestBaselinesCommit(t *testing.T) {
	co := &corpus.Corpus{Lock: &lock.Lock{Commit: correctionPin}}
	b, err := newBaselinesAnswerer(&adapter.Adapter{Name: "fake"}, t.TempDir(), "", "", co, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	defer b.close()
	if b.commit != correctionPin {
		t.Fatalf("commit %q, want %q", b.commit, correctionPin)
	}
}

// TestBaselinesCorrectedSpan: a checker's entry still answers a reference
// entry whose span was corrected.
func TestBaselinesCorrectedSpan(t *testing.T) {
	const name = "jsxInvalidEsprimaTestSuite"
	root, base := t.TempDir(), t.TempDir()
	write := func(p, s string) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(root, "tests/cases/conformance", name+".tsx"), "// @filename: 28.tsx\n<a b=}>;\n")
	write(filepath.Join(base, "conformance", name+".types"),
		"//// [tests/cases/conformance/"+name+".tsx] ////\n\n=== 28.tsx ===\n<a b=}>;\n><a b=}>; : any\n")
	ba := &baselinesAnswerer{commit: correctionPin, dir: base, roots: map[string]string{"conformance": root}}
	sum := &RunSummary{Statuses: map[string]int{}}
	sink := &runSink{self: newSelfScorer(nil), ans: ba, ad: &adapter.Adapter{Name: "fake"}, sum: sum,
		sc: score.New(normalise.Normalise, normalise.Version)}
	out := &reference.Outputs{Answers: sink, Inputs: sink, ReferenceCommit: correctionPin}
	if _, err := reference.BuildSuite("conformance", filepath.Join(base, "conformance"), root, out, ""); err != nil {
		t.Fatal(err)
	}
	if err := sink.flush(score.StatusCrash); err != nil {
		t.Fatal(err)
	}
	if a := sink.sc.S.All; a.N != 1 || a.Exact != 1 {
		t.Fatalf("N %d exact %d, statuses %v", a.N, a.Exact, sum.Statuses)
	}
}

func TestBaselinesRepeatedSuper(t *testing.T) {
	const variant = "superAccess2"
	const test = "compiler/" + variant
	const file = variant + ".ts"
	root := t.TempDir()
	source := "x" + strings.Repeat(" ", 95) + "super;" + strings.Repeat(" ", 40) + "// super"
	casePath := filepath.Join("tests", "cases", "compiler", file)
	if err := os.MkdirAll(filepath.Join(root, filepath.Dir(casePath)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, casePath), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	if err := os.Mkdir(filepath.Join(base, "compiler"), 0o755); err != nil {
		t.Fatal(err)
	}
	ba := &baselinesAnswerer{commit: correctionPin, dir: base, roots: map[string]string{"compiler": root}}
	queryStart, queryEnd := 96, 101
	firstID, secondID := test+"#"+file+"#10", test+"#"+file+"#11"
	qs := []reference.Query{
		{ID: firstID, Text: "super", Start: &queryStart, End: &queryEnd},
		{ID: secondID, Text: "super", Start: &queryStart, End: &queryEnd},
	}
	for _, tc := range []struct{ name, earlier string }{
		{"complete", ">x : any\n"},
		{"missing earlier entry", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			baseline := "//// [" + filepath.ToSlash(casePath) + "] ////\n\n=== " + file + " ===\n" + source + "\n" +
				tc.earlier + strings.Repeat("> : any\n", 9) + ">super : any\n>super : typeof P\n"
			if err := os.WriteFile(filepath.Join(base, "compiler", variant+".types"), []byte(baseline), 0o644); err != nil {
				t.Fatal(err)
			}
			out, err := ba.answer("compiler", &reference.TestInput{Test: test}, qs)
			if err != nil || out.Status != score.StatusOK {
				t.Fatalf("answer: %+v, %v", out, err)
			}
			for id, want := range map[string]string{firstID: "any", secondID: "typeof P"} {
				if got := out.Answers[id].Type; got == nil || *got != want {
					t.Errorf("answer for %s: %+v, want %s", id, out.Answers[id], want)
				}
			}
		})
	}
}

func TestProtocolSelfCheckFailures(t *testing.T) {
	lim := lock.SelfCheckLimits{MaxDeclined: 2}
	for _, tc := range []struct {
		name    string
		counts  score.Counts
		partial bool
		want    int
	}{
		{"all answered", score.Counts{N: 10, Covered: 9, Exact: 9}, false, 0},
		{"at the allowance", score.Counts{N: 10, Covered: 7, Exact: 7}, false, 0},
		{"over the allowance", score.Counts{N: 10, Covered: 6, Exact: 6}, false, 1},
		{"filtered run", score.Counts{N: 10, Covered: 6, Exact: 6}, true, 0},
		{"one differing answer", score.Counts{N: 10, Covered: 9, Exact: 8, Normalised: 9}, false, 1},
		{"no answers", score.Counts{N: 10}, true, 1},
	} {
		got := protocolSelfCheckFailures(score.Summary{All: tc.counts}, 1, lim, tc.partial)
		if len(got) != tc.want {
			t.Errorf("%s: failures %q, want %d", tc.name, got, tc.want)
		}
	}
}

// TestRunArchiveHashes: what a run scores hashes to the same archives as the
// reference built directly, and a run of less does not.
func TestRunArchiveHashes(t *testing.T) {
	lic := map[string][]byte{}
	for _, n := range archive.LicenseFiles {
		lic[n] = []byte("x")
	}
	sums := func(filter string, run bool) [2]string {
		a, err := startArchives(archive.Pin{}, nil, lic, "", "")
		if err != nil {
			t.Fatal(err)
		}
		out := &reference.Outputs{Answers: a.ans, Inputs: a.in}
		if run {
			sink := &runSink{arch: a, self: newSelfScorer(nil), ans: &baselinesAnswerer{dir: t.TempDir()}, ad: &adapter.Adapter{},
				sum: &RunSummary{Statuses: map[string]int{}}, sc: score.New(normalise.Normalise, normalise.Version)}
			out = &reference.Outputs{Answers: sink, Inputs: sink}
		}
		c, err := reference.BuildSuite("compiler", "testdata/fixture/baselines", "testdata/fixture", out, filter)
		if err != nil {
			t.Fatal(err)
		}
		in, ans, err := a.close(&Counts{Suites: []*reference.SuiteCounts{c}})
		if err != nil {
			t.Fatal(err)
		}
		return [2]string{in, ans}
	}
	whole, scored, part := sums("", false), sums("", true), sums("simple*", true)
	if whole != scored {
		t.Errorf("a run hashes to %v, the reference to %v", scored, whole)
	}
	if part[0] == whole[0] || part[1] == whole[1] {
		t.Errorf("a partial run hashes like the whole one: %v %v", part, whole)
	}
}

// TestSample: --sample sends and scores only the tests it picks, while the
// self-check and the archive hashes still cover every test.
func TestSample(t *testing.T) {
	// The pick depends on the name alone, so it is the same in every run.
	n := 0
	for i := range 2000 {
		name := fmt.Sprintf("compiler/t%d", i)
		if sampled(name, 20) != sampled(name, 20) || !sampled(name, 1) {
			t.Fatal("unstable sample")
		}
		if sampled(name, 20) {
			n++
		}
	}
	if n < 60 || n > 140 {
		t.Errorf("%d of 2000 sampled at 1 in 20", n)
	}
	run := func(sample int) (*RunSummary, *SelfCheck, score.Summary) {
		sum := &RunSummary{Statuses: map[string]int{}}
		sink := &runSink{self: newSelfScorer(nil), ans: &baselinesAnswerer{dir: t.TempDir()}, ad: &adapter.Adapter{},
			sum: sum, sample: sample, sc: score.New(normalise.Normalise, normalise.Version)}
		sink.sc.S.ByLanguage = &score.LanguageCounts{}
		sink.sc.S.BySuite = map[string]score.Counts{"compiler": {}, "conformance": {}}
		if _, err := reference.BuildSuite("compiler", "testdata/fixture/baselines", "testdata/fixture", &reference.Outputs{Answers: sink, Inputs: sink}, ""); err != nil {
			t.Fatal(err)
		}
		if err := sink.flush(score.StatusCrash); err != nil {
			t.Fatal(err)
		}
		return sum, sink.self.result(), sink.sc.S
	}
	whole, wholeSelf, wholeScore := run(1)
	part, partSelf, partScore := run(2)
	want := 0
	for _, v := range []string{"errs", "multi", "simple"} {
		if sampled("compiler/"+v, 2) {
			want++
		}
	}
	if want == 0 || want == whole.Tests {
		t.Fatalf("the fixture sample keeps %d of %d tests", want, whole.Tests)
	}
	if part.Tests != want || partScore.All.N >= wholeScore.All.N {
		t.Errorf("sampled %d tests (want %d), N %d of %d", part.Tests, want, partScore.All.N, wholeScore.All.N)
	}
	if partScore.ByLanguage.TS != partScore.All || wholeScore.ByLanguage.TS != wholeScore.All {
		t.Errorf("language totals differ from overall totals for TS-only sample or full run")
	}
	for _, summary := range []score.Summary{partScore, wholeScore} {
		want := map[string]score.Counts{"compiler": summary.All, "conformance": {}}
		if !maps.Equal(summary.BySuite, want) {
			t.Errorf("by_suite = %+v, want %+v", summary.BySuite, want)
		}
	}
	if partSelf.Summary.All.N != wholeSelf.Summary.All.N {
		t.Errorf("self-check N %d, whole %d", partSelf.Summary.All.N, wholeSelf.Summary.All.N)
	}
}
