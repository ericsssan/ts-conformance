package lock

import (
	"strings"
	"testing"
)

const sha = "0123456789abcdef0123456789abcdef01234567"

func TestParseRepoLock(t *testing.T) {
	l, err := Load("../../../corpus.lock")
	if err != nil {
		t.Fatal(err)
	}
	if l.Layout != LayoutSubmodule || len(l.Suites) != 2 {
		t.Fatalf("unexpected lock %+v", l)
	}
}

func TestParseLayouts(t *testing.T) {
	ok := []string{
		`typescript_tag = "v7.1-rc"
typescript_commit = "` + sha + `" # comment
layout = "promoted"
suites = ["compiler", "conformance"]`,
		`typescript_tag = "v7.0.2"
typescript_commit = "` + sha + `"
layout = "submodule"
submodule_commit = "` + sha + `"
suites = ["compiler"]
inputs_sha256 = ""`,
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
	}
	for name, s := range bad {
		if _, err := Parse(s); err == nil {
			t.Errorf("%s: expected error", name)
		} else if !strings.Contains(err.Error(), "corpus.lock") {
			t.Errorf("%s: error %v lacks context", name, err)
		}
	}
}
