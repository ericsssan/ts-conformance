package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ericsssan/ts-conformance/harness/internal/reference"
	"github.com/ericsssan/ts-conformance/harness/internal/testcase"
)

func TestRender(t *testing.T) {
	units := []testcase.Unit{
		{Path: "/.src/a.ts", Content: "const café = (\n  42\n);\n"},
		{Path: "/.src/empty.ts", Content: "// no expressions"},
	}
	dump := `{"test":"case","file":"/.src/a.ts","section":true}
{"test":"case","file":"/.src/a.ts","start":6,"end":11,"line":1,"kind":"Identifier","text":"café","type":"42"}
{"test":"case","file":"/.src/a.ts","start":14,"end":22,"line":1,"kind":"ParenthesizedExpression","text":"(\n  42\n)","type":"42"}
{"test":"case","file":"/.src/a.ts","start":18,"end":20,"line":2,"kind":"NumericLiteral","text":"42","type":"42"}
{"test":"case","file":"/.src/empty.ts","section":true}
`
	got, err := render("tests/cases/a.ts", "case", units, strings.NewReader(dump), func(fact) {})
	if err != nil {
		t.Fatal(err)
	}
	want := "//// [tests/cases/a.ts] ////\r\n\r\n" +
		"=== a.ts ===\r\nconst café = (\r\n>café : 42\r\n>(  42) : 42\r\n\r\n" +
		"  42\r\n>42 : 42\r\n\r\n);\r\n\r\n" +
		"=== empty.ts ===\r\n\r\n// no expressions\r\n"
	if err := difference([]byte(want), []byte(got)); err != nil {
		t.Fatal(err)
	}
	for _, wrong := range []string{
		strings.ReplaceAll(want, "\r\n", "\n"),
		strings.Replace(want, ">café : 42", ">café : number", 1),
		want + "\r\n",
	} {
		if err := difference([]byte(wrong), []byte(got)); err == nil {
			t.Errorf("accepted changed baseline %q", wrong)
		}
	}
}

func TestRenderRejectsInvalidSpan(t *testing.T) {
	units := []testcase.Unit{{Path: "/a.ts", Content: "é"}}
	dump := `{"test":"case","file":"/a.ts","section":true}
{"test":"case","file":"/a.ts","start":1,"end":2,"line":1,"kind":"Identifier","text":"é","type":"number"}
`
	if _, err := render("tests/cases/a.ts", "case", units, strings.NewReader(dump), func(fact) {}); err == nil {
		t.Fatal("accepted a start inside a UTF-8 sequence")
	}
}

func TestRenderRejectsSpoofedOffsets(t *testing.T) {
	const section = `{"test":"case","file":"/a.ts","section":true}` + "\n"
	for name, entry := range map[string]string{
		"printed text":  `{"start":1,"end":2,"text":"b","printedText":"a"}`,
		"empty span":    `{"start":0,"end":0,"text":""}`,
		"end of file":   `{"start":3,"end":3,"text":""}`,
		"shifted start": `{"start":1,"end":2,"text":"a"}`,
	} {
		t.Run(name, func(t *testing.T) {
			entry = strings.TrimSuffix(entry, "}") + `,"test":"case","file":"/a.ts","kind":"Identifier","line":1,"type":"any"}`
			units := []testcase.Unit{{Path: "/a.ts", Content: "ab;"}}
			if _, err := render("tests/cases/a.ts", "case", units, strings.NewReader(section+entry), func(fact) {}); err == nil {
				t.Fatal("accepted spoofed span")
			}
		})
	}
}

func TestTier1AuditRejectsSwappedIdenticalSpans(t *testing.T) {
	const dump = `{"test":"case","file":"/a.ts","section":true}
{"test":"case","file":"/a.ts","start":3,"end":4,"line":1,"kind":"Identifier","text":"a","type":"any"}
{"test":"case","file":"/a.ts","start":0,"end":1,"line":1,"kind":"Identifier","text":"a","type":"any"}
`
	units := []testcase.Unit{{Path: "/a.ts", Content: "a; a;"}}
	var facts []fact
	got, err := render("tests/cases/a.ts", "case", units, strings.NewReader(dump), func(f fact) { facts = append(facts, f) })
	if err != nil {
		t.Fatal(err)
	}
	var counts spanCounts
	if err := counts.auditSpans("case", []byte(got), units, facts); err == nil || counts.compared != 2 {
		t.Fatalf("swapped spans: %v, counts %+v", err, counts)
	}
}

func TestCheckNestingRejectsCrossingSpans(t *testing.T) {
	a, b, c, d := 0, 1, 2, 3
	if err := checkNesting([]fact{{Start: &a, End: &c}, {Start: &b, End: &d}}); err == nil {
		t.Fatal("accepted crossing spans")
	}
	if err := checkNesting([]fact{{Start: &b, End: &c}, {Start: &a, End: &d}, {Start: &a, End: &b}, {Start: &a, End: &b}, {}}); err != nil {
		t.Fatalf("rejected nested, adjacent, repeated or absent spans: %v", err)
	}
}

func TestAuditMissingSpans(t *testing.T) {
	const baseline = "//// [tests/cases/a.ts] ////\r\n\r\n=== a.ts ===\r\na;\r\n>a : any\r\n> : any\r\n\r\n"
	units := []testcase.Unit{{Path: "/.src/a.ts", Content: "a;"}}
	start, end := 0, 1
	facts := []fact{
		{File: "/.src/a.ts", Section: true},
		{File: "/.src/a.ts", Line: 1, Start: &start, End: &end},
		{File: "/.src/a.ts", Line: 1},
	}
	var counts spanCounts
	if err := counts.auditSpans("compiler/a", []byte(baseline), units, facts); err != nil ||
		counts != (spanCounts{compared: 1, unanchored: 1}) {
		t.Fatalf("empty recovery entry: %v, counts %+v", err, counts)
	}
	facts[1].Start, facts[1].End = nil, nil
	counts = spanCounts{}
	if err := counts.auditSpans("compiler/a", []byte(baseline), units, facts); err == nil ||
		!strings.Contains(err.Error(), "dumper has no span") {
		t.Fatalf("missing expected span: %v", err)
	}
}

func TestAuditChecksNesting(t *testing.T) {
	const baseline = "//// [tests/cases/a.ts] ////\r\n\r\n=== a.ts ===\r\na+b+c;\r\n>a+b : any\r\n>b+c : any\r\n\r\n"
	units := []testcase.Unit{{Path: "/.src/a.ts", Content: "a+b+c;"}}
	a, b, c, d := 0, 2, 3, 5
	facts := []fact{
		{File: "/.src/a.ts", Section: true},
		{File: "/.src/a.ts", Line: 1, Start: &a, End: &c},
		{File: "/.src/a.ts", Line: 1, Start: &b, End: &d},
	}
	var counts spanCounts
	if err := counts.auditSpans("compiler/a", []byte(baseline), units, facts); err == nil ||
		!strings.Contains(err.Error(), "crossing spans") || counts != (spanCounts{compared: 2}) {
		t.Fatalf("crossing spans: %v, counts %+v", err, counts)
	}
}

func TestAuditUsesCorrectedSpans(t *testing.T) {
	const test = "conformance/jsxInvalidEsprimaTestSuite"
	const dump = `{"test":"conformance/jsxInvalidEsprimaTestSuite","file":"/.src/28.tsx","section":true}
{"test":"conformance/jsxInvalidEsprimaTestSuite","file":"/.src/28.tsx","start":0,"end":9,"line":1,"kind":"JsxElement","text":"<a b=}>;\n","type":"any"}
`
	units := []testcase.Unit{{Path: "/.src/28.tsx", Content: "<a b=}>;\n"}}
	var facts []fact
	baseline, err := render("tests/cases/conformance/jsxInvalidEsprimaTestSuite.ts", test, units, strings.NewReader(dump), func(f fact) {
		facts = append(facts, f)
	})
	if err != nil {
		t.Fatal(err)
	}
	var counts spanCounts
	if err := counts.auditSpans(test, []byte(baseline), units, facts); err != nil || counts != (spanCounts{compared: 1}) {
		t.Fatalf("audit: %v, counts %+v", err, counts)
	}
}

func TestSeedSkip(t *testing.T) {
	const expected = "compiler/declarationEmitReexportedSymlinkReference"
	if err := checkSeedSkip(expected, linkSkip); err != nil {
		t.Fatal(err)
	}
	if checkSeedSkip(expected, "") == nil || checkSeedSkip("compiler/another", linkSkip) == nil {
		t.Fatal("accepted a change to the seed skips")
	}
}

func TestVariantOptionMismatch(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "tests", "cases"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tests", "cases", "a.ts"), []byte("// @target: es2015\nlet a = 1;"), 0o600); err != nil {
		t.Fatal(err)
	}
	baseline := filepath.Join(dir, "a.types")
	if err := os.WriteFile(baseline, []byte("//// [tests/cases/a.ts] ////\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	var spans spanCounts
	reason, err := compare("", dir, "compiler/a(target=es2020)", baseline, root, &spans)
	if reason != "" || err == nil || !strings.Contains(err.Error(), "variant option differs") {
		t.Fatalf("reason %q, error %v", reason, err)
	}
}

func TestAuditReportsAmbiguousSpans(t *testing.T) {
	// One entry for two places: the text anchor is the first.
	const baseline = "//// [tests/cases/a.ts] ////\r\n\r\n=== a.ts ===\r\n[]; [];\r\n>[] : never[]\r\n\r\n"
	units := []testcase.Unit{{Path: "/.src/a.ts", Content: "[]; [];"}}
	for _, tc := range []struct {
		name       string
		start, end int
		want       string
	}{
		{"dumper at the anchor", 0, 2, ""},
		{"dumper elsewhere", 4, 6, `ambiguous span differs: {"id":"compiler/a#a.ts#0","text":"[]","old":[0,2],"new":[4,6]}`},
	} {
		facts := []fact{
			{File: "/.src/a.ts", Section: true},
			{File: "/.src/a.ts", Line: 1, Text: "[]", Start: &tc.start, End: &tc.end},
		}
		var counts spanCounts
		var got string
		if err := counts.auditSpans("compiler/a", []byte(baseline), units, facts); err != nil {
			got = err.Error()
		}
		if got != tc.want || counts != (spanCounts{ambiguous: 1}) {
			t.Errorf("%s: got %q and %+v, want %q", tc.name, got, counts, tc.want)
		}
	}
}

func TestCheckAmbiguous(t *testing.T) {
	// The listed entry moves this anchor from 90..92 to 95..97.
	const id = "compiler/2dArrays#2dArrays.ts#6"
	const remove = "ambiguous span is listed but the dumper has the text anchor, remove it: " + id
	differs := func(id, spans string) string {
		return `ambiguous span differs: {"id":"` + id + `","text":"[]",` + spans + `}`
	}
	for _, tc := range []struct {
		name, id       string
		anchor, dumper reference.Span
		want           string
	}{
		{"unlisted, at the anchor", "compiler/a#a.ts#0", reference.Span{Start: 90, End: 92}, reference.Span{Start: 90, End: 92}, ""},
		{"unlisted, moved", "compiler/a#a.ts#0", reference.Span{Start: 90, End: 92}, reference.Span{Start: 95, End: 97},
			differs("compiler/a#a.ts#0", `"old":[90,92],"new":[95,97]`)},
		{"listed, right", id, reference.Span{Start: 90, End: 92}, reference.Span{Start: 95, End: 97}, ""},
		{"listed, wrong new", id, reference.Span{Start: 90, End: 92}, reference.Span{Start: 99, End: 101},
			differs(id, `"old":[90,92],"new":[99,101]`)},
		{"listed, wrong old", id, reference.Span{Start: 80, End: 82}, reference.Span{Start: 95, End: 97},
			differs(id, `"old":[80,82],"new":[95,97]`)},
		{"listed, dumper at the anchor", id, reference.Span{Start: 90, End: 92}, reference.Span{Start: 90, End: 92}, remove},
	} {
		r := reference.Record{ID: tc.id, Text: "[]", Start: &tc.anchor.Start, End: &tc.anchor.End}
		var got string
		if err := checkAmbiguous(commit, r, fact{Line: 1, Text: "[]", Start: &tc.dumper.Start, End: &tc.dumper.End}); err != nil {
			got = err.Error()
		}
		if got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
