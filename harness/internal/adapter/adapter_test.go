package adapter

import (
	"os"
	"path/filepath"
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

// TestCargoPin: a version set for an adapter with a Cargo.toml holds only
// while Cargo.toml and Cargo.lock pin the crate version cargo_pin names. The
// repository's own adapters load.
func TestCargoPin(t *testing.T) {
	for _, name := range []string{"ez-checker", "ezno", "tsgo", "tsrs"} {
		if _, err := Load("../../../adapters", name); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	const (
		toml = "[package]\nname = \"a\"\n\n[dependencies]\nc-d = \"=0.1.2\"\n\n[profile.release]\n"
		lock = "[[package]]\nname = \"c-d\"\nversion = \"0.1.2\"\nsource = \"registry+https://github.com/rust-lang/crates.io-index\"\n"
		ver  = "version = \"1.0\"\n"
		pin  = "cargo_pin = \"c-d 0.1.2\"\n"
	)
	for name, tc := range map[string]struct {
		extra, toml, lock string
		ok                bool
	}{
		"pinned":          {ver + pin, toml, lock, true},
		"no version":      {"", toml, lock, true},
		"no cargo_pin":    {ver, toml, lock, false},
		"bad cargo_pin":   {ver + "cargo_pin = \"c-d\"\n", toml, lock, false},
		"toml moved":      {ver + pin, strings.Replace(toml, "0.1.2", "0.1.3", 1), lock, false},
		"not exact":       {ver + pin, strings.Replace(toml, "=0.1.2", "0.1.2", 1), lock, false},
		"other section":   {ver + pin, strings.Replace(toml, "[dependencies]", "[dev-dependencies]", 1), lock, false},
		"lock moved":      {ver + pin, toml, strings.Replace(lock, "0.1.2", "0.1.3", 1), false},
		"no lock":         {ver + pin, toml, "", false},
		"patched":         {ver + pin, toml + "[patch.crates-io]\nc-d = { path = \"x\" }\n", lock, false},
		"patch key":       {ver + pin, "patch.crates-io.c-d.path = \"x\"\n" + toml, lock, false},
		"replaced":        {ver + pin, toml + "[replace]\n", lock, false},
		"path source":     {ver + pin, toml, "[[package]]\nname = \"c-d\"\nversion = \"0.1.2\"\n", false},
		"git source":      {ver + pin, toml, strings.Replace(lock, "registry+", "git+", 1), false},
		"second entry":    {ver + pin, toml, lock + "\n[[package]]\nname = \"c-d\"\nversion = \"0.2.0\"\n", false},
		"no Cargo.toml":   {ver + pin, "", "", false},
		"no Cargo at all": {ver, "", "", true},
	} {
		dir := t.TempDir()
		for f, data := range map[string]string{
			"adapter.toml": "name = \"a\"\nrepository = \"https://github.com/o/r\"\nkind = \"protocol\"\nrun = [\"x\"]\nlib = \"own\"\n" + tc.extra,
			"Cargo.toml":   tc.toml,
			"Cargo.lock":   tc.lock,
		} {
			if data == "" {
				continue
			}
			if err := os.MkdirAll(filepath.Join(dir, "a"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "a", f), []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := Load(dir, "a"); (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}
