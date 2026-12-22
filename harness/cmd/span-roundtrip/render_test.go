package main

import (
	"strings"
	"testing"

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
	got, err := render("tests/cases/a.ts", "case", units, strings.NewReader(dump))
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
	if _, err := render("tests/cases/a.ts", "case", units, strings.NewReader(dump)); err == nil {
		t.Fatal("accepted a start inside a UTF-8 sequence")
	}
}
