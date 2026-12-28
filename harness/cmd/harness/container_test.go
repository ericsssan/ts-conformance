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

// fakeRuntime puts a docker made of the shell script body first on PATH and
// temporary files under the returned directory.
func fakeRuntime(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", dir)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

func fakeBaselines(dir string) (*baselinesAnswerer, error) {
	return fakeBaselinesLogging(dir, false)
}

func fakeBaselinesLogging(dir string, noTestLog bool) (*baselinesAnswerer, error) {
	c := &runner.Container{Runtime: "docker", Image: "x", MemoryBytes: 1, DiskBytes: 1, Pids: 1}
	co := &corpus.Corpus{Lock: &lock.Lock{}, TestsDir: dir}
	return runBaselinesContainer(&adapter.Adapter{Name: "fake", Run: []string{"/bin/tool"}}, c, co, map[string]string{"compiler": ""}, map[string][]byte{"lib.d.ts": []byte("x\n")}, noTestLog)
}

// waitFile waits for a fake runtime to create path.
func waitFile(t *testing.T, path string) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("no %s", path)
		}
	}
}

// signalled runs the test named again as the harness process, sends it
// SIGTERM once the file ready exists and wants exit status 143.
func signalled(t *testing.T, name, ready string, env ...string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^"+name+"$")
	cmd.Env = append(os.Environ(), env...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	waitFile(t, ready)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	var exit *exec.ExitError
	if err := cmd.Wait(); !errors.As(err, &exit) || exit.ExitCode() != 143 {
		t.Errorf("exit: %v, want status 143", err)
	}
}

// TestBaselinesContainerSIGTERM: a SIGTERM during the tool's run, or while
// the harness is killing the finished container, exits 143 with the
// container removed. The runtime is a script whose slow call gives the main
// path time to race the signal handler. The test runs itself as the harness
// process.
func TestBaselinesContainerSIGTERM(t *testing.T) {
	if dir := os.Getenv("TS_CONFORMANCE_SIGTERM_DIR"); dir != "" {
		if b, err := fakeBaselines(dir); err == nil {
			b.close()
			b.stop()
		}
		os.Exit(1)
	}
	for name, tc := range map[string]struct{ run, kill, rm, ready string }{
		"during the run":  {run: `: > "$d/running"; exec sleep 30`, rm: "sleep 1", ready: "running"},
		"during the kill": {run: `: > "$out/compiler/a.types"`, kill: `: > "$d/killing"; sleep 2`, ready: "killing"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := fakeRuntime(t, `d=$(dirname "$0")
out=$(printf '%s\n' "$@" | sed -n 's/^type=bind,src=\(.*\),dst=\/out$/\1/p')
case "$*" in
*"/usr/bin/find /out"*) exit 0 ;;
run*) `+tc.run+` ;;
kill*) `+tc.kill+` ;;
rm*) `+tc.rm+`
	echo "$@" >> "$d/removed" ;;
inspect*) echo false ;;
esac
`)
			signalled(t, "TestBaselinesContainerSIGTERM", filepath.Join(dir, tc.ready), "TS_CONFORMANCE_SIGTERM_DIR="+dir)
			if b, _ := os.ReadFile(filepath.Join(dir, "removed")); !strings.Contains(string(b), "rm --force ts-conformance-") {
				t.Errorf("the container was not removed: %q", b)
			}
			if left, _ := filepath.Glob(filepath.Join(dir, "ts-conformance-baselines-*")); left != nil {
				t.Errorf("left %v", left)
			}
		})
	}
}

// TestBaselinesModes: a tool that takes the permissions of the output and
// suite directories away, which it can on hosts that map its user to the
// harness's, neither fails the run nor leaves the temporary directory. The
// runtime is a script that does so on the host.
func TestBaselinesModes(t *testing.T) {
	dir := fakeRuntime(t, `out=$(printf '%s\n' "$@" | sed -n 's/^type=bind,src=\(.*\),dst=\/out$/\1/p')
case "$*" in
*"/usr/bin/find /out"*) chmod -R u+rwx "$out/compiler/d" "$out/other" && rm -rf "$out/compiler/d" "$out/other" ;;
run*) mkdir -p "$out/compiler/d/e" "$out/other" && : > "$out/compiler/a.types" && : > "$out/compiler/d/e/f" && : > "$out/other/f" &&
	chmod 000 "$out/compiler/d/e" "$out/compiler/d" "$out/other" "$out/compiler" "$out" ;;
inspect*) echo false ;;
esac
`)
	b, err := fakeBaselines(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(b.dir, "compiler", "a.types")); err != nil {
		t.Error(err)
	}
	b.close()
	b.stop()
	if _, err := os.Lstat(b.tmp); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s was left behind: %v", b.tmp, err)
	}
}

// TestSuiteMounts: each suite directory is a mount point of its own, so the
// tool cannot move it.
func TestSuiteMounts(t *testing.T) {
	dir := fakeRuntime(t, `case "$*" in
*"/usr/bin/find /out"*) exit 0 ;;
run*) printf '%s\n' "$@" > "$(dirname "$0")/args"; exit 2 ;;
inspect*) echo false ;;
esac
`)
	if _, err := fakeBaselines(dir); err == nil {
		t.Fatal("exit 2 accepted")
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	if !strings.Contains(string(args), "/out/compiler,dst=/out/compiler\n") {
		t.Errorf("no suite mount in %s", args)
	}
}

// TestFinishRunSIGTERM: once a SIGTERM has arrived, during scoring or during
// the last cleanup, no summary is written.
func TestFinishRunSIGTERM(t *testing.T) {
	if dir := os.Getenv("TS_CONFORMANCE_FINISH_DIR"); dir != "" {
		block := func() {
			os.WriteFile(filepath.Join(dir, "ready"), nil, 0o600)
			time.Sleep(time.Second)
		}
		// The handler is slow, so the main path gets to the write first.
		stop := onSignal(func() { time.Sleep(3 * time.Second) })
		closeAnswerer := block
		if os.Getenv("TS_CONFORMANCE_FINISH_AT") == "scoring" {
			block()
			closeAnswerer = func() {}
		}
		finishRun(closeAnswerer, stop, dir, &RunSummary{}, &SelfCheck{}, &Counts{}, nil)
		os.Exit(1)
	}
	for _, at := range []string{"scoring", "cleanup"} {
		dir := t.TempDir()
		signalled(t, "TestFinishRunSIGTERM", filepath.Join(dir, "ready"), "TS_CONFORMANCE_FINISH_DIR="+dir, "TS_CONFORMANCE_FINISH_AT="+at)
		if left, _ := filepath.Glob(filepath.Join(dir, "summary.json*")); left != nil {
			t.Errorf("%s: wrote %v", at, left)
		}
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
	// Nested below a suite directory and beside them, each not empty; an
	// attempt to move a suite directory away; and one to take away the
	// permissions of the suite and output directories, which the tool's user
	// does not own on Linux but may on other hosts.
	ad := &adapter.Adapter{Name: "fake", Run: []string{"/bin/sh", "-c", `cd /out &&
[ "$(cat /pinned-lib/lib.d.ts)" = x ] && ! touch /pinned-lib/y && ! touch /pinned-lib/lib.d.ts &&
mkdir -p compiler/d/e other/d && echo x > compiler/d/e/f && echo x > other/d/f &&
echo x > compiler/a.types && ! mv compiler moved &&
chmod 000 compiler/d/e compiler/d other/d other && { chmod 000 compiler . || true; }`}}
	b, err := runBaselinesContainer(ad, c, &corpus.Corpus{Lock: &lock.Lock{}, TestsDir: tests}, map[string]string{"compiler": ""},
		map[string][]byte{"lib.d.ts": []byte("x\n")}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(b.dir, "compiler", "a.types")); err != nil {
		t.Error(err)
	}
	b.close()
	b.stop()
	if _, err := os.Lstat(b.tmp); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s was left behind: %v", b.tmp, err)
	}
}

// TestMountLibs: the lib files are written readable by any user, whatever
// the umask, and mounted read-only.
func TestMountLibs(t *testing.T) {
	old := syscall.Umask(0o077)
	defer syscall.Umask(old)
	c := &runner.Container{Runtime: "docker", Image: "x", MemoryBytes: 1, DiskBytes: 1, Pids: 1}
	dir := filepath.Join(t.TempDir(), "lib")
	if err := mountLibs(c, dir, map[string][]byte{"lib.d.ts": []byte("x")}); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]fs.FileMode{dir: 0o755, filepath.Join(dir, "lib.d.ts"): 0o644} {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: %v %v", p, fi.Mode(), err)
		}
	}
	args := strings.Join(c.RunArgs("n", []string{"a"}, nil), " ")
	if want := "type=bind,src=" + dir + ",dst=/pinned-lib,ro "; !strings.Contains(args, want) {
		t.Errorf("no %q in %s", want, args)
	}
}
