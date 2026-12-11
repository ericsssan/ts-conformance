package reference

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestCandidatesTokenBoundary(t *testing.T) {
	s := NewSource("ab = a + ba;\nlet a;")
	got := s.Candidates(0, "a")
	want := []Span{{5, 6}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("candidates %v want %v", got, want)
	}
	// Starts must be on the entry's line.
	if c := s.Candidates(1, "ab"); len(c) != 0 {
		t.Errorf("line 1 ab: %v", c)
	}
	if c := s.Candidates(1, "a"); !reflect.DeepEqual(c, []Span{{17, 18}}) {
		t.Errorf("line 1 a: %v", c)
	}
}

func TestCandidatesMultiLine(t *testing.T) {
	// The walker removes line breaks from node text; the span keeps them.
	src := "f(1,\r\n  2);\nx;"
	s := NewSource(src)
	got := s.Candidates(0, "f(1,  2)")
	if len(got) != 1 || src[got[0].Start:got[0].End] != "f(1,\r\n  2)" {
		t.Errorf("got %v", got)
	}
	if lines := s.Lines(); !reflect.DeepEqual(lines, []string{"f(1,", "  2);", "x;"}) {
		t.Errorf("lines %q", lines)
	}
}

func TestSplitEntry(t *testing.T) {
	s := NewSource("const c = a ? b : d;")
	// Ternary on the left, the type after the last fitting ` : `.
	text, typ, amb := SplitEntry(s, 0, "a ? b : d : string")
	if text != "a ? b : d" || typ != "string" || !amb {
		// "a ? b" also matches the source, so the split is ambiguous;
		// the longest fit wins.
		t.Errorf("got %q %q %v", text, typ, amb)
	}
	// Conditional type on the right; only the first split fits.
	s = NewSource("type T = x;\nx;")
	text, typ, amb = SplitEntry(s, 1, "x : A extends B ? C : D")
	if text != "x" || typ != "A extends B ? C : D" || amb {
		t.Errorf("got %q %q %v", text, typ, amb)
	}
}

func TestBuildRecordsGroups(t *testing.T) {
	src := NewSource("a(a, a);")
	in := FileInput{Name: "t.ts", Source: src, Entries: []RawEntry{
		{0, "a(a, a) : void"}, {0, "a : (x: any, y: any) => void"}, {0, "a : any"}, {0, "a : any"},
	}}
	recs, st := BuildRecords("compiler/t", in, false)
	starts := []int{}
	for _, r := range recs {
		if r.Start == nil {
			starts = append(starts, -1)
		} else {
			starts = append(starts, *r.Start)
		}
	}
	if !reflect.DeepEqual(starts, []int{0, 0, 2, 5}) {
		t.Errorf("starts %v", starts)
	}
	if st.Entries != 4 || st.AmbiguousAnchor != 0 || st.Unanchored != 0 {
		t.Errorf("stats %+v", st)
	}
	if recs[3].ID != "compiler/t#t.ts#3" {
		t.Errorf("id %s", recs[3].ID)
	}

	// More entries than candidates: anchored in order as far as they go.
	in.Entries = append(in.Entries, RawEntry{0, "a : any"})
	recs, st = BuildRecords("compiler/t", in, true)
	if st.AmbiguousAnchor != 3 || st.Unanchored != 1 || st.InErrorTest != 5 {
		t.Errorf("stats %+v", st)
	}
	if !recs[4].Has(FlagUnanchored) || !recs[1].Has(FlagAmbiguousAnchor) || !recs[0].Has(FlagInErrorTest) {
		t.Errorf("flags %+v", recs)
	}
}

func TestAlignInsertedBlankLines(t *testing.T) {
	bl, err := ParseBaseline(strings.Join([]string{
		"//// [tests/cases/compiler/t.ts] ////",
		"",
		"=== t.ts ===",
		"let x = 1;",
		">x : number",
		">1 : 1",
		"", // inserted by the writer: the next source line is not blank
		"x;",
		">x : number",
		"",
		"}",
		"",
	}, "\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Align(bl.Sections[0], []string{"let x = 1;", "x;", "", "}"})
	if err != nil {
		t.Fatal(err)
	}
	want := []RawEntry{{0, "x : number"}, {0, "1 : 1"}, {1, "x : number"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
	if _, err := Align(bl.Sections[0], []string{"let y = 1;", "x;", "", "}"}); err == nil {
		t.Error("expected misalignment")
	}
}

func TestBuildSuite(t *testing.T) {
	dir := t.TempDir()
	bdir := filepath.Join(dir, "baselines")
	tdir := filepath.Join(dir, "tests", "cases", "compiler")
	for _, d := range []string{bdir, tdir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(p, s string) {
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(tdir, "m.ts"), "// @target: es5, es2015\n// @filename: a.ts\nexport const a = 1;\n// @filename: b.ts\nimport { a } from './a';\na;\n")
	write(filepath.Join(bdir, "m(target=es5).types"), strings.Join([]string{
		"//// [tests/cases/compiler/m.ts] ////", "",
		"=== a.ts ===", "export const a = 1;", ">a : 1", ">1 : 1", "",
		"=== b.ts ===", "import { a } from './a';", ">a : 1", "", "a;", ">a : 1", "",
	}, "\r\n"))
	write(filepath.Join(bdir, "m(target=es5).errors.txt"), "")
	out := filepath.Join(dir, "out")
	c, err := BuildSuite("compiler", bdir, filepath.Join(dir), out, "")
	if err != nil {
		t.Fatal(err)
	}
	if c.BaselineFiles != 1 || c.Variants != 1 || c.ErrorTests != 1 || c.Sections != 2 || c.Entries != 4 ||
		c.Unanchored != 0 || c.AmbiguousAnchor != 1 || // `a` also matches inside './a'
		c.MisalignedSections != 0 || c.UnmatchedSections != 0 {
		t.Errorf("counts %+v", c)
	}
	b, err := os.ReadFile(filepath.Join(out, "compiler", "m(target=es5).jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	first := strings.SplitN(string(b), "\n", 2)[0]
	want := `{"id":"compiler/m(target=es5)#a.ts#0","file":"a.ts","line":0,"start":13,"end":14,"text":"a","type":"1","flags":["in_error_test"]}`
	if first != want {
		t.Errorf("first record\n got %s\nwant %s", first, want)
	}
}
