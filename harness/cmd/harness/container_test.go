package main

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ericsssan/ts-conformance/harness/internal/adapter"
	"github.com/ericsssan/ts-conformance/harness/internal/corpus"
	"github.com/ericsssan/ts-conformance/harness/internal/lock"
	"github.com/ericsssan/ts-conformance/harness/internal/runner"
)

// TestBaselinesContainerSIGTERM: a SIGTERM during the tool's run exits 143
// with the container removed. The runtime is a script whose rm is slow, so
// the main path finishes long before the signal handler. The test runs
// itself as the harness process.
func TestBaselinesContainerSIGTERM(t *testing.T) {
	roots := map[string]string{"compiler": ""}
	if dir := os.Getenv("TS_CONFORMANCE_SIGTERM_DIR"); dir != "" {
		c := &runner.Container{Runtime: "docker", Image: "x", MemoryBytes: 1, DiskBytes: 1, Pids: 1}
		co := &corpus.Corpus{Lock: &lock.Lock{}, TestsDir: dir}
		runBaselinesContainer(&adapter.Adapter{Name: "fake", Run: []string{"/bin/tool"}}, c, co, roots)
		os.Exit(1)
	}
	dir := t.TempDir()
	running, removed := filepath.Join(dir, "running"), filepath.Join(dir, "removed")
	script := `#!/bin/sh
case "$*" in
*"/usr/bin/find /out"*) exit 0 ;;
run*) : > '` + running + `'; exec sleep 30 ;;
rm*) sleep 1; echo "$@" >> '` + removed + `' ;;
inspect*) echo false ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestBaselinesContainerSIGTERM$")
	cmd.Env = append(os.Environ(), "TS_CONFORMANCE_SIGTERM_DIR="+dir, "TMPDIR="+dir,
		"PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(running); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the tool did not start")
		}
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	var exit *exec.ExitError
	if err := cmd.Wait(); !errors.As(err, &exit) || exit.ExitCode() != 143 {
		t.Errorf("exit: %v, want status 143", err)
	}
	if b, _ := os.ReadFile(removed); !strings.Contains(string(b), "rm --force ts-conformance-") {
		t.Errorf("the container was not removed: %q", b)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "ts-conformance-baselines-*")); left != nil {
		t.Errorf("left %v", left)
	}
}

// TestBaselinesContainerCleanup: the harness can remove its temporary
// directory after a tool took away the permissions of directories it made.
// It needs docker or podman; see TestContainerSandbox.
func TestBaselinesContainerCleanup(t *testing.T) {
	if os.Getenv("TS_CONFORMANCE_CONTAINER_TEST") == "" {
		t.Skip("set TS_CONFORMANCE_CONTAINER_TEST=1 to run (needs docker or podman)")
	}
	rt := runner.Available()
	if rt == "" {
		t.Fatal("TS_CONFORMANCE_CONTAINER_TEST is set but no docker or podman server answers")
	}
	tests := t.TempDir()
	if err := os.Mkdir(filepath.Join(tests, "tests"), 0o755); err != nil {
		t.Fatal(err)
	}
	c := &runner.Container{Runtime: rt, Image: "docker.io/library/alpine@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc", MemoryBytes: 64 << 20, DiskBytes: 1 << 20, Pids: 32}
	// Nested below a suite directory and beside them, each not empty; and an
	// attempt to move a suite directory away.
	ad := &adapter.Adapter{Name: "fake", Run: []string{"/bin/sh", "-c", `cd /out &&
mkdir -p compiler/d/e other/d && echo x > compiler/d/e/f && echo x > other/d/f &&
echo x > compiler/a.types && ! mv compiler moved &&
chmod 000 compiler/d/e compiler/d other/d other`}}
	b, err := runBaselinesContainer(ad, c, &corpus.Corpus{Lock: &lock.Lock{}, TestsDir: tests}, map[string]string{"compiler": ""})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(b.dir, "compiler", "a.types")); err != nil {
		t.Error(err)
	}
	b.close()
	if _, err := os.Lstat(b.tmp); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s was left behind: %v", b.tmp, err)
	}
}
