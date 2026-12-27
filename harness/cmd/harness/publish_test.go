package main

import (
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ericsssan/ts-conformance/harness/internal/normalise"
	"github.com/ericsssan/ts-conformance/harness/internal/score"
)

// TestPublishCheckWritten checks a summary as `harness run` writes it.
func TestPublishCheckWritten(t *testing.T) {
	sc := score.New(normalise.Normalise, normalise.Version)
	p := filepath.Join(t.TempDir(), "summary.json")
	s := &RunSummary{Sandbox: "docker", ImagePin: "digest", SelfCheckPassed: true, Summary: sc.S, Statuses: map[string]int{"ok": 1}}
	if err := writeJSON(p, s); err != nil {
		t.Fatal(err)
	}
	if err := cmdPublishCheck([]string{p}); err != nil {
		t.Fatal(err)
	}
}

// TestPublishCheckSelfCheck: a run that fails the harness self-check still
// writes its summary, which publish-check refuses.
func TestPublishCheckSelfCheck(t *testing.T) {
	for _, fails := range [][]string{nil, {"x"}} {
		out := t.TempDir()
		sc := score.New(normalise.Normalise, normalise.Version)
		sum := &RunSummary{Sandbox: "docker", ImagePin: "digest", Summary: sc.S, Statuses: map[string]int{}}
		err := writeRun(out, sum, newSelfScorer(nil).result(), &Counts{}, fails)
		if (err == nil) != (fails == nil) {
			t.Errorf("run %v: %v", fails, err)
		}
		if err := cmdPublishCheck([]string{filepath.Join(out, "summary.json")}); (err == nil) != (fails == nil) {
			t.Errorf("publish-check %v: %v", fails, err)
		}
	}
}

func TestPublishCheck(t *testing.T) {
	fields := map[string]string{"sandbox": `"docker"`, "image_pin": `"digest"`, "debug_only": "false",
		"partial": "false", "aborted": `""`, "selfcheck_passed": "true"}
	// with returns the good summary with field k set to v, or left out.
	with := func(k, v string) string {
		m := maps.Clone(fields)
		if m[k] = v; v == "" {
			delete(m, k)
		}
		var f []string
		for k, v := range m {
			f = append(f, strconv.Quote(k)+":"+v)
		}
		return "{" + strings.Join(f, ",") + "}"
	}
	good := with("checker", `"x"`)
	cases := map[string]string{
		"debug_only":       with("debug_only", "true"),
		"unpinned":         with("image_pin", `"unpinned"`),
		"local":            with("sandbox", `"local"`),
		"partial":          with("partial", "true"),
		"aborted":          with("aborted", `"x"`),
		"failed selfcheck": with("selfcheck_passed", "false"),
		"unknown field":    with("debugOnly", "true"),
		"trailing data":    good + good,
		"empty":            `{}`,
	}
	for k := range fields {
		cases["no "+k] = with(k, "")
		cases["null "+k] = with(k, "null")
	}
	cases["good"] = good
	for name, js := range cases {
		p := filepath.Join(t.TempDir(), "summary.json")
		if err := os.WriteFile(p, []byte(js), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := cmdPublishCheck([]string{p}); (err == nil) != (name == "good") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if cmdPublishCheck(nil) == nil {
		t.Error("no files accepted")
	}
}
