package workflow

import (
	"flag"
	"os"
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
