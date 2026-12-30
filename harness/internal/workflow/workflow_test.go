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

// Every checker job records the normaliser impact its page shows.
func TestNormaliserImpact(t *testing.T) {
	got, err := Render("../../../adapters")
	if err != nil {
		t.Fatal(err)
	}
	var runs int
	for _, step := range strings.Split(got, "\n      - ") {
		if !strings.Contains(step, `/harness" run `) {
			continue
		}
		runs++
		// The flag is on the arguments every run gets, not on a conditional one.
		_, args, _ := strings.Cut(step, "          set -- --adapter ")
		args, _, _ = strings.Cut(args, "\n          #")
		if !strings.Contains(args+"\n", " --normaliser-impact\n") {
			t.Errorf("a run without --normaliser-impact: %s", step)
		}
	}
	if runs == 0 {
		t.Fatal("no job runs the harness")
	}
}

// TestNoResults: every checker job runs with --no-test-log and drops the
// printed numbers, and nothing leaves a runner unless PUBLISH_SITE is "true".
func TestNoResults(t *testing.T) {
	got, err := Render("../../../adapters")
	if err != nil {
		t.Fatal(err)
	}
	runs := strings.Count(got, `harness" run "$@"`)
	if runs == 0 {
		t.Fatal("no job runs the harness")
	}
	for _, want := range []string{"--no-test-log ", `harness" run "$@" >/dev/null`} {
		if n := strings.Count(got, want); n != runs {
			t.Errorf("%q in %d of %d jobs", want, n, runs)
		}
	}
	for _, not := range []string{"GITHUB_STEP_SUMMARY", ": write", "pages", "pull_request_target", "secrets."} {
		if strings.Contains(got, not) {
			t.Errorf("the workflow has %q", not)
		}
	}
	var uploads int
	for _, step := range strings.Split(got, "\n      - ") {
		if !strings.Contains(step, "upload-artifact@") && !strings.Contains(step, "GITHUB_OUTPUT") {
			continue
		}
		uploads++
		var cond string
		for _, l := range strings.Split(step, "\n") {
			if c, ok := strings.CutPrefix(l, "        if: "); ok {
				cond = c
			}
		}
		// Each condition is a conjunction, so this term has to hold.
		if !strings.Contains(cond, "vars.PUBLISH_SITE == 'true'") || strings.Contains(cond, "||") {
			t.Errorf("not behind PUBLISH_SITE: %s", step)
		}
	}
	// A hash and an upload per checker, and the site.
	if uploads != 2*runs+1 {
		t.Errorf("%d gated steps for %d checkers", uploads, runs)
	}
}

// The site job waits for every checker job and expects a summary of each.
func TestSiteJob(t *testing.T) {
	got, err := Render("../../../adapters")
	if err != nil {
		t.Fatal(err)
	}
	_, job, ok := strings.Cut(got, "\n  site:\n")
	if !ok {
		t.Fatal("no site job")
	}
	for _, want := range []string{
		"needs: [ez-checker, ezno, tsgo, tsrs]\n",
		"!cancelled() && github.event_name != 'pull_request'",
		"SHA256_EZ_CHECKER: ${{ needs.ez-checker.outputs.summary_sha256 }}\n",
		`--sha256 "ez-checker=$SHA256_EZ_CHECKER" \` + "\n",
		"name: summary-ez-checker\n          path: ${{ runner.temp }}/results/ez-checker\n",
	} {
		if !strings.Contains(job, want) {
			t.Errorf("no %q", want)
		}
	}
}
