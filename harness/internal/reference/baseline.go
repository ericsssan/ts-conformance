// Package reference turns tsgo `.types` baselines into tier 1 reference
// records (DESIGN.md 2.2, 2.3).
//
// The baseline format is written by DoTypeAndSymbolBaseline in
// tsc/internal/testutil/tsbaseline/type_symbol_baseline.go at the pin:
//
//	//// [tests/cases/compiler/foo.ts] ////
//	<blank>
//	=== foo.ts ===
//	<source lines up to the line an entry's node starts on>
//	>text : type
//	...
//
// Source lines are the file's ECMAScript lines; the writer may insert one
// blank line before a chunk of source lines, and ends each section with one.
package reference

import (
	"fmt"
	"strings"
)

// Section is one `=== name ===` block of a baseline.
type Section struct {
	Name  string
	Lines []Line
}

// Line is one line of a section: source text, or an entry (`>` removed).
type Line struct {
	Entry bool
	Text  string
}

// Baseline is a parsed `.types` file.
type Baseline struct {
	Header   string // test path from the `//// [path] ////` line
	Sections []Section
}

// ParseBaseline splits a `.types` file into its header and sections. It does
// not decide which `>` lines are entries and which are source lines that
// happen to start with `>`; Align does that against the real source.
func ParseBaseline(text string) (*Baseline, error) {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	if len(lines) == 0 || !strings.HasPrefix(lines[0], "//// [") || !strings.HasSuffix(lines[0], "] ////") {
		return nil, fmt.Errorf("missing //// [path] //// header")
	}
	b := &Baseline{Header: strings.TrimSuffix(strings.TrimPrefix(lines[0], "//// ["), "] ////")}
	var cur *Section
	for _, l := range lines[1:] {
		if strings.HasPrefix(l, "=== ") && strings.HasSuffix(l, " ===") && len(l) >= 8 {
			b.Sections = append(b.Sections, Section{Name: l[4 : len(l)-4]})
			cur = &b.Sections[len(b.Sections)-1]
			continue
		}
		if cur == nil {
			if l != "" {
				return nil, fmt.Errorf("text before the first === section ===")
			}
			continue
		}
		if strings.HasPrefix(l, ">") {
			cur.Lines = append(cur.Lines, Line{Entry: true, Text: l[1:]})
		} else {
			cur.Lines = append(cur.Lines, Line{Text: l})
		}
	}
	return b, nil
}

// RawEntry is an entry with the source line its node starts on.
type RawEntry struct {
	Line int    // zero-based ECMAScript line in the file
	Raw  string // `text : type`, the `>` removed
}

// Align walks a section's lines against the file's ECMAScript lines and
// returns the entries with their line numbers. A `>` line that equals the
// next source line is taken as source. It fails if the section does not
// reproduce the source (wrong file, or text the baseline writer rewrote).
func Align(sec Section, codeLines []string) ([]RawEntry, error) {
	var out []RawEntry
	p := 0
	for i, l := range sec.Lines {
		raw := l.Text
		if l.Entry {
			raw = ">" + l.Text
		}
		switch {
		case p < len(codeLines) && raw == codeLines[p]:
			p++
		case l.Entry:
			if p == 0 {
				return nil, fmt.Errorf("line %d: entry before any source line", i)
			}
			out = append(out, RawEntry{Line: p - 1, Raw: l.Text})
		case raw == "":
			// Blank line inserted by the writer, or the section's last line.
		default:
			return nil, fmt.Errorf("line %d: source %q does not match file line %d", i, raw, p)
		}
	}
	if p != len(codeLines) {
		return nil, fmt.Errorf("section ends at file line %d of %d", p, len(codeLines))
	}
	return out, nil
}
