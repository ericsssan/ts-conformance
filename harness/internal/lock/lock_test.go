package lock

import (
	"strings"
	"testing"
)

const sha = "0123456789abcdef0123456789abcdef01234567"

const limits = "\nselfcheck_commit = \"" + sha + "\"\nselfcheck_max_unanchored = 1\nselfcheck_max_misaligned = 0\nselfcheck_max_declined = 0\n"

func TestParseRepoLock(t *testing.T) {
	l, err := Load("../../../corpus.lock")
	if err != nil {
		t.Fatal(err)
	}
	// The self-check limits are tied to the pin (validate checks
	// selfcheck_commit == typescript_commit).
	if l.Layout != LayoutSubmodule || len(l.Suites) != 2 || l.SelfCheck.Commit != l.Commit || l.SelfCheck.MaxUnanchored == 0 {
		t.Fatalf("unexpected lock %+v", l)
	}
}

func TestParseLayouts(t *testing.T) {
	ok := []string{
		`typescript_tag = "v7.1-rc"
typescript_commit = "` + sha + `" # comment
layout = "promoted"
suites = ["compiler", "conformance"]` + limits,
		`typescript_tag = "v7.0.2"
typescript_commit = "` + sha + `"
layout = "submodule"
submodule_commit = "` + sha + `"
suites = ["compiler"]
inputs_sha256 = ""` + limits,
	}
	for _, s := range ok {
		if _, err := Parse(s); err != nil {
			t.Errorf("Parse(%q): %v", s, err)
		}
	}
	bad := map[string]string{
		"branch":        `typescript_tag = "main"`,
		"no submodule":  `typescript_tag = "v7.0.2"` + "\n" + `typescript_commit = "` + sha + `"` + "\n" + `layout = "submodule"` + "\n" + `suites = ["compiler"]`,
		"unknown key":   `foo = "bar"`,
		"bare value":    `typescript_tag = v7.0.2`,
		"short commit":  `typescript_tag = "v7.0.2"` + "\n" + `typescript_commit = "abc"`,
		"bad layout":    `typescript_tag = "v7.0.2"` + "\n" + `typescript_commit = "` + sha + `"` + "\n" + `layout = "flat"` + "\n" + `suites = ["compiler"]`,
		"duplicate key": `layout = "promoted"` + "\n" + `layout = "promoted"`,
		"no limits":     `typescript_tag = "v7.1"` + "\n" + `typescript_commit = "` + sha + `"` + "\n" + `layout = "promoted"` + "\n" + `suites = ["compiler"]`,
		"limits for another pin": strings.Replace(`typescript_tag = "v7.1"`+"\n"+`typescript_commit = "`+sha+`"`+"\n"+`layout = "promoted"`+"\n"+`suites = ["compiler"]`+limits,
			`selfcheck_commit = "0`, `selfcheck_commit = "1`, 1),
		"negative limit": `typescript_tag = "v7.1"` + "\n" + `typescript_commit = "` + sha + `"` + "\n" + `layout = "promoted"` + "\n" + `suites = ["compiler"]` + strings.Replace(limits, "= 1", "= -1", 1),
		"string limit":   `selfcheck_max_misaligned = "3"`,
	}
	for name, s := range bad {
		if _, err := Parse(s); err == nil {
			t.Errorf("%s: expected error", name)
		} else if !strings.Contains(err.Error(), "corpus.lock") {
			t.Errorf("%s: error %v lacks context", name, err)
		}
	}
}
