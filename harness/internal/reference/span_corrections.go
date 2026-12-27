package reference

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"slices"
)

const spanCorrectionCommit = "1e4744d68260a7cb91b62b12edc3f6a2187faaf1"

// The verified dumper preserves trailing line breaks lost by flattening
// recovered JSX expressions. It also gives both repeated super entries
// the same span. The text baseline alone cannot recover those offsets.
var spanCorrections = map[string]spanCorrection{
	"compiler/parseJsxElementInUnaryExpressionNoCrash3#a.js#0":        {"!< {:>", Span{0, 6}, Span{0, 8}},
	"compiler/parseJsxElementInUnaryExpressionNoCrash3#a.js#1":        {"< {:>", Span{1, 6}, Span{1, 8}},
	"compiler/parseUnaryExpressionNoTypeAssertionInJsx1#index.js#3":   {"+ <number> x;", Span{28, 41}, Span{28, 42}},
	"compiler/parseUnaryExpressionNoTypeAssertionInJsx1#index.js#4":   {"<number> x;", Span{30, 41}, Span{30, 42}},
	"compiler/parseUnaryExpressionNoTypeAssertionInJsx2#index.js#3":   {"+ <> x;", Span{28, 35}, Span{28, 36}},
	"compiler/parseUnaryExpressionNoTypeAssertionInJsx2#index.js#4":   {"<> x;", Span{30, 35}, Span{30, 36}},
	"compiler/parseUnaryExpressionNoTypeAssertionInJsx4#index.tsx#3":  {"+ <number> x;const b = + <> x;const c = + <1234> x;", Span{29, 82}, Span{29, 83}},
	"compiler/parseUnaryExpressionNoTypeAssertionInJsx4#index.tsx#4":  {"<number> x;const b = + <> x;const c = + <1234> x;", Span{31, 82}, Span{31, 83}},
	"compiler/parseUnaryExpressionNoTypeAssertionInJsx4#index.tsx#6":  {"<> x;const c = + <1234> x;", Span{55, 82}, Span{55, 83}},
	"compiler/superAccess2#superAccess2.ts#11":                        {"super", Span{145, 150}, Span{96, 101}},
	"conformance/jsxCheckJsxNoTypeArgumentsAllowed#file.jsx#4":        {"<MyComp<Prop> a={10} b=\"hi\" />; // error, no type arguments in js", Span{127, 192}, Span{127, 193}},
	"conformance/jsxCheckJsxNoTypeArgumentsAllowed#file.jsx#7":        {"<Prop> a={10} b=\"hi\" />; // error, no type arguments in js", Span{134, 192}, Span{134, 193}},
	"conformance/jsxInvalidEsprimaTestSuite#28.tsx#0":                 {"<a b=}>;", Span{0, 8}, Span{0, 9}},
	"conformance/jsxInvalidEsprimaTestSuite#29.tsx#0":                 {"<a b=<}>;", Span{0, 9}, Span{0, 10}},
	"conformance/jsxInvalidEsprimaTestSuite#29.tsx#3":                 {"<}>;", Span{5, 9}, Span{5, 10}},
	"conformance/jsxParsingError2#Error3.tsx#1":                       {"<div>;", Span{9, 15}, Span{9, 17}},
	"conformance/jsxParsingError2#Error4.tsx#1":                       {"<div><div></span>;", Span{9, 27}, Span{9, 28}},
	"conformance/jsxParsingError2#Error5.tsx#1":                       {"<div><span>", Span{9, 20}, Span{9, 22}},
	"conformance/jsxParsingError2#Error5.tsx#3":                       {"<span>", Span{14, 20}, Span{14, 22}},
	"conformance/jsxUnclosedParserRecovery#jsxParserRecovery.tsx#102": {"<diddy>", Span{1407, 1414}, Span{1407, 1415}},
	"conformance/jsxUnclosedParserRecovery#jsxParserRecovery.tsx#110": {"<diddy<boolean> bananas=\"please\">", Span{1473, 1506}, Span{1473, 1507}},
	"conformance/jsxUnclosedParserRecovery#jsxParserRecovery.tsx#181": {"<diddy>    <diddy/>", Span{2297, 2317}, Span{2297, 2318}},
	"conformance/jsxUnclosedParserRecovery#jsxParserRecovery.tsx#191": {"<diddy<boolean> bananas=\"please\">    <diddy/>", Span{2387, 2433}, Span{2387, 2434}},
	"conformance/jsxUnclosedParserRecovery#jsxParserRecovery.tsx#268": {"<diddy>    Cranky Wrinkly Funky", Span{3326, 3358}, Span{3326, 3359}},
	"conformance/jsxUnclosedParserRecovery#jsxParserRecovery.tsx#276": {"<diddy<boolean> bananas=\"please\">    Cranky Wrinkly Funky", Span{3429, 3487}, Span{3429, 3488}},
}

type spanCorrection struct {
	text           string
	old, corrected Span
}

// ambiguousSpans lists the ambiguous entries whose text anchor differs from
// the dumper's span, one JSON object per line, sorted. span-roundtrip fails
// on any that is missing or wrong, and prints the line it expects.
//
//go:embed ambiguous_spans.jsonl
var ambiguousSpans []byte

func init() {
	if err := addSpanList(spanCorrections, ambiguousSpans); err != nil {
		panic("ambiguous_spans.jsonl: " + err.Error())
	}
}

// addSpanList adds the lines of a span list to m. It refuses a line without
// an id or text, with a repeated id, or with a span that is not two values
// with 0 <= start < end.
func addSpanList(m map[string]spanCorrection, list []byte) error {
	d := json.NewDecoder(bytes.NewReader(list))
	d.DisallowUnknownFields()
	for {
		var e struct {
			ID, Text string
			// Slices of pointers: an array would zero a missing value and
			// drop an extra one, and a null would read as 0.
			Old, New []*int
		}
		if err := d.Decode(&e); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		if e.ID == "" || e.Text == "" {
			return fmt.Errorf("line with no id or text (id %q)", e.ID)
		}
		if _, dup := m[e.ID]; dup {
			return fmt.Errorf("duplicate %s", e.ID)
		}
		old, okOld := listSpan(e.Old)
		corrected, okNew := listSpan(e.New)
		if !okOld || !okNew {
			return fmt.Errorf("%s: old and new must each be [start, end] with 0 <= start < end", e.ID)
		}
		m[e.ID] = spanCorrection{e.Text, old, corrected}
	}
}

func listSpan(v []*int) (Span, bool) {
	if len(v) != 2 || v[0] == nil || v[1] == nil || *v[0] < 0 || *v[0] >= *v[1] {
		return Span{}, false
	}
	return Span{*v[0], *v[1]}, true
}

// ApplySpanCorrections uses verified dumper offsets for specific reference
// records at the pinned commit. Flags are kept: an ambiguous entry stays
// out of the unambiguous-only metrics. Baselines adapters match by file, line,
// text and original text anchor, which TextAnchor recovers from the query.
// It returns the ids of the records a correction matched.
func ApplySpanCorrections(commit string, records []Record) (applied []string) {
	if commit != spanCorrectionCommit {
		return nil
	}
	for i := range records {
		r := &records[i]
		fix, ok := spanCorrections[r.ID]
		if !ok || r.Text != fix.text || r.Start == nil || r.End == nil ||
			*r.Start != fix.old.Start || *r.End != fix.old.End ||
			r.Has(FlagUnanchored) {
			continue
		}
		r.Start, r.End = &fix.corrected.Start, &fix.corrected.End
		applied = append(applied, r.ID)
	}
	return applied
}

// UnappliedSpanCorrections returns, sorted, the listed ids not in applied: the
// lines that matched no record. It is meaningful only for a build of the whole
// pin, and is empty at any other commit.
func UnappliedSpanCorrections(commit string, applied []string) []string {
	if commit != spanCorrectionCommit {
		return nil
	}
	seen := make(map[string]bool, len(applied))
	for _, id := range applied {
		seen[id] = true
	}
	var dead []string
	for id := range spanCorrections {
		if !seen[id] {
			dead = append(dead, id)
		}
	}
	slices.Sort(dead)
	return dead
}

// HasSpanCorrection reports whether a correction is listed for id.
func HasSpanCorrection(commit, id string) bool {
	_, ok := spanCorrections[id]
	return ok && commit == spanCorrectionCommit
}

// TextAnchor gives the original text anchor for a corrected reference query.
// Any other commit, text or span is returned unchanged.
func TextAnchor(commit, id, text string, start, end int) (int, int) {
	if commit != spanCorrectionCommit {
		return start, end
	}
	if fix, ok := spanCorrections[id]; ok && text == fix.text && start == fix.corrected.Start && end == fix.corrected.End {
		return fix.old.Start, fix.old.End
	}
	return start, end
}
