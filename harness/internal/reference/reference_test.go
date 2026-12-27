package reference

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf16"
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
	text, typ, amb, _ := SplitEntry(s, 0, "a ? b : d : string")
	if text != "a ? b : d" || typ != "string" || !amb {
		// "a ? b" also matches the source, so the split is ambiguous;
		// the longest fit wins.
		t.Errorf("got %q %q %v", text, typ, amb)
	}
	// Conditional type on the right; only the first split fits.
	s = NewSource("type T = x;\nx;")
	text, typ, amb, _ = SplitEntry(s, 1, "x : A extends B ? C : D")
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
	c, err := BuildSuite("compiler", bdir, filepath.Join(dir), &Outputs{Answers: DirSink(out), Inputs: DirSink(out)}, "")
	if err != nil {
		t.Fatal(err)
	}
	if c.BaselineFiles != 1 || c.Variants != 1 || c.ErrorTests != 1 || c.Sections != 2 || c.Entries != 4 ||
		c.Unanchored != 0 || c.AmbiguousAnchor != 1 || // `a` also matches inside './a'
		c.MisalignedSections != 0 || c.UnmatchedSections != 0 {
		t.Errorf("counts %+v", c)
	}
	b, err := os.ReadFile(filepath.Join(out, "types", "compiler", "m(target=es5).jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	first := strings.SplitN(string(b), "\n", 2)[0]
	want := `{"id":"compiler/m(target=es5)#a.ts#0","file":"a.ts","line":0,"start":13,"end":14,"text":"a","type":"1","flags":["in_error_test"]}`
	if first != want {
		t.Errorf("first record\n got %s\nwant %s", first, want)
	}
	// Inputs: the variant's options, the files by virtual path, and
	// queries without types.
	b, err = os.ReadFile(filepath.Join(out, "tests", "compiler", "m(target=es5).json"))
	if err != nil {
		t.Fatal(err)
	}
	var ti TestInput
	if err := json.Unmarshal(b, &ti); err != nil {
		t.Fatal(err)
	}
	if ti.Test != "compiler/m(target=es5)" || ti.Status != "ok" || ti.Options["target"] != "es5" || len(ti.Options) != 1 ||
		len(ti.Files) != 2 || ti.Files[0].Name != "/.src/a.ts" || ti.Files[0].Text != "export const a = 1;" || ti.Case != "tests/cases/compiler/m.ts" {
		t.Errorf("test input %+v", ti)
	}
	b, err = os.ReadFile(filepath.Join(out, "queries", "compiler", "m(target=es5).jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	first = strings.SplitN(string(b), "\n", 2)[0]
	want = `{"id":"compiler/m(target=es5)#a.ts#0","file":"/.src/a.ts","line":0,"start":13,"end":14,"text":"a","flags":["in_error_test"]}`
	if first != want {
		t.Errorf("first query\n got %s\nwant %s", first, want)
	}
	if strings.Contains(string(b), `"type"`) {
		t.Error("queries carry types")
	}
}

func TestSplitEntryNoSeparator(t *testing.T) {
	recs, st := BuildRecords("compiler/t", FileInput{Name: "t.ts", Source: NewSource("x;"),
		Entries: []RawEntry{{0, "x"}}}, false)
	if !recs[0].Has(FlagUnanchored) || recs[0].Start != nil || st.Unanchored != 1 {
		t.Errorf("got %+v %+v", recs[0], st)
	}
}

func TestAmbiguousAnchorMoreEntriesThanCandidates(t *testing.T) {
	// One candidate for `a` on line 0, three entries in the group.
	recs, st := BuildRecords("compiler/t", FileInput{Name: "t.ts", Source: NewSource("a;"),
		Entries: []RawEntry{{0, "a : 1"}, {0, "a : 2"}, {0, "a : 3"}}}, false)
	if recs[0].Start == nil || *recs[0].Start != 0 || !recs[0].Has(FlagAmbiguousAnchor) {
		t.Errorf("first %+v", recs[0])
	}
	for _, r := range recs[1:] {
		if r.Start != nil || !r.Has(FlagUnanchored) {
			t.Errorf("rest %+v", r)
		}
	}
	if st.AmbiguousAnchor != 1 || st.Unanchored != 2 {
		t.Errorf("stats %+v", st)
	}
}

func TestCompactKeepsLoneSeparators(t *testing.T) {
	src := "f(1,\u2028 2,\r3);"
	s := NewSource(src)
	if n := len(s.Lines()); n != 3 {
		t.Fatalf("lines %d", n)
	}
	if got := s.Candidates(0, "f(1,\u2028 2,\r3)"); len(got) != 1 || got[0] != (Span{0, len(src) - 1}) {
		t.Errorf("got %v", got)
	}
}

// fixture writes a tests root and a baseline dir under a temp dir.
func fixture(t *testing.T, tests map[string][]byte, baselines map[string]string) (bdir, troot string) {
	t.Helper()
	dir := t.TempDir()
	bdir, troot = filepath.Join(dir, "baselines"), filepath.Join(dir, "root")
	for p, b := range tests {
		p = filepath.Join(troot, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(bdir, 0o755); err != nil {
		t.Fatal(err)
	}
	for n, s := range baselines {
		if err := os.WriteFile(filepath.Join(bdir, n), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return bdir, troot
}

func TestBuildSuiteHeaderConfined(t *testing.T) {
	for _, h := range []string{"../outside.ts", "/etc/passwd", "tests/../../outside.ts", ""} {
		bdir, troot := fixture(t, map[string][]byte{"tests/cases/compiler/x.ts": []byte("x;")},
			map[string]string{"x.types": "//// [" + h + "] ////\n\n=== x.ts ===\nx;\n>x : any\n"})
		if err := os.WriteFile(filepath.Join(filepath.Dir(troot), "outside.ts"), []byte("x;"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := BuildSuite("compiler", bdir, troot, nil, ""); err == nil {
			t.Errorf("header %q: no error", h)
		}
	}
	// A symlink out of the tests root is refused too.
	bdir, troot := fixture(t, nil, map[string]string{"x.types": "//// [tests/x.ts] ////\n\n=== x.ts ===\nx;\n>x : any\n"})
	out := filepath.Join(filepath.Dir(troot), "outside.ts")
	if err := os.WriteFile(out, []byte("x;"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(troot, "tests"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(out, filepath.Join(troot, "tests", "x.ts")); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildSuite("compiler", bdir, troot, nil, ""); err == nil {
		t.Error("symlink: no error")
	}
}

func TestBuildSuiteReadErrors(t *testing.T) {
	bl := "//// [tests/x.ts] ////\n\n=== x.ts ===\nx;\n>x : any\n"
	// Missing file: counted, not fatal.
	bdir, troot := fixture(t, map[string][]byte{"tests/y.ts": []byte("")}, map[string]string{"x.types": bl})
	c, err := BuildSuite("compiler", bdir, troot, nil, "")
	if err != nil || c.MissingTestFile != 1 || c.Unanchored != 1 {
		t.Errorf("missing: %v %+v", err, c)
	}
	// Any other read error (here a directory) aborts.
	bdir, troot = fixture(t, map[string][]byte{"tests/x.ts/inner": []byte("")}, map[string]string{"x.types": bl})
	if _, err := BuildSuite("compiler", bdir, troot, nil, ""); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Errorf("directory: %v", err)
	}
}

func TestBuildSuiteUTF16(t *testing.T) {
	// UTF-16LE with a BOM; offsets are into the decoded UTF-8 text.
	text := "let \u00e9 = 1;\n\u00e9;"
	u := utf16.Encode([]rune(text))
	b := []byte{0xFF, 0xFE}
	for _, r := range u {
		b = binary.LittleEndian.AppendUint16(b, r)
	}
	bdir, troot := fixture(t, map[string][]byte{"tests/cases/compiler/u.ts": b}, map[string]string{"u.types": strings.Join([]string{
		"//// [tests/cases/compiler/u.ts] ////", "", "=== u.ts ===", "let \u00e9 = 1;", ">\u00e9 : number", ">1 : 1", "", "\u00e9;", ">\u00e9 : number", "",
	}, "\n")})
	out := filepath.Join(filepath.Dir(troot), "out")
	c, err := BuildSuite("compiler", bdir, troot, &Outputs{Answers: DirSink(out)}, "")
	if err != nil || c.Unanchored != 0 || c.MisalignedSections != 0 || c.Entries != 3 {
		t.Fatalf("%v %+v", err, c)
	}
	got, _ := os.ReadFile(filepath.Join(out, "types", "compiler", "u.jsonl"))
	lines := strings.Split(strings.TrimSpace(string(got)), "\n")
	// "let " is 4 bytes, \u00e9 is 2; "1" at 9; second line starts at 12.
	for i, want := range []string{`"start":4,"end":6`, `"start":9,"end":10`, `"start":12,"end":14`} {
		if !strings.Contains(lines[i], want) {
			t.Errorf("record %d: %s, want %s", i, lines[i], want)
		}
	}
}

// TestRepeatedSection: a section may be repeated only as often as the test
// case names the file.
func TestRepeatedSection(t *testing.T) {
	const head = "//// [tests/cases/compiler/a.ts] ////\n\n"
	const sec = "=== a.ts ===\nx;\n>x : any\n\n"
	for name, tc := range map[string]struct {
		test, sections string
		ok             bool
	}{
		"once":             {"x;", sec, true},
		"twice":            {"x;", sec + sec, false},
		"named twice":      {"// @filename: a.ts\ny;\n// @filename: a.ts\nx;", sec + sec, true},
		"named twice, 3":   {"// @filename: a.ts\ny;\n// @filename: a.ts\nx;", sec + sec + sec, false},
		"unmatched, twice": {"x;", "=== b.ts ===\n=== b.ts ===\n", false},
	} {
		root, dir := t.TempDir(), t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "tests/cases/compiler"), 0o755); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(root, "tests/cases/compiler/a.ts"), []byte(tc.test), 0o644)
		os.WriteFile(filepath.Join(dir, "a.types"), []byte(head+tc.sections), 0o644)
		_, err := BuildSuite("compiler", dir, root, &Outputs{}, "")
		if (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}
