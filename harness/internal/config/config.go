// Package config reads harness.toml, the harness-wide limits and checker
// ref policy (DESIGN.md 3.1, 3.2). Every key is required and checked against
// a sane range, so a typo cannot quietly loosen a limit.
package config

import (
	"fmt"
	"os"
	"sort"

	"github.com/ericsssan/ts-conformance/harness/internal/minitoml"
)

// Ref policies.
const (
	RefLatestRelease     = "latest-release"
	RefDefaultBranchHead = "default-branch-head"
)

// Limits apply per test variant.
type Limits struct {
	TimeoutSeconds  int64
	MemoryBytes     int64
	DiskBytes       int64
	StdoutBytes     int64
	StdoutLineBytes int64
	StderrBytes     int64
	Pids            int64
	// MaxConsecutiveFailures stops a run after this many tests in a row
	// end with the adapter killed (issue #13).
	MaxConsecutiveFailures int64
}

type Config struct {
	Limits            Limits
	MaxWorkers        int64
	RefPolicy         string
	RefPolicyFallback string
}

const (
	kib = 1 << 10
	mib = 1 << 20
	gib = 1 << 30
)

type intKey struct {
	p        func(*Config) *int64
	min, max int64
}

var intKeys = map[string]intKey{
	"timeout_seconds":          {func(c *Config) *int64 { return &c.Limits.TimeoutSeconds }, 1, 600},
	"memory_bytes":             {func(c *Config) *int64 { return &c.Limits.MemoryBytes }, 64 * mib, 64 * gib},
	"disk_bytes":               {func(c *Config) *int64 { return &c.Limits.DiskBytes }, 1 * mib, 64 * gib},
	"stdout_bytes":             {func(c *Config) *int64 { return &c.Limits.StdoutBytes }, 1 * kib, 4 * gib},
	"stdout_line_bytes":        {func(c *Config) *int64 { return &c.Limits.StdoutLineBytes }, 1 * kib, 1 * gib},
	"stderr_bytes":             {func(c *Config) *int64 { return &c.Limits.StderrBytes }, 0, 1 * gib},
	"pids":                     {func(c *Config) *int64 { return &c.Limits.Pids }, 1, 1 << 16},
	"max_consecutive_failures": {func(c *Config) *int64 { return &c.Limits.MaxConsecutiveFailures }, 1, 1 << 20},
	"max_workers":              {func(c *Config) *int64 { return &c.MaxWorkers }, 1, 4},
}

var strKeys = map[string]struct {
	p       func(*Config) *string
	allowed []string
}{
	"ref_policy":          {func(c *Config) *string { return &c.RefPolicy }, []string{RefLatestRelease, RefDefaultBranchHead}},
	"ref_policy_fallback": {func(c *Config) *string { return &c.RefPolicyFallback }, []string{RefDefaultBranchHead}},
}

func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(string(b))
}

func Parse(src string) (*Config, error) {
	kv, err := minitoml.Parse("harness.toml", src)
	if err != nil {
		return nil, err
	}
	c := &Config{}
	for key, v := range kv {
		if k, ok := intKeys[key]; ok {
			if v.Kind != minitoml.Int {
				return nil, fmt.Errorf("harness.toml:%d: %s: expected an integer", v.Line, key)
			}
			if v.Int < k.min || v.Int > k.max {
				return nil, fmt.Errorf("harness.toml:%d: %s = %d is outside %d..%d", v.Line, key, v.Int, k.min, k.max)
			}
			*k.p(c) = v.Int
		} else if k, ok := strKeys[key]; ok {
			if v.Kind != minitoml.String || !contains(k.allowed, v.Str) {
				return nil, fmt.Errorf("harness.toml:%d: %s must be one of %q", v.Line, key, k.allowed)
			}
			*k.p(c) = v.Str
		} else {
			return nil, fmt.Errorf("harness.toml:%d: unknown key %q", v.Line, key)
		}
	}
	var missing []string
	for k := range intKeys {
		if _, ok := kv[k]; !ok {
			missing = append(missing, k)
		}
	}
	for k := range strKeys {
		if _, ok := kv[k]; !ok {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return nil, fmt.Errorf("harness.toml: missing %v", missing)
	}
	if c.Limits.StdoutLineBytes > c.Limits.StdoutBytes {
		return nil, fmt.Errorf("harness.toml: stdout_line_bytes is larger than stdout_bytes")
	}
	if c.RefPolicy == c.RefPolicyFallback {
		return nil, fmt.Errorf("harness.toml: ref_policy_fallback repeats ref_policy")
	}
	return c, nil
}

func contains(a []string, s string) bool {
	for _, x := range a {
		if x == s {
			return true
		}
	}
	return false
}
