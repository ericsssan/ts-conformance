package adapter

import (
	"strings"
	"testing"
)

const good = `name = "x"
repository = "https://github.com/o/x"
kind = "protocol"
run = ["{build}/bin/adapter", "--checker", "{build}/bin/x"]
lib = "own"
maintainers = []
placeholders = ["?"]
`

func TestParseBaselines(t *testing.T) {
	src := strings.NewReplacer(`"protocol"`, `"baselines"`,
		`lib = "own"`, "lib = \"own\"\nenv = [\"IN={tests}\", \"OUT={out}\"]\noutput_suffix = \".types.actual\"").Replace(good)
	a, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	env := a.Environ(map[string]string{"{tests}": "/corpus", "{out}": "/out"})
	if strings.Join(env, " ") != "IN=/corpus OUT=/out" || a.OutputSuffix != ".types.actual" {
		t.Fatalf("%q %q", env, a.OutputSuffix)
	}
	for name, edit := range map[string][2]string{
		"env without =":   {`"IN={tests}"`, `"IN"`},
		"env flag":        {`"IN={tests}"`, `"--privileged={tests}"`},
		"suffix path":     {`.types.actual`, `/../x`},
		"env on protocol": {`"baselines"`, `"protocol"`},
		"image tag":       {`lib = "own"`, "lib = \"own\"\nimage = \"alpine:latest\""},
	} {
		if _, err := Parse(strings.Replace(src, edit[0], edit[1], 1)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestParse(t *testing.T) {
	a, err := Parse(good)
	if err != nil {
		t.Fatal(err)
	}
	argv, err := a.Argv(map[string]string{"{build}": "/adapter"})
	if err != nil || strings.Join(argv, " ") != "/adapter/bin/adapter --checker /adapter/bin/x" {
		t.Fatalf("%q %v", argv, err)
	}
	if !a.IsPlaceholder("?") || a.IsPlaceholder("any") {
		t.Error("placeholders")
	}
	for name, edit := range map[string][2]string{
		"unknown key":   {`lib = "own"`, "lib = \"own\"\nnetwork = \"on\""},
		"kind":          {`"protocol"`, `"shell"`},
		"repo":          {`https://github.com/o/x`, `http://evil/x`},
		"lib":           {`lib = "own"`, `lib = "mine"`},
		"baselines":     {`"protocol"`, `"baselines"`},
		"image tag":     {`lib = "own"`, "lib = \"own\"\nimage = \"alpine:latest\""},
		"short digest":  {`lib = "own"`, "lib = \"own\"\nimage = \"alpine@sha256:abc\""},
		"digest in tag": {`lib = "own"`, "lib = \"own\"\nimage = \"alpine:x@sha256:\""},
	} {
		if _, err := Parse(strings.Replace(good, edit[0], edit[1], 1)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := Parse(strings.Replace(good, `lib = "own"`, "lib = \"own\"\nimage = \"alpine@sha256:"+strings.Repeat("0", 64)+"\"", 1)); err != nil {
		t.Errorf("pinned image refused: %v", err)
	}
	bad, _ := Parse(strings.Replace(good, "{build}/bin/adapter", "{build}/../x", 1))
	if _, err := bad.Argv(map[string]string{"{build}": "/adapter"}); err == nil {
		t.Error("{build}/.. accepted")
	}
	if _, err := a.Argv(nil); err == nil {
		t.Error("unexpanded {build} accepted")
	}
}
