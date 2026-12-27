package reference

import (
	"os"
	"path/filepath"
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

// The dumper is built from the same commits the corpus is pinned to.
func TestDumperPins(t *testing.T) {
	l, err := lock.Load("../../../corpus.lock")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("../../../tools/span-dumper/build.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"\npin=" + l.Commit + "\n", "\nlib_pin=" + l.SubmoduleCommit + "\n"} {
		if !strings.Contains(string(b), line) {
			t.Errorf("build.sh lacks %q", strings.TrimSpace(line))
		}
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

func TestUnappliedSpanCorrections(t *testing.T) {
	const id = "compiler/2dArrays#2dArrays.ts#6" // [] at 90..92
	for _, tc := range []struct {
		name, id, text string
		start          int
		matches        bool
	}{
		{"match", id, "[]", 90, true},
		{"unknown id", id + "0", "[]", 90, false},
		{"wrong text", id, "x", 90, false},
		{"wrong old span", id, "[]", 91, false},
	} {
		end := 92
		applied := ApplySpanCorrections(spanCorrectionCommit, []Record{{ID: tc.id, Text: tc.text, Start: &tc.start, End: &end}})
		dead := UnappliedSpanCorrections(spanCorrectionCommit, applied)
		if slices.Contains(dead, id) == tc.matches || !slices.IsSorted(dead) {
			t.Errorf("%s: applied %v, %s unapplied = %v", tc.name, applied, id, !tc.matches)
		}
	}
	if dead := UnappliedSpanCorrections("", nil); len(dead) != 0 {
		t.Errorf("%d unapplied without the pin", len(dead))
	}
}

func TestAddSpanList(t *testing.T) {
	const good = `{"id":"a","text":"x","old":[0,1],"new":[2,3]}`
	m := map[string]spanCorrection{}
	if err := addSpanList(m, []byte(good+"\n")); err != nil || m["a"] != (spanCorrection{"x", Span{0, 1}, Span{2, 3}}) {
		t.Fatalf("%v %+v", err, m)
	}
	for _, bad := range []string{
		`"new":[2,3]` + "=>" + `"new":[]`,
		`,"new":[2,3]` + "=>",
		`"new":[2,3]` + "=>" + `"new":[2]`,
		`"new":[2,3]` + "=>" + `"new":[2,3,4]`,
		`"new":[2,3]` + "=>" + `"new":[null,3]`,
		`"new":[2,3]` + "=>" + `"new":[3,2]`,
		`"new":[2,3]` + "=>" + `"new":[2,2]`,
		`"new":[2,3]` + "=>" + `"new":[-1,3]`,
		`"old":[0,1]` + "=>" + `"old":[1,0]`,
		`,"old":[0,1]` + "=>",
		`"id":"a",` + "=>",
		`"text":"x",` + "=>",
	} {
		from, to, _ := strings.Cut(bad, "=>")
		line := strings.Replace(good, from, to, 1)
		m := map[string]spanCorrection{}
		if err := addSpanList(m, []byte(line)); err == nil || len(m) != 0 {
			t.Errorf("%s: accepted %+v", line, m)
		}
	}
	if err := addSpanList(map[string]spanCorrection{}, []byte(good+good)); err == nil {
		t.Error("duplicate id accepted")
	}
}

// The ids of the corrected records reach the totals the span list is checked
// against, from every baseline and suite.
func TestAppliedCorrectionsCollected(t *testing.T) {
	dir := t.TempDir()
	var want []string
	for _, name := range []string{"collectA", "collectB"} {
		id := "compiler/" + name + "#" + name + ".ts#0"
		spanCorrections[id] = spanCorrection{"x", Span{0, 1}, Span{3, 4}}
		defer delete(spanCorrections, id)
		want = append(want, id)
		for file, text := range map[string]string{
			name + ".ts":    "x; x;\n",
			name + ".types": "//// [" + name + ".ts] ////\n\n=== " + name + ".ts ===\nx; x;\n>x : any\n",
		} {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	c, err := BuildSuite("compiler", dir, dir, &Outputs{ReferenceCommit: spanCorrectionCommit}, "")
	if err != nil {
		t.Fatal(err)
	}
	total := &SuiteCounts{}
	total.Add(c)
	total.Add(c)
	if !slices.Equal(c.AppliedCorrections, want) || !slices.Equal(total.AppliedCorrections, append(slices.Clone(want), want...)) {
		t.Fatalf("suite %v, total %v", c.AppliedCorrections, total.AppliedCorrections)
	}
}
