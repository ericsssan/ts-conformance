package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/ericsssan/ts-conformance/harness/internal/adapter"
	"github.com/ericsssan/ts-conformance/harness/internal/config"
	"github.com/ericsssan/ts-conformance/harness/internal/normalise"
	"github.com/ericsssan/ts-conformance/harness/internal/reference"
	"github.com/ericsssan/ts-conformance/harness/internal/runner"
	"github.com/ericsssan/ts-conformance/harness/internal/score"
)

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
	sink.flush(score.StatusCrash, "")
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
