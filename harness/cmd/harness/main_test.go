package main

import (
	"encoding/json"
	"errors"
	"flag"
	"io/fs"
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

func TestCheckSpanList(t *testing.T) {
	l, err := lock.Load("../../../corpus.lock")
	if err != nil {
		t.Fatal(err)
	}
	all := reference.UnappliedSpanCorrections(l.Commit, nil)
	if err := checkSpanList(l.Commit, all); err != nil {
		t.Errorf("all applied: %v", err)
	}
	// A single unmatched line is enough to fail.
	if err := checkSpanList(l.Commit, all[1:]); err == nil || !strings.Contains(err.Error(), "1 listed") || !strings.Contains(err.Error(), all[0]) {
		t.Errorf("one unapplied: %v", err)
	}
}

// The fixture corpus matches no listed span, so a full build writes its files
// and then fails; a filtered one skips that check.
func TestFailedRunRemovesOutput(t *testing.T) {
	l, err := lock.Load("../../../corpus.lock")
	if err != nil {
		t.Fatal(err)
	}
	l.Suites, l.Layout = []string{"compiler"}, lock.LayoutPromoted
	co := &corpus.Corpus{Lock: l, MainDir: t.TempDir(), TestsDir: t.TempDir()}
	p := co.SuitePaths("compiler")
	for from, to := range map[string]string{"testdata/fixture/baselines": p.BaselineDir, "testdata/fixture": p.TestsRoot} {
		if err := os.CopyFS(to, os.DirFS(from)); err != nil {
			t.Fatal(err)
		}
	}
	for name, run := range map[string]func(*common, *corpus.Corpus) error{"reference": writeReference, "selfcheck": selfcheck} {
		for _, exists := range []bool{false, true} {
			dir := filepath.Join(t.TempDir(), "out")
			if exists {
				if err := os.Mkdir(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			c := &common{lock: l, out: dir}
			wrote := false
			err := writeOutput(dir, false, func(resolved string) error {
				c.out = resolved
				err := run(c, co)
				ents, _ := os.ReadDir(dir)
				wrote = len(ents) > 0
				return err
			})
			if err == nil || !strings.Contains(err.Error(), "match no record") || !wrote {
				t.Fatalf("%s: wrote %v, error %v", name, wrote, err)
			}
			ents, err := os.ReadDir(dir)
			if exists && (err != nil || len(ents) != 0) {
				t.Errorf("%s: existing directory: %d entries left, %v", name, len(ents), err)
			}
			if !exists && !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%s: created directory is still there: %v", name, err)
			}
		}
	}
}

func TestWriteOutput(t *testing.T) {
	failed := errors.New("failed")
	// writeThenFail writes one of each thing a run writes.
	writeThenFail := func(dir string) error {
		d := reference.DirSink(dir)
		for _, name := range []string{"types/s/a", "tests/s/a", "queries/s/a", "counts.json"} {
			if err := d.Put(name, []byte("x")); err != nil {
				return err
			}
		}
		return failed
	}
	names := func(dir string) string {
		ents, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		var n []string
		for _, e := range ents {
			n = append(n, e.Name())
		}
		return strings.Join(n, " ")
	}

	// A failed run removes a directory it created, and empties one that was
	// there; a partial run keeps its files.
	created := filepath.Join(t.TempDir(), "no", "parent")
	if err := writeOutput(created, false, writeThenFail); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	if _, err := os.Lstat(created); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("created directory: %v", err)
	}
	existing := t.TempDir()
	if err := writeOutput(existing, false, writeThenFail); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	if got := names(existing); got != "" {
		t.Errorf("existing directory: left %q", got)
	}
	partial := filepath.Join(t.TempDir(), "partial")
	if err := writeOutput(partial, true, writeThenFail); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	if got := names(partial); got != "counts.json queries tests types" {
		t.Errorf("partial run: left %q", got)
	}

	// What was there before is never touched: a directory that is not
	// empty, a file, or a link to nothing.
	file := filepath.Join(partial, "counts.json")
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(filepath.Join(partial, "none"), link); err != nil {
		t.Fatal(err)
	}
	// Nor through a path that can only be listed once cleaned.
	paths := []string{partial, file, link}
	for _, child := range []string{"types", "tests", "queries", "nothere"} {
		paths = append(paths, partial+"/"+child+"/..")
	}
	paths = append(paths, partial+"/nothere/deeper/../..")
	for _, path := range paths {
		err := writeOutput(path, false, func(string) error {
			t.Errorf("%s: ran", path)
			return failed
		})
		if err == nil {
			t.Errorf("%s: no error", path)
		}
		if got := names(partial); got != "counts.json queries tests types" {
			t.Fatalf("%s: left %q", path, got)
		}
	}
	if _, err := os.Lstat(link); err != nil {
		t.Error(err)
	}

	// A file someone else adds during the run survives its failure, and so
	// does the directory holding it.
	shared := filepath.Join(t.TempDir(), "shared")
	err := writeOutput(shared, false, func(dir string) error {
		if err := os.WriteFile(filepath.Join(dir, "other"), []byte("x"), 0o644); err != nil {
			return err
		}
		return writeThenFail(dir)
	})
	if !errors.Is(err, failed) {
		t.Fatal(err)
	}
	if got := names(shared); got != "other" {
		t.Errorf("shared directory: left %q", got)
	}

	// A second run cannot take the directory, before or after the first has
	// written to it, and so cannot remove its output.
	claimed := t.TempDir()
	second := func() {
		err := writeOutput(claimed, false, func(dir string) error {
			t.Error("second run ran")
			return writeThenFail(dir)
		})
		if err == nil || !strings.Contains(err.Error(), claimName) {
			t.Errorf("second run: want claim diagnostic, got %v", err)
		}
	}
	err = writeOutput(claimed, false, func(dir string) error {
		second()
		if err := writeThenFail(dir); !errors.Is(err, failed) {
			return err
		}
		second()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := writeOutput(claimed, false, func(string) error {
		t.Error("run started in a nonempty directory")
		return nil
	}); err == nil || !strings.Contains(err.Error(), "is not empty") {
		t.Errorf("completed directory: want nonempty diagnostic, got %v", err)
	}
	if got := names(claimed); got != "counts.json queries tests types" {
		t.Errorf("first run: left %q", got)
	}

	// A link repointed during the run: the output goes to, and is removed
	// from, where it pointed at the start.
	first, other := t.TempDir(), t.TempDir()
	if err := reference.DirSink(other).Put("types/keep", []byte("x")); err != nil {
		t.Fatal(err)
	}
	moving := filepath.Join(t.TempDir(), "moving")
	if err := os.Symlink(first, moving); err != nil {
		t.Fatal(err)
	}
	err = writeOutput(moving, false, func(dir string) error {
		if err := os.Remove(moving); err != nil {
			return err
		}
		if err := os.Symlink(other, moving); err != nil {
			return err
		}
		return writeThenFail(dir)
	})
	if !errors.Is(err, failed) {
		t.Fatal(err)
	}
	if got := names(first); got != "" {
		t.Errorf("first target: left %q", got)
	}
	if got := names(other); got != "types" {
		t.Errorf("new target: left %q", got)
	}
	if _, err := os.Stat(filepath.Join(other, "types", "keep")); err != nil {
		t.Error(err)
	}
}

func TestClaimableOutputDirDoesNotWrite(t *testing.T) {
	parent := t.TempDir()
	want := filepath.Join(parent, "out")
	got, err := claimableOutputDir(parent + "/missing/../out")
	if err != nil || got != want {
		t.Fatalf("output directory = %q, %v; want %q", got, err, want)
	}
	if entries, err := os.ReadDir(parent); err != nil || len(entries) != 0 {
		t.Fatalf("validation changed the fixture: %v, %v", entries, err)
	}
}

func TestOutputClaimExclusiveAndOwned(t *testing.T) {
	dir := t.TempDir()
	claim, err := createOutputClaim(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = claim.Close() })
	if second, err := createOutputClaim(dir); err == nil {
		second.Close()
		t.Fatal("a second claim was opened")
	} else if !strings.Contains(err.Error(), claimName) {
		t.Fatalf("second claim: %v", err)
	}
	if err := os.Rename(claim.Name(), filepath.Join(dir, "original")); err != nil {
		t.Fatal(err)
	}
	const replacement = "replacement"
	if err := os.WriteFile(claim.Name(), []byte(replacement), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := releaseOutputClaim(claim); err == nil || !strings.Contains(err.Error(), "changed during the run") {
		t.Fatalf("release of replaced claim: %v", err)
	}
	if got, err := os.ReadFile(claim.Name()); err != nil || string(got) != replacement {
		t.Fatalf("replacement claim: %q, %v", got, err)
	}
}

func TestOutputClaimCompanion(t *testing.T) {
	dir := t.TempDir()
	companion := filepath.Join(dir, claimCompanion)
	const content = "AppleDouble"
	if err := os.WriteFile(companion, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	var ran bool
	if err := writeOutput(dir, false, func(string) error {
		ran = true
		return nil
	}); err != nil || !ran {
		t.Fatalf("companion-only directory: ran %v, error %v", ran, err)
	}
	if _, err := os.Lstat(filepath.Join(dir, claimName)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("owned claim after release: %v", err)
	}
	if got, err := os.ReadFile(companion); err != nil || string(got) != content {
		t.Fatalf("companion after release: %q, %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "._other"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := claimableOutputDir(dir); err == nil || !strings.Contains(err.Error(), "is not empty") {
		t.Fatalf("unrelated companion: %v", err)
	}
}
