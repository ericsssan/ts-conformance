package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ericsssan/ts-conformance/harness/internal/adapter"
	"github.com/ericsssan/ts-conformance/harness/internal/reference"
	"github.com/ericsssan/ts-conformance/harness/internal/score"
)

// TestBaselinesAccept: a tool's exit 1 is accepted only with output, and its
// files are renamed to <variant>.types.
func TestBaselinesAccept(t *testing.T) {
	ad := &adapter.Adapter{Name: "fake", OutputSuffix: ".types.actual"}
	exit1 := exec.Command("sh", "-c", "exit 1").Run()
	exit2 := exec.Command("sh", "-c", "exit 2").Run()
	for _, tc := range []struct {
		name   string
		err    error
		output bool
		ok     bool
	}{
		{"exit 0", nil, true, true},
		{"exit 1", exit1, true, true},
		{"exit 1, nothing written", exit1, false, false},
		{"exit 2", exit2, true, false},
	} {
		b := &baselinesAnswerer{dir: t.TempDir(), roots: map[string]string{"compiler": ""}}
		if err := makeSuiteDirs(b.dir, b.roots, 0o755); err != nil {
			t.Fatal(err)
		}
		if tc.output {
			if err := os.WriteFile(filepath.Join(b.dir, "compiler", "a(x=1).types.actual"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		err := b.accept(ad, tc.err)
		if (err == nil) != tc.ok {
			t.Errorf("%s: %v", tc.name, err)
		}
		if _, statErr := os.Stat(filepath.Join(b.dir, "compiler", "a(x=1).types")); tc.ok && statErr != nil {
			t.Errorf("%s: %v", tc.name, statErr)
		}
	}
}

func TestBaselinesAcceptSymlink(t *testing.T) {
	b := &baselinesAnswerer{dir: t.TempDir(), roots: map[string]string{"compiler": ""}}
	if err := os.Symlink(t.TempDir(), filepath.Join(b.dir, "compiler")); err != nil {
		t.Fatal(err)
	}
	if err := b.accept(&adapter.Adapter{Name: "fake"}, nil); err == nil {
		t.Error("a symlinked suite directory was accepted")
	}
}

func TestOutputLimits(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a"), []byte("1234"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := checkSize(dir, 4, 2); err != nil {
		t.Error(err)
	}
	if checkSize(dir, 3, 2) == nil || checkSize(dir, 4, 1) == nil {
		t.Error("over the cap accepted")
	}
	if err := checkFree(dir, 0); err != nil {
		t.Error(err)
	}
	if checkFree(dir, 1<<62) == nil {
		t.Error("a full filesystem accepted")
	}
}

// TestOutputErrorsQuoted: a file name the tool chose never reaches the
// terminal or a CI log raw.
func TestOutputErrorsQuoted(t *testing.T) {
	dir := t.TempDir()
	if err := os.Symlink("x", filepath.Join(dir, "a\n::error::\x1b")); err != nil {
		t.Fatal(err)
	}
	err := checkTree(dir)
	if err == nil || strings.ContainsAny(err.Error(), "\n\x1b") {
		t.Fatalf("%q", err)
	}
}

// TestTypesFileLimits: a .types file that would take too much memory to
// parse is a parse error.
func TestTypesFileLimits(t *testing.T) {
	const head = "//// [tests/cases/compiler/a.ts] ////\n\n"
	for name, tc := range map[string]struct {
		body string
		want string
	}{
		"small":        {"=== a.ts ===\n", score.StatusOK},
		"too large":    {"=== a.ts ===\n" + strings.Repeat("a", maxTypesFile), score.StatusParseError},
		"many lines":   {"=== a.ts ===\n" + strings.Repeat("\n", maxTypesLines), score.StatusParseError},
		"escaped name": {"=== \x01 ===\n", score.StatusParseError},
		"long section": {"=== " + strings.Repeat("a", maxSectionLine) + " ===\n", score.StatusParseError},
	} {
		root, dir := t.TempDir(), t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "compiler"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "compiler", "a.types"), []byte(head+tc.body), 0o644); err != nil {
			t.Fatal(err)
		}
		ba := &baselinesAnswerer{dir: dir, roots: map[string]string{"compiler": root}}
		o, err := ba.answer("compiler", &reference.TestInput{Test: "compiler/a"}, nil)
		if err != nil || o.Status != tc.want {
			t.Errorf("%s: %+v, %v", name, o, err)
		}
	}
}
