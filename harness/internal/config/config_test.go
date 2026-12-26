package config

import (
	"os"
	"strings"
	"testing"
)

func TestRepoConfig(t *testing.T) {
	c, err := Load("../../../harness.toml")
	if err != nil {
		t.Fatal(err)
	}
	// DESIGN.md 3.1 values.
	want := Limits{TimeoutSeconds: 30, MemoryBytes: 4 << 30, DiskBytes: 1 << 30,
		StdoutBytes: 64 << 20, StdoutLineBytes: 16 << 20, StderrBytes: 1 << 20, Pids: 512, MaxConsecutiveFailures: 50}
	if c.Limits != want || c.MaxWorkers != 4 || c.RefPolicy != RefLatestRelease || c.RefPolicyFallback != RefDefaultBranchHead {
		t.Fatalf("got %+v", c)
	}
}

func TestBad(t *testing.T) {
	b, err := os.ReadFile("../../../harness.toml")
	if err != nil {
		t.Fatal(err)
	}
	good := string(b)
	for name, edit := range map[string][2]string{
		"zero timeout":     {"timeout_seconds      = 30", "timeout_seconds = 0"},
		"string limit":     {"pids                 = 512", `pids = "512"`},
		"too many workers": {"max_workers          = 4", "max_workers = 8"},
		"unknown policy":   {`ref_policy           = "latest-release"`, `ref_policy = "main"`},
		"unknown key":      {"pids                 = 512", "pids = 512\nnetwork = 1"},
		"missing key":      {"pids                 = 512", ""},
		"line over total":  {"stdout_line_bytes    = 16_777_216", "stdout_line_bytes = 134217728"},
		"same fallback":    {`ref_policy           = "latest-release"`, `ref_policy = "default-branch-head"`},
	} {
		if !strings.Contains(good, edit[0]) {
			t.Fatalf("%s: %q not in harness.toml", name, edit[0])
		}
		if _, err := Parse(strings.Replace(good, edit[0], edit[1], 1)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
