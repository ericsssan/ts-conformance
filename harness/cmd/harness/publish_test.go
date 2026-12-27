package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ericsssan/ts-conformance/harness/internal/normalise"
	"github.com/ericsssan/ts-conformance/harness/internal/score"
)

// TestPublishCheckWritten checks a summary as `harness run` writes it.
func TestPublishCheckWritten(t *testing.T) {
	sc := score.New(normalise.Normalise, normalise.Version)
	p := filepath.Join(t.TempDir(), "summary.json")
	s := &RunSummary{Sandbox: "docker", ImagePin: "digest", Summary: sc.S, Statuses: map[string]int{"ok": 1}}
	if err := writeJSON(p, s); err != nil {
		t.Fatal(err)
	}
	if err := cmdPublishCheck([]string{p}); err != nil {
		t.Fatal(err)
	}
}

func TestPublishCheck(t *testing.T) {
	const good = `{"checker":"x","sandbox":"docker","debug_only":false,"image_pin":"digest"}`
	for name, tc := range map[string]struct {
		json string
		ok   bool
	}{
		"good":          {good, true},
		"debug_only":    {`{"sandbox":"docker","debug_only":true,"image_pin":"digest"}`, false},
		"unpinned":      {`{"sandbox":"docker","debug_only":false,"image_pin":"unpinned"}`, false},
		"no image_pin":  {`{"sandbox":"docker","debug_only":false}`, false},
		"local":         {`{"sandbox":"local","debug_only":false,"image_pin":"digest"}`, false},
		"partial":       {`{"sandbox":"podman","image_pin":"digest","partial":true}`, false},
		"aborted":       {`{"sandbox":"podman","image_pin":"digest","aborted":"x"}`, false},
		"unknown field": {`{"sandbox":"docker","image_pin":"digest","debugOnly":true}`, false},
		"trailing data": {good + good, false},
		"empty":         {`{}`, false},
	} {
		p := filepath.Join(t.TempDir(), "summary.json")
		if err := os.WriteFile(p, []byte(tc.json), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := cmdPublishCheck([]string{p}); (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
	if cmdPublishCheck(nil) == nil {
		t.Error("no files accepted")
	}
}
