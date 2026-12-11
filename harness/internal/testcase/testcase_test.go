package testcase

import "testing"

func TestSplitSingle(t *testing.T) {
	tc := Split("// @target: ES5, ES2015\r\n\r\nlet x = 1;\r\nx;\n", "tests/cases/compiler/foo.ts")
	if len(tc.Units) != 1 {
		t.Fatalf("units %d", len(tc.Units))
	}
	u := tc.Units[0]
	if u.Name != "foo.ts" || u.Path != "/.src/foo.ts" || u.BaselineName != "foo.ts" {
		t.Errorf("names %+v", u)
	}
	// Leading blank line dropped, directive removed, joined with \n.
	if u.Content != "let x = 1;\nx;\n" {
		t.Errorf("content %q", u.Content)
	}
	if tc.Options["target"] != "ES5, ES2015" {
		t.Errorf("options %v", tc.Options)
	}
}

func TestSplitMulti(t *testing.T) {
	src := "// @strict: true\n// @filename: a.ts\nexport const a = 1;\n// @Filename: /node_modules/b/index.d.ts\nexport declare const b: string;\n"
	tc := Split(src, "multi.ts")
	if len(tc.Units) != 2 {
		t.Fatalf("units %+v", tc.Units)
	}
	if tc.Units[0].BaselineName != "a.ts" || tc.Units[0].Content != "export const a = 1;" {
		t.Errorf("unit 0 %+v", tc.Units[0])
	}
	if tc.Units[1].Path != "/node_modules/b/index.d.ts" || tc.Units[1].BaselineName != "/node_modules/b/index.d.ts" {
		t.Errorf("unit 1 %+v", tc.Units[1])
	}
	if tc.Units[1].Content != "export declare const b: string;\n" {
		t.Errorf("unit 1 content %q", tc.Units[1].Content)
	}
}

func TestSplitCurrentDirectory(t *testing.T) {
	tc := Split("// @currentDirectory: /proj\n// @filename: src/a.ts\nx;", "t.ts")
	if tc.Units[0].Path != "/proj/src/a.ts" || tc.Units[0].BaselineName != "/proj/src/a.ts" {
		t.Errorf("%+v", tc.Units[0])
	}
}

func TestDecode(t *testing.T) {
	for in, want := range map[string]string{
		"\xef\xbb\xbfx;":     "x;",
		"\xff\xfex\x00;\x00": "x;",
		"\xfe\xff\x00x\x00;": "x;",
		"plain":              "plain",
	} {
		if got := Decode([]byte(in)); got != want {
			t.Errorf("Decode(%q) = %q", in, got)
		}
	}
}
