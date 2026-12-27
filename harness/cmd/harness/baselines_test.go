package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/ericsssan/ts-conformance/harness/internal/adapter"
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
