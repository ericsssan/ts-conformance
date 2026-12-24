package main

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ericsssan/ts-conformance/harness/internal/corpus"
	"github.com/ericsssan/ts-conformance/harness/internal/lock"
	"github.com/ericsssan/ts-conformance/harness/internal/reference"
)

var update = flag.Bool("update", false, "rewrite golden files")

// lim are fixture limits; the real ones are in corpus.lock.
var lim = lock.SelfCheckLimits{MaxUnanchored: 10, MaxMisaligned: 0}

// TestFixtureCorpus builds the reference for a tiny corpus, compares counts
// and records with golden files, and runs the self-check pass logic on it.
func TestFixtureCorpus(t *testing.T) {
	out := t.TempDir()
	ss := newSelfScorer(reference.DirSink(out))
	c, err := reference.BuildSuite("compiler", "testdata/fixture/baselines", "testdata/fixture", &reference.Outputs{Answers: ss, Inputs: reference.DirSink(out)}, "")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.MarshalIndent(c, "", "  ")
	var recs []string
	for _, n := range []string{"errs", "multi", "simple"} {
		b, err := os.ReadFile(filepath.Join(out, "types", "compiler", n+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		recs = append(recs, string(b))
	}
	golden(t, "testdata/fixture/counts.golden.json", string(got)+"\n")
	golden(t, "testdata/fixture/records.golden.txt", strings.Join(recs, ""))
	var inputs []string
	for _, n := range []string{"errs", "multi", "simple"} {
		for _, f := range []string{"tests/compiler/" + n + ".json", "queries/compiler/" + n + ".jsonl"} {
			b, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(f)))
			if err != nil {
				t.Fatal(err)
			}
			inputs = append(inputs, "== "+f+"\n"+string(b))
		}
	}
	golden(t, "testdata/fixture/inputs.golden.txt", strings.Join(inputs, ""))

	res := ss.result()
	if f := selfCheckFailures(res.Summary, c, lim, false); len(f) != 0 {
		t.Errorf("fixture fails self-check: %v", f)
	}
	// Each limit trips on its own.
	for name, mut := range map[string]func(*reference.SuiteCounts){
		"missing test file": func(c *reference.SuiteCounts) { c.MissingTestFile = 1 },
		"unanchored limit":  func(c *reference.SuiteCounts) { c.Unanchored = lim.MaxUnanchored + 1 },
		"misaligned limit":  func(c *reference.SuiteCounts) { c.MisalignedSections = lim.MaxMisaligned + 1 },
		"variant mismatch":  func(c *reference.SuiteCounts) { c.VariantMismatch = 1 },
	} {
		cc := *c
		mut(&cc)
		if f := selfCheckFailures(res.Summary, &cc, lim, false); len(f) == 0 {
			t.Errorf("%s: passed", name)
		}
	}
}

// TestSelfCheckAllUnanchored is the nothing-checked case end to end: with no
// test files every entry is unanchored and the self-check must fail.
func TestSelfCheckAllUnanchored(t *testing.T) {
	ss := newSelfScorer(nil)
	c, err := reference.BuildSuite("compiler", "testdata/fixture/baselines", t.TempDir(), &reference.Outputs{Answers: ss}, "")
	if err != nil {
		t.Fatal(err)
	}
	if c.Unanchored != c.Entries || c.Entries == 0 {
		t.Fatalf("counts %+v", c)
	}
	if f := selfCheckFailures(ss.result().Summary, c, lim, true); len(f) == 0 {
		t.Error("all-unanchored corpus passed")
	}
}

func golden(t *testing.T, path, got string) {
	t.Helper()
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s differs (run with -update)\n got:\n%s", path, got)
	}
}

// With no suites nothing is applied, so every listed span is unapplied.
func TestBuildRejectsUnappliedSpanCorrections(t *testing.T) {
	l, err := lock.Load("../../../corpus.lock")
	if err != nil {
		t.Fatal(err)
	}
	l.Suites = nil
	c := &common{lock: l}
	if _, err := build(c, &corpus.Corpus{}, &reference.Outputs{}); err == nil || !strings.Contains(err.Error(), "match no record") {
		t.Fatalf("full build: %v", err)
	}
	c.filter = "a.types"
	if _, err := build(c, &corpus.Corpus{}, &reference.Outputs{}); err != nil {
		t.Fatalf("filtered build: %v", err)
	}
}
