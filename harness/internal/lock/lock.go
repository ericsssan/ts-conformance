// Package lock reads corpus.lock (DESIGN.md 2.5).
//
// The file uses the TOML subset of package minitoml; unknown keys are an
// error, so the lock cannot silently carry values this reader does not
// understand.
package lock

import (
	"fmt"
	"os"
	"regexp"

	"github.com/ericsssan/ts-conformance/harness/internal/minitoml"
)

// Layouts of the TypeScript repository (CHECKERS.md, "Layout by version").
const (
	LayoutSubmodule = "submodule" // v7.0.x
	LayoutPromoted  = "promoted"  // v7.1 and later
)

type Lock struct {
	Tag             string
	Commit          string
	Layout          string
	SubmoduleCommit string
	Suites          []string
	InputsSHA256    string
	AnswersSHA256   string
	// SelfCheck holds the tier 1 self-check limits, which are measured on
	// one pin. Commit must equal typescript_commit, so moving the pin
	// without revisiting the limits fails to load.
	SelfCheck SelfCheckLimits
}

// SelfCheckLimits bound the reference counts the self-check accepts.
type SelfCheckLimits struct {
	Commit        string
	MaxUnanchored int
	MaxMisaligned int
	// MaxDeclined bounds the queries the tsgo self-check through the
	// protocol may leave unanswered (DESIGN.md 4.4).
	MaxDeclined int
}

var (
	hex40   = regexp.MustCompile(`^[0-9a-f]{40}$`)
	hex64   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	tagRe   = regexp.MustCompile(`^v7\.[0-9]+(\.[0-9]+|-beta|-rc)?$`)
	suiteRe = regexp.MustCompile(`^[a-z]+$`)
)

func Load(path string) (*Lock, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(string(b))
}

func Parse(src string) (*Lock, error) {
	kv, err := minitoml.Parse("corpus.lock", src)
	if err != nil {
		return nil, err
	}
	l := &Lock{}
	strs := map[string]*string{
		"typescript_tag": &l.Tag, "typescript_commit": &l.Commit, "layout": &l.Layout,
		"submodule_commit": &l.SubmoduleCommit, "inputs_sha256": &l.InputsSHA256,
		"answers_sha256": &l.AnswersSHA256, "selfcheck_commit": &l.SelfCheck.Commit,
	}
	ints := map[string]*int{
		"selfcheck_max_unanchored": &l.SelfCheck.MaxUnanchored,
		"selfcheck_max_misaligned": &l.SelfCheck.MaxMisaligned,
		"selfcheck_max_declined":   &l.SelfCheck.MaxDeclined,
	}
	for key, v := range kv {
		bad := func(want string) error {
			return fmt.Errorf("corpus.lock:%d: %s: expected %s", v.Line, key, want)
		}
		if p, ok := strs[key]; ok {
			if v.Kind != minitoml.String {
				return nil, bad("a double-quoted string")
			}
			*p = v.Str
		} else if p, ok := ints[key]; ok {
			if v.Kind != minitoml.Int || v.Int < 0 || v.Int > 1<<30 {
				return nil, bad("a non-negative integer")
			}
			*p = int(v.Int)
		} else if key == "suites" {
			if v.Kind != minitoml.Array {
				return nil, bad("an array")
			}
			l.Suites = v.Arr
		} else {
			return nil, fmt.Errorf("corpus.lock:%d: unknown key %q", v.Line, key)
		}
	}
	for _, k := range []string{"selfcheck_commit", "selfcheck_max_unanchored", "selfcheck_max_misaligned", "selfcheck_max_declined"} {
		if _, ok := kv[k]; !ok {
			return nil, fmt.Errorf("corpus.lock: %s is required", k)
		}
	}
	return l, l.validate()
}

func (l *Lock) validate() error {
	if !tagRe.MatchString(l.Tag) {
		return fmt.Errorf("corpus.lock: typescript_tag %q is not a TypeScript 7 release tag", l.Tag)
	}
	if !hex40.MatchString(l.Commit) {
		return fmt.Errorf("corpus.lock: typescript_commit must be 40 lowercase hex digits")
	}
	switch l.Layout {
	case LayoutSubmodule:
		if !hex40.MatchString(l.SubmoduleCommit) {
			return fmt.Errorf("corpus.lock: layout %q needs submodule_commit (40 hex)", l.Layout)
		}
	case LayoutPromoted:
		if l.SubmoduleCommit != "" {
			return fmt.Errorf("corpus.lock: submodule_commit is only valid with layout %q", LayoutSubmodule)
		}
	default:
		return fmt.Errorf("corpus.lock: layout must be %q or %q", LayoutSubmodule, LayoutPromoted)
	}
	if len(l.Suites) == 0 {
		return fmt.Errorf("corpus.lock: suites is empty")
	}
	for _, s := range l.Suites {
		if !suiteRe.MatchString(s) {
			return fmt.Errorf("corpus.lock: bad suite name %q", s)
		}
	}
	if l.SelfCheck.Commit != l.Commit {
		return fmt.Errorf("corpus.lock: selfcheck_commit %q is not typescript_commit: the self-check limits were measured on another pin; re-measure them and update all four selfcheck_ keys", l.SelfCheck.Commit)
	}
	for k, v := range map[string]string{"inputs_sha256": l.InputsSHA256, "answers_sha256": l.AnswersSHA256} {
		if v != "" && !hex64.MatchString(v) {
			return fmt.Errorf("corpus.lock: %s must be empty or 64 lowercase hex digits", k)
		}
	}
	return nil
}
