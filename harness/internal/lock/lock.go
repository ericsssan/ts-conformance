// Package lock reads corpus.lock (DESIGN.md 2.5).
//
// The file uses a small subset of TOML: comments, `key = "string"` and
// `key = ["a", "b"]`. Anything else is an error, so the lock cannot silently
// carry values this reader does not understand.
package lock

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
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
	l := &Lock{}
	seen := map[string]bool{}
	for i, raw := range strings.Split(src, "\n") {
		line := strings.TrimSpace(stripComment(raw))
		if line == "" {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("corpus.lock:%d: expected key = value", i+1)
		}
		key, val = strings.TrimSpace(key), strings.TrimSpace(val)
		if seen[key] {
			return nil, fmt.Errorf("corpus.lock:%d: duplicate key %q", i+1, key)
		}
		seen[key] = true
		var err error
		switch key {
		case "suites":
			l.Suites, err = parseArray(val)
		case "typescript_tag", "typescript_commit", "layout", "submodule_commit", "inputs_sha256", "answers_sha256":
			var s string
			s, err = strconv.Unquote(val)
			if err == nil && !strings.HasPrefix(val, `"`) {
				err = fmt.Errorf("expected a double-quoted string")
			}
			switch key {
			case "typescript_tag":
				l.Tag = s
			case "typescript_commit":
				l.Commit = s
			case "layout":
				l.Layout = s
			case "submodule_commit":
				l.SubmoduleCommit = s
			case "inputs_sha256":
				l.InputsSHA256 = s
			case "answers_sha256":
				l.AnswersSHA256 = s
			}
		default:
			return nil, fmt.Errorf("corpus.lock:%d: unknown key %q", i+1, key)
		}
		if err != nil {
			return nil, fmt.Errorf("corpus.lock:%d: %s: %v", i+1, key, err)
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
	for k, v := range map[string]string{"inputs_sha256": l.InputsSHA256, "answers_sha256": l.AnswersSHA256} {
		if v != "" && !hex64.MatchString(v) {
			return fmt.Errorf("corpus.lock: %s must be empty or 64 lowercase hex digits", k)
		}
	}
	return nil
}

func stripComment(s string) string {
	inStr := false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			if inStr {
				i++
			}
		case '"':
			inStr = !inStr
		case '#':
			if !inStr {
				return s[:i]
			}
		}
	}
	return s
}

func parseArray(v string) ([]string, error) {
	if !strings.HasPrefix(v, "[") || !strings.HasSuffix(v, "]") {
		return nil, fmt.Errorf("expected an array")
	}
	inner := strings.TrimSpace(v[1 : len(v)-1])
	var out []string
	if inner == "" {
		return out, nil
	}
	for _, p := range strings.Split(inner, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		s, err := strconv.Unquote(p)
		if err != nil || !strings.HasPrefix(p, `"`) {
			return nil, fmt.Errorf("bad array element %s", p)
		}
		out = append(out, s)
	}
	return out, nil
}
