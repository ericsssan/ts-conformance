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

func TestVariantOptions(t *testing.T) {
	code := "// @strict: true, false\n// @Target: ES2015, ESNext;\n// @lib: es5\n// @filename: a.ts\nlet a = 1;\n// @noEmit: *\n"
	set := Settings(code)
	if set["target"] != "ES2015, ESNext" || set["filename"] != "a.ts" {
		t.Fatalf("settings %v", set)
	}
	o, ok := VariantOptions(set, "foo(strict=false,target=esnext)")
	if !ok || o["strict"] != "false" || o["target"] != "esnext" || o["lib"] != "es5" || o["noemit"] != "*" {
		t.Errorf("variant options %v %v", o, ok)
	}
	if _, has := o["filename"]; has {
		t.Error("filename sent as an option")
	}
	if o, ok := VariantOptions(set, "foo(noemit=true)"); !ok || o["noemit"] != "true" {
		t.Errorf("star: %v %v", o, ok)
	}
	if _, ok := VariantOptions(set, "foo(target=es5)"); ok {
		t.Error("value not listed in the test accepted")
	}
	// Parentheses that are part of the name, not a variant.
	if o, ok := VariantOptions(set, "foo(bar)"); !ok || o["strict"] != "true, false" {
		t.Errorf("plain name %v %v", o, ok)
	}
}

func TestSymlinksAndBadPaths(t *testing.T) {
	tc := Split("// @filename: /a/b.ts\nx;\n// @symlink: /c/d.ts, e.ts\n", "t.ts")
	if tc.Symlinks["/c/d.ts"] != "/a/b.ts" || tc.Symlinks["/.src/e.ts"] != "/a/b.ts" || tc.InvalidPath != "" {
		t.Errorf("symlinks %v invalid %q", tc.Symlinks, tc.InvalidPath)
	}
	for _, src := range []string{
		"// @filename: ../x.ts\nx;\n",
		"// @filename: a\\b.ts\nx;\n",
		"// @filename: a.ts\nx;\n// @symlink: /x/../y.ts\n",
		"// @currentDirectory: /a/..\n// @filename: a.ts\nx;\n",
		"// @filename: a\x00.ts\nx;\n",
	} {
		if Split(src, "t.ts").InvalidPath == "" {
			t.Errorf("%q accepted", src)
		}
	}
	if BadPath("/a..b/c..") {
		t.Error("dots inside a segment refused")
	}
}

func TestLinkDirective(t *testing.T) {
	tc := Split("// @filename: /a/pkg/i.ts\nx;\n// @link: /a/pkg -> node_modules/pkg\n", "t.ts")
	if len(tc.Symlinks) != 1 || tc.Symlinks["/.src/node_modules/pkg"] != "/a/pkg" || tc.InvalidPath != "" {
		t.Errorf("symlinks %v invalid %q", tc.Symlinks, tc.InvalidPath)
	}
	if tc.Units[0].Content != "x;\n" {
		t.Errorf("content %q", tc.Units[0].Content)
	}
	if bad := Split("x;\n// @link: /a -> ../b\n", "t.ts"); bad.InvalidPath != "../b" {
		t.Errorf("invalid path %q", bad.InvalidPath)
	}
}
