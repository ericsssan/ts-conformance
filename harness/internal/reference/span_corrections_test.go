package reference

import (
	"slices"
	"strings"
	"testing"

	"github.com/ericsssan/ts-conformance/harness/internal/lock"
)

func TestSpanCorrectionsPin(t *testing.T) {
	l, err := lock.Load("../../../corpus.lock")
	if err != nil {
		t.Fatal(err)
	}
	if l.Commit != spanCorrectionCommit {
		t.Fatalf("span corrections verified at %s, corpus pins %s; recheck the corrections before moving the pin", spanCorrectionCommit, l.Commit)
	}
}

func TestSpanCorrections(t *testing.T) {
	for _, tc := range []struct {
		name, variant, file, source, text string
		entries                           []RawEntry
		old, corrected                    Span
	}{
		{"JSX with trailing line breaks", "compiler/parseJsxElementInUnaryExpressionNoCrash3", "a.js",
			"!< {:>\n\n", "< {:>", []RawEntry{{Raw: "!< {:> : boolean"}, {Raw: "< {:> : any"}}, Span{1, 6}, Span{1, 8}},
		{"repeated super", "compiler/superAccess2", "superAccess2.ts",
			strings.Repeat(" ", 96) + "super;" + strings.Repeat(" ", 40) + "// super", "super",
			append(make([]RawEntry, 10), RawEntry{Raw: "super : any"}, RawEntry{Raw: "super : typeof P"}),
			Span{145, 150}, Span{96, 101}},
		{"ambiguous array type", "compiler/2dArrays", "2dArrays.ts",
			strings.Repeat(" ", 90) + "[]; []", "[]",
			append(make([]RawEntry, 6), RawEntry{Raw: "[] : never[]"}),
			Span{90, 92}, Span{95, 97}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			records, _ := BuildRecords(tc.variant, FileInput{Name: tc.file, Source: NewSource(tc.source), Entries: tc.entries}, true)
			r := &records[len(records)-1]
			if r.Text != tc.text || r.Start == nil || r.End == nil {
				t.Fatalf("entry failed to anchor: %+v", r)
			}
			flags := slices.Clone(r.Flags)
			ApplySpanCorrections("", records)
			if got := (Span{*r.Start, *r.End}); got != tc.old {
				t.Fatalf("without the pin got %+v, want %+v", got, tc.old)
			}
			ApplySpanCorrections(spanCorrectionCommit, records)
			if got := (Span{*r.Start, *r.End}); got != tc.corrected {
				t.Fatalf("got %+v, want %+v", got, tc.corrected)
			}
			if !slices.Equal(r.Flags, flags) || tc.variant == "compiler/2dArrays" && !r.Has(FlagAmbiguousAnchor) {
				t.Fatalf("flags %v, before %v", r.Flags, flags)
			}
		})
	}
}
