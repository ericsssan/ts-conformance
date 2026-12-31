package corpus

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ericsssan/ts-conformance/harness/internal/lock"
)

// fakeRemote makes a local repository with both pins of a submodule-layout
// lock, each with a parent, and puts a git wrapper first on PATH that sends
// the harness's https remote to it. While the file <stall>/<subcommand>
// exists the wrapper hangs on that subcommand instead, ignores SIGTERM and
// writes the pid of a child to <stall>/pid.
func fakeRemote(t *testing.T) (l *lock.Lock, stall string) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		out, err := git(src, append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}
	write := func(p, s string) {
		t.Helper()
		p = filepath.Join(src, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-q")
	run("config", "uploadpack.allowFilter", "true")
	run("config", "uploadpack.allowAnySHA1InWant", "true")
	write("tests/cases/compiler/t.ts", "let x = 0;\n")
	run("add", "-A")
	run("commit", "-q", "-m", "tests, parent")
	write("tests/cases/compiler/t.ts", "let x = 1;\n")
	run("add", "-A")
	run("commit", "-q", "-m", "tests")
	l = &lock.Lock{Tag: "v7.0-test", Layout: lock.LayoutSubmodule, Suites: []string{"compiler"}, SubmoduleCommit: run("rev-parse", "HEAD")}
	write("tsc/testdata/baselines/reference/submodule/compiler/t.types", "types\n")
	run("add", "-A")
	run("update-index", "--add", "--cacheinfo", "160000,"+l.SubmoduleCommit+","+gitlink)
	run("commit", "-q", "-m", "main")
	l.Commit = run("rev-parse", "HEAD")

	bin := t.TempDir()
	stall = t.TempDir()
	script := `#!/bin/sh
for a in "$@"; do
	case $a in fetch | checkout)
		if [ -e '` + stall + `'/$a ]; then
			trap '' TERM
			sleep 60 &
			echo $! >'` + stall + `/pid'
			wait
		fi ;;
	esac
done
export GIT_CONFIG_COUNT=2
export GIT_CONFIG_KEY_0='url.file://` + src + `.insteadOf' GIT_CONFIG_VALUE_0='` + remote + `'
export GIT_CONFIG_KEY_1=protocol.file.allow GIT_CONFIG_VALUE_1=always
exec '` + real + `' "$@"
`
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return l, stall
}

func cacheDir(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	return root
}

func checkShallow(t *testing.T, l *lock.Lock, root string) {
	t.Helper()
	mainDir, testsDir := Dirs(l, root)
	for _, dir := range []string{mainDir, testsDir} {
		if n, err := git(dir, "rev-list", "--count", "HEAD"); err != nil || strings.TrimSpace(n) != "1" {
			t.Errorf("%s: %q commits, %v", dir, n, err)
		}
		if s, err := git(dir, "rev-parse", "--is-shallow-repository"); err != nil || strings.TrimSpace(s) != "true" {
			t.Errorf("%s: shallow %q, %v", dir, s, err)
		}
	}
	if b, err := os.ReadFile(filepath.Join(testsDir, "tests/cases/compiler/t.ts")); err != nil || string(b) != "let x = 1;\n" {
		t.Errorf("test case %q, %v", b, err)
	}
}

func fetchLine(commit string) string { return "fetch " + commit + " (depth 1, blob:none)" }

func TestFetchIsShallow(t *testing.T) {
	l, _ := fakeRemote(t)
	root := cacheDir(t)
	var lines []string
	log := func(s string) { lines = append(lines, s) }
	if _, err := Fetch(l, root, log); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{l.Commit, l.SubmoduleCommit} {
		if !slices.Contains(lines, fetchLine(c)) {
			t.Errorf("no depth 1 fetch of %s: %q", c, lines)
		}
	}
	checkShallow(t, l, root)

	lines = nil
	if _, err := Fetch(l, root, log); err != nil {
		t.Fatal(err)
	}
	mainDir, testsDir := Dirs(l, root)
	if want := []string{"reusing " + mainDir, "reusing " + testsDir}; !slices.Equal(lines, want) {
		t.Errorf("second fetch: %q", lines)
	}
}

// stalledChild returns the pid of the child of the hanging git.
func stalledChild(t *testing.T, stall string) int {
	t.Helper()
	for i := 0; i < 500; i++ {
		b, _ := os.ReadFile(filepath.Join(stall, "pid"))
		if s, ok := strings.CutSuffix(string(b), "\n"); ok {
			pid, err := strconv.Atoi(s)
			if err != nil {
				t.Fatal(err)
			}
			return pid
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("git did not start")
	return 0
}

func checkGone(t *testing.T, pid int) {
	t.Helper()
	for i := 0; syscall.Kill(pid, 0) == nil; i++ {
		if i == 500 {
			t.Fatalf("child %d of git is still running", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestFetchStalled: a command that hangs is ended with its children and
// repeated, the last failure is reported, and a later fetch resumes.
func TestFetchStalled(t *testing.T) {
	old := network
	t.Cleanup(func() { network = old })
	long := limits{attempts: 2, timeout: time.Minute, grace: 50 * time.Millisecond, pause: time.Millisecond}
	short := long
	short.timeout = time.Second
	for _, sub := range []string{"fetch", "checkout"} {
		t.Run(sub, func(t *testing.T) {
			l, stall := fakeRemote(t)
			root := cacheDir(t)
			marker := filepath.Join(stall, sub)
			if err := os.WriteFile(marker, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			// Only the command that hangs gets the short limit.
			var lines []string
			log := func(s string) {
				lines = append(lines, s)
				if strings.HasPrefix(s, sub+" ") {
					network = short
				}
			}
			network = long
			_, err := Fetch(l, root, log)
			if err == nil || !strings.Contains(err.Error(), "gave up after 2 attempts") || !strings.Contains(err.Error(), "timed out after 1s") {
				t.Fatalf("stalled %s: %v", sub, err)
			}
			checkGone(t, stalledChild(t, stall))

			// The stall ends after the first attempt of the next fetch.
			lines = nil
			network = long
			if _, err := Fetch(l, root, func(s string) {
				log(s)
				if strings.HasPrefix(s, "attempt 1 of 2 failed") {
					os.Remove(marker)
					network = long
				}
			}); err != nil {
				t.Fatalf("resume: %v", err)
			}
			if !slices.ContainsFunc(lines, func(s string) bool { return strings.HasPrefix(s, "attempt 1 of 2 failed") }) {
				t.Errorf("no retry: %q", lines)
			}
			// A completed fetch is not repeated.
			if got := slices.Contains(lines, fetchLine(l.Commit)); got != (sub == "fetch") {
				t.Errorf("fetch line on resume %v: %q", got, lines)
			}
			checkShallow(t, l, root)
		})
	}
}

// TestFetchInterrupted: SIGINT ends the harness and the git it started, and
// a later fetch resumes. The test binary runs itself as the harness.
func TestFetchInterrupted(t *testing.T) {
	const env = "TS_CONFORMANCE_TEST_INTERRUPT"
	if v := os.Getenv(env); v != "" {
		f := strings.Split(v, "\n")
		network.grace = 50 * time.Millisecond
		_, err := Fetch(&lock.Lock{Tag: "v7.0-test", Layout: lock.LayoutSubmodule, Suites: []string{"compiler"}, Commit: f[0], SubmoduleCommit: f[1]}, f[2], func(string) {})
		t.Fatalf("not interrupted: %v", err)
	}
	l, stall := fakeRemote(t)
	root := cacheDir(t)
	marker := filepath.Join(stall, "checkout")
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestFetchInterrupted$", "-test.timeout=1m")
	cmd.Env = append(os.Environ(), env+"="+l.Commit+"\n"+l.SubmoduleCommit+"\n"+root)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := stalledChild(t, stall)
	cmd.Process.Signal(os.Interrupt)
	cmd.Wait()
	if ws := cmd.ProcessState.Sys().(syscall.WaitStatus); !ws.Signaled() || ws.Signal() != syscall.SIGINT {
		t.Errorf("harness ended with %v, want SIGINT", cmd.ProcessState)
	}
	checkGone(t, pid)
	os.Remove(marker)
	if _, err := Fetch(l, root, func(string) {}); err != nil {
		t.Fatalf("resume: %v", err)
	}
	checkShallow(t, l, root)
}
