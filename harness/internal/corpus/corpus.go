// Package corpus fetches the pinned TypeScript corpus into a cache directory
// outside the repository and knows where each layout keeps its files.
//
// Only the baseline and test-case directories are checked out, from a
// shallow (depth 1), blobless, sparse fetch of exactly the pinned commit, so
// the full TypeScript history is never cloned. A completed checkout is
// stamped and reused on later runs.
package corpus

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/ericsssan/ts-conformance/harness/internal/lock"
)

const (
	remote    = "https://github.com/microsoft/TypeScript.git"
	gitlink   = "tsc/_submodules/TypeScript"
	stampName = ".ts-conformance-checkout"
)

// Paths says where the files of one suite live inside the fetched corpus.
type Paths struct {
	// BaselineDir holds <variant>.types and <variant>.errors.txt (flat).
	BaselineDir string
	// TestsRoot is the directory the `//// [tests/cases/...] ////` header
	// of a baseline is relative to.
	TestsRoot string
}

// Corpus is a fetched pin.
type Corpus struct {
	Lock     *lock.Lock
	MainDir  string // checkout of typescript_commit
	TestsDir string // checkout holding tests/cases (MainDir/tsc/testdata when promoted)
}

// CacheRoot returns $TS_CONFORMANCE_CACHE, else $XDG_CACHE_HOME/ts-conformance,
// else ~/.cache/ts-conformance.
func CacheRoot() (string, error) {
	if d := os.Getenv("TS_CONFORMANCE_CACHE"); d != "" {
		return d, nil
	}
	if d := os.Getenv("XDG_CACHE_HOME"); d != "" {
		return filepath.Join(d, "ts-conformance"), nil
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, ".cache", "ts-conformance"), nil
}

// MainPatterns and TestPatterns are the sparse-checkout patterns (non-cone,
// gitignore syntax) for each checkout.
func MainPatterns(l *lock.Lock) []string {
	// TypeScript's license and notice ship with the archives.
	p := []string{"/" + LicenseTxt, "/" + NoticeTxt}
	base := "/tsc/testdata/baselines/reference/"
	if l.Layout == lock.LayoutSubmodule {
		base += "submodule/"
	}
	for _, s := range l.Suites {
		p = append(p, base+s+"/*.types", base+s+"/*.errors.txt")
		if l.Layout == lock.LayoutPromoted {
			p = append(p, "/tsc/testdata/tests/cases/"+s+"/")
		}
	}
	if l.Layout == lock.LayoutPromoted {
		p = append(p, "/tsc/testdata/tests/lib/")
	}
	// The lib files mounted into the sandbox.
	return append(p, "/"+libDir+"/*.d.ts")
}

func TestPatterns(l *lock.Lock) []string {
	var p []string
	for _, s := range l.Suites {
		p = append(p, "/tests/cases/"+s+"/")
	}
	// The libraries tests reference as /.lib/, which checkers' own test
	// runners read.
	return append(p, "/tests/lib/")
}

// Dirs returns where the checkouts for a lock live under cacheRoot.
func Dirs(l *lock.Lock, cacheRoot string) (mainDir, testsDir string) {
	mainDir = filepath.Join(cacheRoot, "typescript", l.Commit)
	if l.Layout == lock.LayoutSubmodule {
		return mainDir, filepath.Join(cacheRoot, "typescript", l.SubmoduleCommit)
	}
	return mainDir, filepath.Join(mainDir, "tsc", "testdata")
}

// SuitePaths returns the directories for one suite.
func (c *Corpus) SuitePaths(suite string) Paths {
	base := filepath.Join(c.MainDir, "tsc", "testdata", "baselines", "reference")
	if c.Lock.Layout == lock.LayoutSubmodule {
		base = filepath.Join(base, "submodule")
	}
	return Paths{BaselineDir: filepath.Join(base, suite), TestsRoot: c.TestsDir}
}

// Open returns the corpus for l under cacheRoot without fetching. It fails if
// a checkout is missing or incomplete.
func Open(l *lock.Lock, cacheRoot string) (*Corpus, error) {
	if err := checkRoot(cacheRoot); err != nil {
		return nil, err
	}
	mainDir, testsDir := Dirs(l, cacheRoot)
	if !stamped(mainDir, l.Commit, MainPatterns(l)) {
		return nil, fmt.Errorf("corpus %s not fetched in %s (run `harness fetch`)", l.Tag, mainDir)
	}
	if err := verify(mainDir, l.Commit); err != nil {
		return nil, err
	}
	if l.Layout == lock.LayoutSubmodule {
		if !stamped(testsDir, l.SubmoduleCommit, TestPatterns(l)) {
			return nil, fmt.Errorf("test cases %s not fetched in %s (run `harness fetch`)", l.SubmoduleCommit, testsDir)
		}
		if err := verify(testsDir, l.SubmoduleCommit); err != nil {
			return nil, err
		}
	}
	return &Corpus{Lock: l, MainDir: mainDir, TestsDir: testsDir}, nil
}

// checkRoot refuses a cache root that is missing, a symlink, not a
// directory, not owned by the current user, or writable by group or others:
// anyone who can write there can change what the harness reads as the
// reference. Group and other read is allowed: the corpus is public data.
func checkRoot(root string) error {
	fi, err := os.Lstat(root)
	if err != nil {
		return fmt.Errorf("cache root: %w", err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("cache root %s is a symlink; point TS_CONFORMANCE_CACHE at the real directory", root)
	}
	if !fi.IsDir() {
		return fmt.Errorf("cache root %s is not a directory", root)
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("cache root %s is writable by group or others (mode %v)", root, fi.Mode().Perm())
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return fmt.Errorf("cache root %s is owned by uid %d, not %d", root, st.Uid, os.Getuid())
	}
	return nil
}

// verify checks a reused checkout: HEAD is the pin and the worktree has no
// changes, staged, unstaged, untracked or ignored.
func verify(dir, commit string) error {
	if err := checkGitConfig(dir); err != nil {
		return err
	}
	head, err := git(dir, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if strings.TrimSpace(head) != commit {
		return fmt.Errorf("%s: HEAD is %s, want %s (delete it and run `harness fetch`)", dir, strings.TrimSpace(head), commit)
	}
	st, err := git(dir, "status", "--porcelain", "--untracked-files=all", "--ignored")
	if err != nil {
		return err
	}
	if st != "" {
		return fmt.Errorf("%s: worktree is not clean (delete it and run `harness fetch`):\n%s", dir, firstLines(st, 5))
	}
	return nil
}

func firstLines(s string, n int) string {
	l := strings.SplitN(s, "\n", n+1)
	if len(l) > n {
		l = append(l[:n], "...")
	}
	return strings.Join(l, "\n")
}

// Fetch makes sure the pinned corpus is checked out under cacheRoot, reusing
// existing checkouts, and returns it. log receives one line per action.
func Fetch(l *lock.Lock, cacheRoot string, log func(string)) (*Corpus, error) {
	if err := os.MkdirAll(cacheRoot, 0o700); err != nil {
		return nil, err
	}
	if err := checkRoot(cacheRoot); err != nil {
		return nil, err
	}
	mainDir, testsDir := Dirs(l, cacheRoot)
	if err := ensure(mainDir, l.Commit, MainPatterns(l), log); err != nil {
		return nil, err
	}
	if l.Layout == lock.LayoutSubmodule {
		got, err := git(mainDir, "ls-tree", l.Commit, gitlink)
		if err != nil {
			return nil, err
		}
		f := strings.Fields(got)
		if len(f) < 3 || f[1] != "commit" || f[2] != l.SubmoduleCommit {
			return nil, fmt.Errorf("gitlink %s at %s is %q, corpus.lock says %s", gitlink, l.Commit, strings.TrimSpace(got), l.SubmoduleCommit)
		}
		if err := ensure(testsDir, l.SubmoduleCommit, TestPatterns(l), log); err != nil {
			return nil, err
		}
	}
	return Open(l, cacheRoot)
}

func stampText(commit string, patterns []string) string {
	return commit + "\n" + strings.Join(patterns, "\n") + "\n"
}

func stamped(dir, commit string, patterns []string) bool {
	b, err := os.ReadFile(filepath.Join(dir, ".git", stampName))
	return err == nil && string(b) == stampText(commit, patterns)
}

func ensure(dir, commit string, patterns []string, log func(string)) error {
	if stamped(dir, commit, patterns) {
		if err := verify(dir, commit); err != nil {
			return err
		}
		log("reusing " + dir)
		return nil
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		if err := checkGitConfig(dir); err != nil {
			return err
		}
	} else {
		log("init " + dir)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	// Each of these may be repeated, so an interrupted setup is completed.
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "remote.origin.url", remote},
		{"config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*"},
		{"config", "extensions.partialClone", "origin"},
		{"config", "remote.origin.promisor", "true"},
		{"config", "remote.origin.partialclonefilter", "blob:none"},
	} {
		if _, err := git(dir, args...); err != nil {
			return err
		}
	}
	have, err := fetchedShallow(dir, commit)
	if err != nil {
		return err
	}
	if !have {
		log("fetch " + commit + " (depth 1, blob:none)")
		if err := gitNetwork(dir, log, "fetch", "-q", "--depth", "1", "--filter=blob:none", "--no-tags", "origin", commit); err != nil {
			return err
		}
	}
	// In a partly filled checkout this updates the worktree, which can
	// download blobs, as the checkout does.
	args := append([]string{"sparse-checkout", "set", "--no-cone"}, patterns...)
	if err := gitNetwork(dir, log, args...); err != nil {
		return err
	}
	log("checkout " + commit)
	if err := gitNetwork(dir, log, "-c", "checkout.workers=4", "checkout", "-q", "--detach", commit); err != nil {
		return err
	}
	head, err := git(dir, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if strings.TrimSpace(head) != commit {
		return fmt.Errorf("%s: HEAD is %s, want %s", dir, strings.TrimSpace(head), commit)
	}
	return os.WriteFile(filepath.Join(dir, ".git", stampName), []byte(stampText(commit, patterns)), 0o600)
}

// fetchedShallow reports whether a depth 1 fetch of commit has completed in
// dir: git then lists the commit in .git/shallow. The file is read directly
// because in a partial clone a git command that looks up a missing commit
// may download it, with its history. GIT_NO_LAZY_FETCH prevents that only in
// git versions that know it.
func fetchedShallow(dir, commit string) (bool, error) {
	b, err := os.ReadFile(filepath.Join(dir, ".git", "shallow"))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return slices.Contains(strings.Fields(string(b)), commit), err
}

// gitHardening keeps repository, global and system configuration from
// running code or reaching other hosts: no hooks, no fsmonitor command, and
// only https transport.
var gitHardening = []string{
	"-c", "core.hooksPath=/dev/null",
	"-c", "core.fsmonitor=",
	"-c", "protocol.allow=never",
	"-c", "protocol.https.allow=always",
}

// gitEnv is the caller's environment without any GIT_* variable (GIT_DIR,
// GIT_CONFIG_COUNT/KEY_n/VALUE_n, GIT_CONFIG_PARAMETERS, GIT_EXEC_PATH,
// GIT_SSH_COMMAND, ...), plus the harness's own.
func gitEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			env = append(env, kv)
		}
	}
	return append(env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0")
}

// allowedConfig are the only repository config keys a checkout may have:
// what `git init`, `harness fetch` and `git sparse-checkout` write. A key's
// value must be one of the listed values; nil allows any value (booleans
// that change nothing outside the checkout, and the fetch refspec). Every
// other key is refused, so a new git setting that runs a command or points
// git elsewhere (core.worktree, filter drivers, include.path, ...) cannot
// slip past a list of known-bad keys.
var allowedConfig = map[string][]string{
	"core.repositoryformatversion":     {"0", "1"},
	"core.filemode":                    nil,
	"core.bare":                        {"false"},
	"core.logallrefupdates":            nil,
	"core.ignorecase":                  nil,
	"core.precomposeunicode":           nil,
	"core.symlinks":                    nil,
	"core.sparsecheckout":              {"true"},
	"core.sparsecheckoutcone":          {"false"},
	"remote.origin.url":                {remote},
	"remote.origin.fetch":              nil,
	"remote.origin.promisor":           {"true"},
	"remote.origin.partialclonefilter": {"blob:none"},
	"extensions.partialclone":          {"origin"},
	"extensions.worktreeconfig":        {"true"},
	"extensions.objectformat":          {"sha1"},
}

// checkGitConfig refuses a checkout whose .git/config (or
// config.worktree) has a key outside allowedConfig or a value it does not
// list, such as an origin other than TypeScript's.
// The files are read by `git config --file --no-includes`, which runs no
// driver and follows no include.
func checkGitConfig(dir string) error {
	for _, name := range []string{"config", "config.worktree"} {
		p := filepath.Join(dir, ".git", name)
		fi, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) && name == "config.worktree" {
			continue
		}
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file", p)
		}
		out, err := gitIn(os.TempDir(), "config", "--file", p, "--no-includes", "--list")
		if err != nil {
			return err
		}
		for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
			if line == "" {
				continue
			}
			key, val, _ := strings.Cut(line, "=")
			key = strings.ToLower(key)
			vals, ok := allowedConfig[key]
			if !ok {
				return fmt.Errorf("%s sets %s, which the harness does not allow (delete %s and run `harness fetch`)", p, key, dir)
			}
			if vals != nil && !slices.Contains(vals, val) {
				return fmt.Errorf("%s sets %s = %q, which the harness does not allow (want one of %q; delete %s and run `harness fetch`)", p, key, val, vals, dir)
			}
		}
	}
	return nil
}

// gitBytes runs git and returns its stdout, refusing more than max bytes.
func gitBytes(dir string, max int, args ...string) ([]byte, error) {
	out, err := gitIn(dir, args...)
	if err != nil {
		return nil, err
	}
	if len(out) > max {
		return nil, fmt.Errorf("git %s: output over %d bytes", strings.Join(args, " "), max)
	}
	return []byte(out), nil
}

func git(dir string, args ...string) (string, error) {
	return gitIn(dir, args...)
}

func gitIn(dir string, args ...string) (string, error) {
	cmd := gitCmd(dir, args...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", gitError(dir, args, err, errb.String())
	}
	return out.String(), nil
}

func gitCmd(dir string, args ...string) *exec.Cmd {
	cmd := exec.Command("git", append(append([]string{}, gitHardening...), args...)...)
	cmd.Dir = dir
	cmd.Env = gitEnv()
	return cmd
}

func gitError(dir string, args []string, err error, stderr string) error {
	err = fmt.Errorf("git %s (in %s): %w", strings.Join(args, " "), dir, err)
	if stderr = strings.TrimSpace(stderr); stderr != "" {
		err = fmt.Errorf("%w: %s", err, stderr)
	}
	return err
}

// limits bound a git command that uses the network.
type limits struct {
	attempts int
	timeout  time.Duration // of one attempt
	grace    time.Duration // from SIGTERM, on which git removes its lock files, to SIGKILL
	pause    time.Duration // between attempts
}

// network is a variable so that tests can shorten it.
var network = limits{attempts: 3, timeout: 4 * time.Minute, grace: 5 * time.Second, pause: 5 * time.Second}

var errInterrupted = errors.New("interrupted")

// gitNetwork runs a git command that may download, and repeats it when it
// fails or exceeds the time limit. The command must be safe to repeat in dir.
func gitNetwork(dir string, log func(string), args ...string) error {
	for n := 1; ; n++ {
		err := gitTimed(dir, network, args...)
		if err == nil || errors.Is(err, errInterrupted) {
			return err
		}
		if n == network.attempts {
			return fmt.Errorf("gave up after %d attempts: %w (run `harness fetch` again to resume, or delete %s to start over)", n, err, dir)
		}
		log(fmt.Sprintf("attempt %d of %d failed, next in %v: %v", n, network.attempts, network.pause, err))
		time.Sleep(network.pause)
	}
}

// gitTimed runs git in its own process group, so that the time limit also
// ends the transport helpers git starts. A signal to the harness does not
// reach that group, so it is passed on before the harness acts on it.
func gitTimed(dir string, lim limits, args ...string) error {
	cmd := gitCmd(dir, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var errb bytes.Buffer
	cmd.Stderr = &errb
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sig)
	if err := cmd.Start(); err != nil {
		return gitError(dir, args, err, "")
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	stop := func() {
		syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(lim.grace):
			syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-done
		}
	}
	timer := time.NewTimer(lim.timeout)
	defer timer.Stop()
	select {
	case err := <-done:
		if err != nil {
			return gitError(dir, args, err, errb.String())
		}
		return nil
	case <-timer.C:
		stop()
		return gitError(dir, args, fmt.Errorf("timed out after %v", lim.timeout), errb.String())
	case s := <-sig:
		stop()
		signal.Stop(sig)
		syscall.Kill(os.Getpid(), s.(syscall.Signal))
		time.Sleep(time.Second) // the signal ends the process, unless it is ignored
		return gitError(dir, args, errInterrupted, "")
	}
}

// libDir is where the pin keeps the lib .d.ts files tsgo bundles (both
// layouts).
const libDir = "tsc/internal/bundled/libs"

// LibFile is one lib file at the pin. GitBlob (the object id from the pinned
// tree) names its contents exactly; the runner mounts them from the pin
// (DESIGN.md 3.2).
type LibFile struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	GitBlob string `json:"git_blob"`
}

// LibFiles lists the lib files in the pinned commit's tree. It reads only
// the tree, which a blobless checkout has, so it needs no fetch.
func (c *Corpus) LibFiles() ([]LibFile, error) {
	out, err := git(c.MainDir, "ls-tree", "--full-tree", c.Lock.Commit, libDir+"/")
	if err != nil {
		return nil, err
	}
	var libs []LibFile
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		meta, p, ok := strings.Cut(line, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 3 || f[1] != "blob" || !strings.HasSuffix(p, ".d.ts") {
			continue
		}
		libs = append(libs, LibFile{Name: strings.TrimPrefix(p, libDir+"/"), Path: p, GitBlob: f[2]})
	}
	if len(libs) == 0 {
		return nil, fmt.Errorf("no lib files under %s at %s", libDir, c.Lock.Commit)
	}
	return libs, nil
}

// LibContents returns the lib files of the pinned commit by name, read from
// their blobs, not the working tree.
func (c *Corpus) LibContents() (map[string][]byte, error) {
	libs, err := c.LibFiles()
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	for _, l := range libs {
		b, err := gitBytes(c.MainDir, 16<<20, "cat-file", "blob", l.GitBlob)
		if err != nil {
			return nil, err
		}
		out[l.Name] = b
	}
	return out, nil
}

// The license and notice files at the root of the pinned tree.
const (
	LicenseTxt = "LICENSE.txt"
	NoticeTxt  = "ThirdPartyNoticeText.txt"
)

// LicenseFiles returns TypeScript's LICENSE.txt and ThirdPartyNoticeText.txt
// from the blobs of the pinned commit (not the working tree), which the archives redistribute. In the
// submodule layout the test cases come from another tree; its two files
// must be the same blobs, so one copy covers both.
func (c *Corpus) LicenseFiles() (map[string][]byte, error) {
	out := map[string][]byte{}
	for _, n := range []string{LicenseTxt, NoticeTxt} {
		if c.Lock.Layout == lock.LayoutSubmodule {
			a, err := git(c.MainDir, "rev-parse", c.Lock.Commit+":"+n)
			if err != nil {
				return nil, err
			}
			b, err := git(c.TestsDir, "rev-parse", c.Lock.SubmoduleCommit+":"+n)
			if err != nil {
				return nil, err
			}
			if a != b {
				return nil, fmt.Errorf("%s differs between %s and the test-case tree %s", n, c.Lock.Commit, c.Lock.SubmoduleCommit)
			}
		}
		// Read the blob of the pinned tree, not the working-tree file, so
		// an edited checkout cannot change what the archives carry.
		b, err := gitBytes(c.MainDir, 1<<20, "cat-file", "blob", c.Lock.Commit+":"+n)
		if err != nil {
			return nil, err
		}
		out[n] = b
	}
	return out, nil
}
