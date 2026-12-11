// Package minitoml reads the small subset of TOML the harness's own files
// use: comments, `key = "string"`, `key = 123` and `key = ["a", "b"]`, one
// per line, no tables. Anything else is an error, so a file cannot silently
// carry values a reader does not understand.
package minitoml

import (
	"fmt"
	"strconv"
	"strings"
)

// Kind of a value.
type Kind int

const (
	String Kind = iota
	Int
	Array
)

// Value is one parsed value.
type Value struct {
	Kind Kind
	Str  string
	Int  int64
	Arr  []string
	Line int
}

// Parse returns the keys of src. name prefixes error messages. Duplicate
// keys are an error.
func Parse(name, src string) (map[string]Value, error) {
	out := map[string]Value{}
	for i, raw := range strings.Split(src, "\n") {
		line := strings.TrimSpace(stripComment(raw))
		if line == "" {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("%s:%d: expected key = value", name, i+1)
		}
		key, val = strings.TrimSpace(key), strings.TrimSpace(val)
		if _, dup := out[key]; dup {
			return nil, fmt.Errorf("%s:%d: duplicate key %q", name, i+1, key)
		}
		v, err := parseValue(val)
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %s: %v", name, i+1, key, err)
		}
		v.Line = i + 1
		out[key] = v
	}
	return out, nil
}

func parseValue(val string) (Value, error) {
	switch {
	case strings.HasPrefix(val, `"`):
		s, err := strconv.Unquote(val)
		if err != nil {
			return Value{}, fmt.Errorf("bad string %s", val)
		}
		return Value{Kind: String, Str: s}, nil
	case strings.HasPrefix(val, "["):
		a, err := parseArray(val)
		return Value{Kind: Array, Arr: a}, err
	default:
		n, err := strconv.ParseInt(strings.ReplaceAll(val, "_", ""), 10, 64)
		if err != nil || strings.HasPrefix(val, "_") || strings.HasSuffix(val, "_") {
			return Value{}, fmt.Errorf("expected a double-quoted string, an integer or an array")
		}
		return Value{Kind: Int, Int: n}, nil
	}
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
	if !strings.HasSuffix(v, "]") {
		return nil, fmt.Errorf("expected an array")
	}
	inner := strings.TrimSpace(v[1 : len(v)-1])
	out := []string{}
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
