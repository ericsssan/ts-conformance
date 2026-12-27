package corpus

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ericsssan/ts-conformance/harness/internal/lock"
	"github.com/ericsssan/ts-conformance/harness/internal/reference"
)

const a, b = "1111111111111111111111111111111111111111", "2222222222222222222222222222222222222222"

func TestLayouts(t *testing.T) {
	sub := &lock.Lock{Tag: "v7.0.2", Commit: a, Layout: lock.LayoutSubmodule, SubmoduleCommit: b, Suites: []string{"compiler"}}
	pro := &lock.Lock{Tag: "v7.1-rc", Commit: a, Layout: lock.LayoutPromoted, Suites: []string{"compiler"}}

	if got, want := MainPatterns(sub), []string{
		"/LICENSE.txt", "/ThirdPartyNoticeText.txt",
		"/tsc/testdata/baselines/reference/submodule/compiler/*.types",
		"/tsc/testdata/baselines/reference/submodule/compiler/*.errors.txt",
		"/tsc/internal/bundled/libs/*.d.ts",
	}; !reflect.DeepEqual(got, want) {
		t.Errorf("submodule main patterns %v", got)
	}
	if got, want := TestPatterns(sub), []string{"/tests/cases/compiler/", "/tests/lib/"}; !reflect.DeepEqual(got, want) {
		t.Errorf("submodule test patterns %v", got)
	}
	if got, want := MainPatterns(pro), []string{
		"/LICENSE.txt", "/ThirdPartyNoticeText.txt",
		"/tsc/testdata/baselines/reference/compiler/*.types",
		"/tsc/testdata/baselines/reference/compiler/*.errors.txt",
		"/tsc/testdata/tests/cases/compiler/",
		"/tsc/testdata/tests/lib/",
		"/tsc/internal/bundled/libs/*.d.ts",
	}; !reflect.DeepEqual(got, want) {
		t.Errorf("promoted main patterns %v", got)
	}

	root := "/cache"
	m, ts := Dirs(sub, root)
	c := &Corpus{Lock: sub, MainDir: m, TestsDir: ts}
	if p := c.SuitePaths("compiler"); p.BaselineDir != filepath.Join(root, "typescript", a, "tsc/testdata/baselines/reference/submodule/compiler") ||
		p.TestsRoot != filepath.Join(root, "typescript", b) {
		t.Errorf("submodule paths %+v", p)
	}
	m, ts = Dirs(pro, root)
	c = &Corpus{Lock: pro, MainDir: m, TestsDir: ts}
	if p := c.SuitePaths("compiler"); p.BaselineDir != filepath.Join(root, "typescript", a, "tsc/testdata/baselines/reference/compiler") ||
		p.TestsRoot != filepath.Join(root, "typescript", a, "tsc/testdata") {
		t.Errorf("promoted paths %+v", p)
	}
}

// promotedTree makes a committed, stamped promoted-layout checkout under a
// fresh cache root and returns the lock for it.
func promotedTree(t *testing.T) (*lock.Lock, string) {
	t.Helper()
	root := t.TempDir()
	l := &lock.Lock{Tag: "v7.1-test", Layout: lock.LayoutPromoted, Suites: []string{"compiler"}}
	dir := filepath.Join(root, "typescript", "pending")
	files := map[string]string{
		"tsc/testdata/tests/cases/compiler/t.ts": "let x = 1;\n",
		"tsc/internal/bundled/libs/lib.d.ts":     "declare var x: number;\n",
		LicenseTxt:                               "Apache License\n",
		NoticeTxt:                                "notices\n",
		"tsc/testdata/baselines/reference/compiler/t.types": "//// [tests/cases/compiler/t.ts] ////\n\n=== t.ts ===\nlet x = 1;\n>x : number\n>1 : 1\n\n",
	}
	for p, s := range files {
		p = filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "-A"},
		{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "t"},
	} {
		if _, err := git(dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	head, err := git(dir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	l.Commit = strings.TrimSpace(head)
	mainDir, _ := Dirs(l, root)
	if err := os.Rename(dir, mainDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mainDir, ".git", stampName), []byte(stampText(l.Commit, MainPatterns(l))), 0o600); err != nil {
		t.Fatal(err)
	}
	return l, root
}

func TestOpenPromotedBuildSuite(t *testing.T) {
	l, root := promotedTree(t)
	c, err := Open(l, root)
	if err != nil {
		t.Fatal(err)
	}
	p := c.SuitePaths("compiler")
	sc, err := reference.BuildSuite("compiler", p.BaselineDir, p.TestsRoot, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if sc.BaselineFiles != 1 || sc.Entries != 2 || sc.Unanchored != 0 || sc.MissingTestFile != 0 || sc.MisalignedSections != 0 {
		t.Errorf("counts %+v", sc)
	}
}

func TestOpenRefusesDirtyOrMovedCheckout(t *testing.T) {
	l, root := promotedTree(t)
	mainDir, _ := Dirs(l, root)
	f := filepath.Join(mainDir, "tsc/testdata/tests/cases/compiler/t.ts")
	if err := os.WriteFile(f, []byte("let x = 2;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(l, root); err == nil || !strings.Contains(err.Error(), "not clean") {
		t.Errorf("modified file: %v", err)
	}
	if _, err := git(mainDir, "checkout", "-q", "--", "."); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mainDir, "extra.ts"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(l, root); err == nil || !strings.Contains(err.Error(), "not clean") {
		t.Errorf("untracked file: %v", err)
	}
	if err := os.Remove(filepath.Join(mainDir, "extra.ts")); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(l, root); err != nil {
		t.Fatalf("clean again: %v", err)
	}
	// HEAD moved off the pin (stamp still says the pin).
	if _, err := git(mainDir, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "u"); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(l, root); err == nil || !strings.Contains(err.Error(), "HEAD is") {
		t.Errorf("moved HEAD: %v", err)
	}
}

func TestCheckRoot(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := checkRoot(root); err != nil {
		t.Errorf("0700: %v", err)
	}
	for _, m := range []os.FileMode{0o770, 0o707, 0o777} {
		if err := os.Chmod(root, m); err != nil {
			t.Fatal(err)
		}
		if err := checkRoot(root); err == nil {
			t.Errorf("mode %v accepted", m)
		}
	}
	os.Chmod(root, 0o700)
	if err := checkRoot(filepath.Join(root, "missing")); err == nil {
		t.Error("missing root accepted")
	}
}

func TestGitHardened(t *testing.T) {
	// A hook in the repository must not run.
	dir := t.TempDir()
	if _, err := git(dir, "init", "-q"); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "hook-ran")
	hook := filepath.Join(dir, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := git(dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "t"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("hook ran")
	}
	// Transports other than https are refused.
	if _, err := git(dir, "ls-remote", "file://"+dir); err == nil {
		t.Error("file:// transport allowed")
	}
}

func TestOpenRefusesRepoConfig(t *testing.T) {
	for _, extra := range []string{
		"[filter \"x\"]\n\tclean = touch /tmp/pwned\n",
		"[diff \"x\"]\n\ttextconv = cat\n",
		"[include]\n\tpath = /tmp/other\n",
		"[includeIf \"gitdir:/\"]\n\tpath = /tmp/other\n",
		"[core]\n\tfsmonitor = /bin/true\n",
		"[core]\n\tworktree = /elsewhere\n",
		"[core]\n\tbare = true\n",
		"[remote \"origin\"]\n\turl = https://example.invalid/x.git\n",
		"[newfeature]\n\tcommand = /bin/true\n",
	} {
		l, root := promotedTree(t)
		mainDir, _ := Dirs(l, root)
		cfg := filepath.Join(mainDir, ".git", "config")
		f, err := os.OpenFile(cfg, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		f.WriteString(extra)
		f.Close()
		if _, err := Open(l, root); err == nil || !strings.Contains(err.Error(), "does not allow") {
			t.Errorf("%q: %v", extra, err)
		}
	}
}

func TestOpenRefusesIgnoredFile(t *testing.T) {
	l, root := promotedTree(t)
	mainDir, _ := Dirs(l, root)
	if err := os.WriteFile(filepath.Join(mainDir, ".git", "info", "exclude"), []byte("*.dropped\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mainDir, "x.dropped"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(l, root); err == nil || !strings.Contains(err.Error(), "not clean") {
		t.Errorf("ignored file: %v", err)
	}
}

func TestGitEnvDropsGitVariables(t *testing.T) {
	t.Setenv("GIT_DIR", "/elsewhere")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_SSH_COMMAND", "evil")
	for _, kv := range gitEnv() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "GIT_") && k != "GIT_CONFIG_NOSYSTEM" && k != "GIT_CONFIG_GLOBAL" && k != "GIT_TERMINAL_PROMPT" {
			t.Errorf("%s passed through", kv)
		}
	}
	// And git really ignores the caller's GIT_DIR.
	l, root := promotedTree(t)
	if _, err := Open(l, root); err != nil {
		t.Errorf("with GIT_DIR set: %v", err)
	}
}

func TestCheckRootSymlink(t *testing.T) {
	dir := t.TempDir()
	os.Chmod(dir, 0o700)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if err := checkRoot(link); err == nil || !strings.Contains(err.Error(), "is a symlink") {
		t.Errorf("symlink root: %v", err)
	}
}

func TestLicenseFiles(t *testing.T) {
	l, root := promotedTree(t)
	c, err := Open(l, root)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.LicenseFiles()
	if err != nil || string(got[LicenseTxt]) != "Apache License\n" || string(got[NoticeTxt]) != "notices\n" {
		t.Errorf("%q %v", got, err)
	}
}

// TestLibContents: the lib files come from the pinned blobs, not the working
// tree.
func TestLibContents(t *testing.T) {
	l, root := promotedTree(t)
	c, err := Open(l, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c.MainDir, libDir, "lib.d.ts"), []byte("edited\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	libs, err := c.LibContents()
	if err != nil || len(libs) != 1 || string(libs["lib.d.ts"]) != "declare var x: number;\n" {
		t.Errorf("%q, %v", libs, err)
	}
}
