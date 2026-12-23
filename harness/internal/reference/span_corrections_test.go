package reference

import (
	"strings"
	"testing"
)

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
	} {
		t.Run(tc.name, func(t *testing.T) {
			records, _ := BuildRecords(tc.variant, FileInput{Name: tc.file, Source: NewSource(tc.source), Entries: tc.entries}, true)
			r := &records[len(records)-1]
			if r.Text != tc.text || r.Start == nil || r.End == nil {
				t.Fatalf("entry failed to anchor: %+v", r)
			}
			ApplySpanCorrections("", records)
			if got := (Span{*r.Start, *r.End}); got != tc.old {
				t.Fatalf("without the pin got %+v, want %+v", got, tc.old)
			}
			ApplySpanCorrections(spanCorrectionCommit, records)
			if got := (Span{*r.Start, *r.End}); got != tc.corrected {
				t.Fatalf("got %+v, want %+v", got, tc.corrected)
			}
		})
	}
}
