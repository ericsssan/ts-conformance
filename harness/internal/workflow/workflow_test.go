package workflow

import (
	"flag"
	"os"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite .github/workflows/weekly.yml")

// TestCommitted: the committed workflow is what the generator writes
// (DESIGN.md 5.2).
func TestCommitted(t *testing.T) {
	const committed = "../../../.github/workflows/weekly.yml"
	want, err := Render("../../../adapters")
	if err != nil {
		t.Fatal(err)
	}
	if *update {
		if err := os.WriteFile(committed, []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile(committed)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Error("weekly.yml differs from the generator's output; run go test ./harness/internal/workflow -update")
	}
}

// TestNoResults: every job runs with --no-test-log, drops the printed
// numbers and uploads nothing.
func TestNoResults(t *testing.T) {
	got, err := Render("../../../adapters")
	if err != nil {
		t.Fatal(err)
	}
	runs := strings.Count(got, `harness" run "$@"`)
	if runs == 0 {
		t.Fatal("no job runs the harness")
	}
	for _, want := range []string{"--no-test-log\n", `harness" run "$@" >/dev/null`} {
		if n := strings.Count(got, want); n != runs {
			t.Errorf("%q in %d of %d jobs", want, n, runs)
		}
	}
	for _, not := range []string{"upload-artifact", "GITHUB_STEP_SUMMARY"} {
		if strings.Contains(got, not) {
			t.Errorf("the workflow has %q", not)
		}
	}
}
