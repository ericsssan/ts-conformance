package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ericsssan/ts-conformance/harness/internal/adapter"
	"github.com/ericsssan/ts-conformance/harness/internal/config"
	"github.com/ericsssan/ts-conformance/harness/internal/corpus"
	"github.com/ericsssan/ts-conformance/harness/internal/lock"
	"github.com/ericsssan/ts-conformance/harness/internal/normalise"
	"github.com/ericsssan/ts-conformance/harness/internal/reference"
	"github.com/ericsssan/ts-conformance/harness/internal/runner"
	"github.com/ericsssan/ts-conformance/harness/internal/safetext"
	"github.com/ericsssan/ts-conformance/harness/internal/score"
)

// RunSummary is <out>/summary.json: one checker scored against the pin.
type RunSummary struct {
	Checker    string `json:"checker"`
	Repository string `json:"repository"`
	Kind       string `json:"kind"`
	// CheckerVersion is the release tag or commit of the checker measured:
	// adapter.toml's version, the pin for the tsgo row, else
	// --checker-version.
	CheckerVersion string `json:"checker_version"`
	// The repository files the run used: the sha256 of corpus.lock, of
	// harness.toml and of the adapter's directory.
	LockSHA256    string `json:"lock_sha256"`
	ConfigSHA256  string `json:"config_sha256"`
	AdapterSHA256 string `json:"adapter_sha256"`
	// The sha256 of the two reference archives rebuilt from what this run
	// scored. They equal corpus.lock's only for the whole pinned corpus.
	InputsSHA256  string `json:"inputs_sha256"`
	AnswersSHA256 string `json:"answers_sha256"`
	// EntriesSHA256 binds the optional local outcome file to this summary.
	EntriesSHA256 string `json:"entries_sha256,omitempty"`
	// Sandbox is "docker", "podman" or "local". Local results apply the
	// timeout and output caps only and are for debugging, not publication.
	Sandbox   string `json:"sandbox"`
	DebugOnly bool   `json:"debug_only"`
	// Image is the container image; ImagePin is "digest", or "unpinned"
	// when --unpinned-image allowed a tag (debugging only).
	Image             string         `json:"image,omitempty"`
	ImagePin          string         `json:"image_pin,omitempty"`
	Tag               string         `json:"typescript_tag"`
	Commit            string         `json:"typescript_commit"`
	ParserVersion     string         `json:"parser_version"`
	Summary           score.Summary  `json:"summary"`
	Tests             int            `json:"tests"`
	Statuses          map[string]int `json:"statuses"`
	PlaceholderAnswer int            `json:"placeholder_answers"`
	Restarts          int            `json:"restarts"`
	Aborted           string         `json:"aborted"`
	Partial           bool           `json:"partial"`
	// Sample is N of --sample: only about one test in N was sent and
	// scored. Such a run is partial.
	Sample int `json:"sample,omitempty"`
	// SelfCheckPassed is false when the harness check of this run failed.
	SelfCheckPassed bool  `json:"selfcheck_passed"`
	Seconds         int64 `json:"seconds"`
}

// libMount is where the pinned lib files are in the container, read-only.
// Not /lib, which belongs to the image.
const libMount = "/pinned-lib"

// mountLibs writes the pinned lib files into dir, which must not exist, and
// mounts it read-only into c. The container's user is not the harness's, so
// it gets read access whatever the umask.
func mountLibs(c *runner.Container, dir string, libs map[string][]byte) error {
	if err := os.Mkdir(dir, 0o755); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		return err
	}
	for name, data := range libs {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			return err
		}
		if err := os.Chmod(p, 0o644); err != nil {
			return err
		}
	}
	c.Mounts = append(c.Mounts, runner.Mount{Host: dir, Container: libMount})
	return c.Check()
}

// tsgoAdapter is the reference row that runs the pinned compiler through the
// protocol (DESIGN.md 4.4). A run of it is a check of the harness.
const tsgoAdapter = "tsgo"

// protocolSelfCheckFailures lists why the tsgo row fails: any answer that is
// not byte-equal to the reference, or more unanswered entries after excluding
// unanchored entries than corpus.lock allows. A filtered run skips the allowance.
func protocolSelfCheckFailures(s score.Summary, unanchored int, lim lock.SelfCheckLimits, partial bool) []string {
	var f []string
	a := s.All
	if a.Covered == 0 {
		f = append(f, "tsgo answered no query")
	}
	if a.Exact != a.Covered {
		f = append(f, fmt.Sprintf("tsgo gave %d answers that differ from the reference", a.Covered-a.Exact))
	}
	if declined := a.N - unanchored - a.Covered; !partial && declined > lim.MaxDeclined {
		f = append(f, fmt.Sprintf("tsgo left %d entries unanswered after excluding unanchored entries (limit %d)", declined, lim.MaxDeclined))
	}
	return f
}

// answerer answers the queries of one test variant.
type answerer interface {
	answer(suite string, in *reference.TestInput, qs []reference.Query) (*runner.Outcome, error)
	close()
}

// protocolAnswerer drives a protocol adapter through the runner.
type protocolAnswerer struct{ r *runner.Runner }

func (p *protocolAnswerer) close() { p.r.Close() }

func (p *protocolAnswerer) answer(_ string, in *reference.TestInput, qs []reference.Query) (*runner.Outcome, error) {
	req := &runner.Request{Test: in.Test, Options: in.Options, Symlinks: in.Symlinks, Files: []runner.File{}, Queries: []runner.Query{}}
	for _, f := range in.Files {
		req.Files = append(req.Files, runner.File{Name: f.Name, Text: f.Text})
	}
	for _, q := range qs {
		if q.Start == nil || q.End == nil || has(q.Flags, reference.FlagUnanchored) {
			continue // never sent; scored as declined
		}
		req.Queries = append(req.Queries, runner.Query{ID: q.ID, File: q.File, Start: *q.Start, End: *q.End, Line: q.Line, Text: q.Text})
	}
	return p.r.Run(req)
}

func has(flags []string, f string) bool {
	for _, x := range flags {
		if x == f {
			return true
		}
	}
	return false
}

// runSink receives the reference one variant at a time (types, then tests,
// then queries), asks the answerer and scores the answers. The self-check
// scorer sees the same stream.
type runSink struct {
	self         *selfScorer
	ans          answerer
	ad           *adapter.Adapter
	sc           *score.Scorer
	sum          *RunSummary
	pending      []reference.Record
	pendingSuite string
	input        *reference.TestInput
	logged       int
	abort        error
	// noTestLog logs no test name and no checker stderr.
	noTestLog bool
	// sample, when over 1, sends and scores only the tests sampled picks.
	sample int
	// arch, when set, hashes the reference stream as `harness archive` does.
	arch    *pinArchives
	entries *entryWriter
}

const (
	maxLoggedTests       = 50
	maxLoggedDetailBytes = 512
)

func (s *runSink) Put(name string, data []byte) error {
	if s.arch != nil {
		if err := s.arch.put(name, data); err != nil {
			return err
		}
	}
	if err := s.self.Put(name, data); err != nil {
		return err
	}
	switch {
	case strings.HasPrefix(name, "types/"):
		if err := s.flush(score.StatusCrash); err != nil {
			return err
		}
		// The reference names every answers file types/<suite>/<variant>.jsonl,
		// including baselines with no TestInput.
		suite, _, _ := strings.Cut(strings.TrimPrefix(name, "types/"), "/")
		recs, err := readJSONL[reference.Record](data)
		if err != nil {
			return fmt.Errorf("%s: %v", name, err)
		}
		s.pending, s.pendingSuite = recs, suite
	case strings.HasPrefix(name, "tests/"):
		var in reference.TestInput
		if err := json.Unmarshal(data, &in); err != nil {
			return fmt.Errorf("%s: %v", name, err)
		}
		s.input = &in
	case strings.HasPrefix(name, "queries/"):
		qs, err := readJSONL[reference.Query](data)
		if err != nil {
			return fmt.Errorf("%s: %v", name, err)
		}
		return s.run(qs)
	}
	return nil
}

func readJSONL[T any](data []byte) ([]T, error) {
	var out []T
	dec := json.NewDecoder(strings.NewReader(string(data)))
	for dec.More() {
		var v T
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// flush scores pending records that got no answers (a baseline without a
// test case), counting the test under status.
func (s *runSink) flush(status string) error {
	recs, suite := s.pending, s.pendingSuite
	if recs == nil {
		return nil
	}
	s.pending, s.input, s.pendingSuite = nil, nil, ""
	// Without a test case there is no name to sample by.
	if s.sample > 1 {
		return nil
	}
	s.sum.Tests++
	s.sum.Statuses[status]++
	for i := range recs {
		if err := s.scoreEntry(&recs[i], nil, suite); err != nil {
			return err
		}
	}
	return nil
}

func (s *runSink) scoreEntry(ref *reference.Record, answer *string, suite string) error {
	outcome := s.sc.AddInSuite(ref, answer, suite)
	if s.entries != nil {
		return s.entries.add(ref.ID, outcome)
	}
	return nil
}

func (s *runSink) run(qs []reference.Query) error {
	in, recs := s.input, s.pending
	refSuite := s.pendingSuite
	s.pending, s.input, s.pendingSuite = nil, nil, ""
	if in == nil {
		return errors.New("queries without a test input")
	}
	if !sampled(in.Test, s.sample) {
		return nil
	}
	suite, _, _ := strings.Cut(in.Test, "/")
	var o *runner.Outcome
	switch {
	case in.Status == score.StatusInvalidPath:
		o = &runner.Outcome{Status: score.StatusInvalidPath}
	case s.abort != nil:
		o = &runner.Outcome{Status: score.StatusCrash, Detail: "run aborted: " + s.abort.Error()}
	default:
		var err error
		o, err = s.ans.answer(suite, in, qs)
		if errors.Is(err, runner.ErrTooManyFailures) {
			s.abort = err
			s.sum.Aborted = err.Error()
			logf("harness run: " + err.Error() + "; the remaining tests are scored as no answers")
		} else if err != nil {
			return fmt.Errorf("%s: %w", in.Test, err)
		}
	}
	s.sum.Tests++
	s.sum.Statuses[o.Status]++
	if !s.noTestLog && (o.Status != score.StatusOK || len(o.Stderr) > 0) && s.logged < maxLoggedTests && o.Status != score.StatusInvalidPath && s.abort == nil {
		// Adapter output is untrusted: every line is quoted, so escapes
		// and `::` workflow commands never reach a terminal or CI log.
		s.logged++
		detail := o.Detail
		if len(detail) > maxLoggedDetailBytes {
			detail = detail[:maxLoggedDetailBytes-3] + "..."
		}
		logf(fmt.Sprintf("%s: %s %s", safetext.Quote(in.Test), o.Status, safetext.Quote(detail)))
		for _, l := range safetext.Lines(o.Stderr, 10) {
			logf("  stderr " + l)
		}
		if s.logged == maxLoggedTests {
			logf("harness run: no more per-test logs")
		}
	}
	for i := range recs {
		var t *string
		if a, ok := o.Answers[recs[i].ID]; ok && a.Type != nil {
			t = a.Type
			if s.ad.IsPlaceholder(*t) {
				s.sum.PlaceholderAnswer++
				t = nil
			}
		}
		if err := s.scoreEntry(&recs[i], t, refSuite); err != nil {
			return err
		}
	}
	return nil
}

// sampled reports whether --sample n keeps the test. It depends on the name
// alone, so the sample is the same in every run and for every checker.
func sampled(test string, n int) bool {
	if n <= 1 {
		return true
	}
	h := sha256.Sum256([]byte(test))
	return binary.BigEndian.Uint64(h[:8])%uint64(n) == 0
}

// sandboxFor picks the sandbox: a container when a runtime is available
// (or asked for), local only when asked for.
func sandboxFor(mode, runtime, image string, unpinned bool, ad *adapter.Adapter, build string, lim config.Limits) (runner.Sandbox, error) {
	switch mode {
	case "local":
		logf("harness run: LOCAL MODE: timeout and output caps only; no network, disk, process-count or filesystem isolation, and processes that leave the adapter's process group can outlive the run. Debugging only, never for publication.")
		return &runner.Local{}, nil
	case "container":
	default:
		return nil, fmt.Errorf("run: --sandbox must be container or local")
	}
	if runtime == "" {
		if runtime = runner.Available(); runtime == "" {
			return nil, errors.New("run: no docker or podman server answers; start one, or use --sandbox local for a debugging run")
		}
	}
	if image == "" {
		image = ad.Image
	}
	if image == "" {
		return nil, errors.New("run: no container image (set image in adapter.toml or pass --image)")
	}
	if !adapter.PinnedImage(image) {
		if !unpinned {
			return nil, fmt.Errorf("run: image %s is not pinned by digest (name@sha256:<64 hex>); pass --unpinned-image for a debugging run", safetext.Quote(image))
		}
		logf("harness run: image " + safetext.Quote(image) + " is not pinned by digest: debugging only")
	}
	runner.Sweep(runtime)
	c := &runner.Container{Runtime: runtime, Image: image, MemoryBytes: lim.MemoryBytes, DiskBytes: lim.DiskBytes, Pids: lim.Pids,
		Mounts: []runner.Mount{{Host: build, Container: "/adapter"}}}
	return c, c.Check()
}

func cmdRun(args []string) (runErr error) {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	var unpinned, noTestLog, entries, normaliserImpact bool
	var sample int
	var lockPath, configPath, out, filter, name, adaptersDir, buildDir, sandbox, runtime, image, baselines, version string
	fs.StringVar(&lockPath, "lock", "corpus.lock", "path to corpus.lock")
	fs.StringVar(&configPath, "config", "harness.toml", "path to harness.toml")
	fs.StringVar(&out, "out", "", "write summary.json and selfcheck.json here (must not exist or be empty)")
	fs.StringVar(&filter, "filter", "", "only baselines whose file name matches this glob (debugging; partial)")
	fs.IntVar(&sample, "sample", 1, "send and score only about one test in N, the same ones every run; the result is partial and not publishable")
	fs.BoolVar(&entries, "entries", false, "write per-entry outcomes for local run-diff")
	fs.BoolVar(&normaliserImpact, "normaliser-impact", false, "record which rules turned mismatches into matches in summary.json")
	fs.StringVar(&name, "adapter", "", "adapter name (adapters/<name>/adapter.toml)")
	fs.StringVar(&adaptersDir, "adapters", "adapters", "adapters directory")
	fs.StringVar(&buildDir, "build", "", "the adapter's build directory (holds what run names under {build})")
	fs.StringVar(&sandbox, "sandbox", "container", "container (docker or podman, DESIGN.md 3.2) or local (debugging only)")
	fs.StringVar(&runtime, "runtime", "", "docker or podman (default: the first that answers)")
	fs.StringVar(&image, "image", "", "container image (default: adapter.toml image)")
	fs.StringVar(&version, "checker-version", "", "release tag or commit of the checker in --build or --baselines, when adapter.toml does not pin it; a result without one is not publishable")
	fs.BoolVar(&noTestLog, "no-test-log", false, "log no test name, checker stderr or baselines tool output; a failed run logs how many tests ended with each status")
	fs.BoolVar(&unpinned, "unpinned-image", false, "accept an --image not pinned by digest (debugging only; recorded as unpinned)")
	fs.StringVar(&baselines, "baselines", "", "baselines adapters: a directory the checker already wrote <suite>/<variant>.types into; without it the harness runs the checker UNSANDBOXED on the host, debugging only, and only with an explicit --sandbox local")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || name == "" || out == "" {
		return errors.New("run: --adapter and --out are required")
	}
	if sample < 1 {
		return errors.New("run: --sample must be 1 or more")
	}
	repo, err := loadRepo(lockPath, configPath)
	if err != nil {
		return err
	}
	l, cfg := repo.lock, repo.config
	ad, err := adapter.Load(adaptersDir, name)
	if err != nil {
		return err
	}
	adapterSHA, err := dirSHA256(ad.Dir)
	if err != nil {
		return err
	}
	if version, err = checkerVersion(ad, l, version); err != nil {
		return err
	}
	claim, _, err := claimDir(out)
	if err != nil {
		return err
	}
	defer func() { runErr = errors.Join(runErr, releaseOutputClaim(claim)) }()
	out = filepath.Dir(claim.Name())
	c := &common{lock: l, config: cfg, filter: filter}
	co, err := openCorpus(c)
	if err != nil {
		return err
	}
	start := time.Now()
	sum := &RunSummary{Checker: ad.Name, Repository: ad.Repository, Kind: ad.Kind, Tag: l.Tag, Commit: l.Commit,
		CheckerVersion: version, LockSHA256: repo.lockSHA256, ConfigSHA256: repo.configSHA256, AdapterSHA256: adapterSHA,
		ParserVersion: parserVersion, Statuses: map[string]int{}, Partial: filter != "" || sample > 1}
	if sample > 1 {
		sum.Sample = sample
	}
	var ans answerer
	// toolOutput is what a baselines tool printed.
	var toolOutput []byte
	// libTmp holds the lib files mounted into a protocol adapter's
	// container.
	var libTmp string
	removeLibs := func() {
		if libTmp != "" {
			removeTree(libTmp)
		}
	}
	defer removeLibs()
	// stop ends the signal watch of whichever adapter runs. It does not
	// return once a signal has arrived.
	stop := func() {}
	switch ad.Kind {
	case adapter.KindProtocol:
		if buildDir == "" {
			return errors.New("run: --build is required for a protocol adapter")
		}
		if buildDir, err = filepath.Abs(buildDir); err != nil {
			return err
		}
		sb, err := sandboxFor(sandbox, runtime, image, unpinned, ad, buildDir, cfg.Limits)
		if err != nil {
			return err
		}
		sum.Sandbox, sum.DebugOnly = sb.Name(), sb.Name() == "local"
		if c, ok := sb.(*runner.Container); ok {
			sum.Image, sum.ImagePin = c.Image, "digest"
			if !adapter.PinnedImage(c.Image) {
				sum.ImagePin, sum.DebugOnly = "unpinned", true
			}
		}
		c, contained := sb.(*runner.Container)
		if contained {
			if libTmp, err = os.MkdirTemp("", "ts-conformance-lib-"); err != nil {
				return err
			}
		}
		// On SIGINT or SIGTERM kill the adapter before exiting, so none
		// outlives the run (Sweep removes any a SIGKILL leaves).
		stop = onSignal(func() { sb.Kill(nil); removeLibs() })
		defer stop()
		if contained {
			libs, err := co.LibContents()
			if err != nil {
				return err
			}
			if err := mountLibs(c, filepath.Join(libTmp, "lib"), libs); err != nil {
				return err
			}
		}
		buildVar, path := adapterPaths(sb, buildDir)
		argv, err := ad.Argv(map[string]string{"{build}": buildVar})
		if err != nil {
			return err
		}
		r, err := runner.New(argv, sb, runner.Env(path), runner.LimitsFrom(cfg.Limits))
		if err != nil {
			return err
		}
		ans = &protocolAnswerer{r: r}
	case adapter.KindBaselines:
		roots := map[string]string{}
		for _, s := range l.Suites {
			roots[s] = co.SuitePaths(s).TestsRoot
		}
		var ba *baselinesAnswerer
		if baselines == "" && sandbox == "container" {
			if buildDir == "" {
				return errors.New("run: --build is required to run a baselines tool")
			}
			if buildDir, err = filepath.Abs(buildDir); err != nil {
				return err
			}
			sb, err := sandboxFor(sandbox, runtime, image, unpinned, ad, buildDir, cfg.Limits)
			if err != nil {
				return err
			}
			c := sb.(*runner.Container)
			libs, err := co.LibContents()
			if err != nil {
				return err
			}
			if ba, err = runBaselinesContainer(ad, c, co, roots, libs, noTestLog); err != nil {
				return err
			}
			sum.Image, sum.ImagePin = c.Image, "digest"
			if !adapter.PinnedImage(c.Image) {
				sum.ImagePin = "unpinned"
			}
			sum.Sandbox, sum.DebugOnly = ba.sandbox, sum.ImagePin != "digest"
		} else {
			if ba, err = newBaselinesAnswerer(ad, baselines, buildDir, sandbox, co, roots, noTestLog); err != nil {
				return err
			}
			sum.Sandbox, sum.DebugOnly = ba.sandbox, true
		}
		ans, toolOutput = ba, ba.output
		if ba.stop != nil {
			stop = ba.stop
			defer stop()
		}
	}
	closeAnswerer := sync.OnceFunc(func() { ans.close(); removeLibs() })
	defer closeAnswerer()
	sink := &runSink{self: newSelfScorer(nil), ans: ans, ad: ad, sum: sum, sample: sample, noTestLog: noTestLog,
		sc: score.New(normalise.Normalise, normalise.Version)}
	if normaliserImpact {
		sink.sc = score.NewWithNormaliserImpact()
	}
	if entries {
		sink.entries, err = newEntryWriter(out)
		if err != nil {
			return err
		}
		defer sink.entries.file.Close()
	}
	sink.sc.S.ByLanguage = &score.LanguageCounts{}
	sink.sc.S.BySuite = make(map[string]score.Counts, len(l.Suites))
	for _, suite := range l.Suites {
		sink.sc.S.BySuite[suite] = score.Counts{}
	}
	if sink.arch, err = newPinArchives(l, co, "", ""); err != nil {
		return err
	}
	counts, err := build(c, co, &reference.Outputs{Answers: sink, Inputs: sink})
	if err != nil {
		return err
	}
	if err := sink.flush(score.StatusCrash); err != nil {
		return err
	}
	if sum.InputsSHA256, sum.AnswersSHA256, err = sink.arch.close(counts); err != nil {
		return err
	}
	if p, ok := ans.(*protocolAnswerer); ok {
		sum.Restarts = p.r.Restarts
	}
	sum.Summary = sink.sc.S
	if sink.entries != nil {
		sum.EntriesSHA256, err = sink.entries.finish()
		if err != nil {
			return err
		}
	}
	sum.Seconds = int64(time.Since(start).Seconds())

	res := sink.self.result()
	fails := selfCheckFailures(res.Summary, &counts.Total, l.SelfCheck, counts.Partial)
	if ad.Name == tsgoAdapter {
		fails = append(fails, protocolSelfCheckFailures(sum.Summary, counts.Total.Unanchored, l.SelfCheck, sum.Partial)...)
	}
	err = finishRun(closeAnswerer, stop, out, sum, res, counts, fails)
	if err != nil {
		logFailure(ad.Name, toolOutput, sum, noTestLog)
	}
	return err
}

// logFailure logs what helps to diagnose a failed run and is left out of the
// log of a successful one: with noTestLog how many tests ended with each
// status, else a baselines tool's output.
func logFailure(name string, toolOutput []byte, sum *RunSummary, noTestLog bool) {
	logTool(name, toolOutput, noTestLog)
	if noTestLog {
		logf(fmt.Sprintf("harness run: tests %d: %s", sum.Tests, statusCounts(sum.Statuses)))
	}
}

// statusCounts lists the statuses by name, each with its number of tests.
func statusCounts(statuses map[string]int) string {
	var st []string
	for _, k := range slices.Sorted(maps.Keys(statuses)) {
		st = append(st, fmt.Sprintf("%s %d", k, statuses[k]))
	}
	return strings.Join(st, ", ")
}

// finishRun cleans up while signals are still watched, then stops watching,
// and only then writes the results: stop does not return once a signal has
// arrived, and a later signal kills the process.
func finishRun(closeAnswerer, stop func(), out string, sum *RunSummary, res *SelfCheck, counts *Counts, fails []string) error {
	closeAnswerer()
	stop()
	return writeRun(out, sum, res, counts, fails)
}

// writeRun records the outcome of the harness self-check, writes the run's
// files and returns the error that fails the run, if any.
func writeRun(out string, sum *RunSummary, res *SelfCheck, counts *Counts, fails []string) error {
	res.Partial = counts.Partial
	res.Pass = len(fails) == 0 && !counts.Partial
	sum.SelfCheckPassed = len(fails) == 0
	if err := writeJSON(filepath.Join(out, "selfcheck.json"), res); err != nil {
		return err
	}
	if err := writeJSON(filepath.Join(out, "counts.json"), counts); err != nil {
		return err
	}
	// Last and by rename, so a summary.json is always a whole one.
	tmp := filepath.Join(out, "summary.json.tmp")
	if err := writeJSON(tmp, sum); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(out, "summary.json")); err != nil {
		return err
	}
	fmt.Print(formatRun(sum, res))
	switch {
	case sum.Aborted != "":
		return errors.New("run aborted: " + sum.Aborted)
	case len(fails) > 0:
		return errors.New("self-check failed: " + strings.Join(fails, "; "))
	case counts.Partial:
		return errors.New("partial run (--filter): numbers are for debugging only")
	case sum.Sample > 1 && sum.Summary.All.Covered == 0:
		// A sample run checks that the adapter still works.
		return errors.New("the checker answered no sampled query")
	}
	return nil
}

// adapterPaths returns {build} and PATH for the adapter: host paths in
// local mode, the /adapter mount in a container (pinned or not).
func adapterPaths(sb runner.Sandbox, buildDir string) (build, path string) {
	if sb.Name() == "local" {
		return buildDir, filepath.Join(buildDir, "bin") + ":/usr/bin:/bin"
	}
	return "/adapter", "/adapter/bin:/usr/local/bin:/usr/bin:/bin"
}

// onSignal runs cleanup and exits 128+signal (130 on SIGINT, 143 on
// SIGTERM) when one of them arrives, since os.Exit skips deferred cleanup.
// The returned func stops watching and may be called again. If a signal has
// arrived it never returns, so the caller can neither end the process before
// cleanup is done nor go on to write results.
func onSignal(cleanup func()) func() {
	sig := make(chan os.Signal, 1)
	done := make(chan struct{})
	stopped := make(chan struct{})
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	exit := func(s os.Signal) {
		cleanup()
		logf("harness run: " + s.String() + ": cleaned up")
		os.Exit(exitCode(s))
	}
	go func() {
		select {
		case s := <-sig:
			exit(s)
		case <-done:
			// signal.Stop has returned: nothing more is sent on sig.
			select {
			case s := <-sig:
				exit(s)
			default:
				close(stopped)
			}
		}
	}()
	return sync.OnceFunc(func() { signal.Stop(sig); close(done); <-stopped })
}

func exitCode(s os.Signal) int {
	if n, ok := s.(syscall.Signal); ok {
		return 128 + int(n)
	}
	return 1
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

// formatRun prints the headline numbers, each with its unambiguous-only
// value next to it (DESIGN.md 4.1).
func formatRun(s *RunSummary, self *SelfCheck) string {
	var b strings.Builder
	a, u, ne := s.Summary.All, s.Summary.Unambiguous, s.Summary.NoErrorTests
	pair := func(n, d, un, ud int) string {
		return fmt.Sprintf("%s (unambiguous %s)", score.Pct(n, d), score.Pct(un, ud))
	}
	mode := s.Sandbox
	if s.DebugOnly {
		mode += ", debugging only"
	}
	version := s.CheckerVersion
	if version == "" {
		version = "version not recorded"
	}
	fmt.Fprintf(&b, "%s %s at %s [%s]\n", s.Checker, version, s.Tag, mode)
	fmt.Fprintf(&b, "  N           %d (unambiguous %d)\n", a.N, u.N)
	fmt.Fprintf(&b, "  coverage    %s\n", pair(a.Covered, a.N, u.Covered, u.N))
	fmt.Fprintf(&b, "  exact       %s\n", pair(a.Exact, a.N, u.Exact, u.N))
	fmt.Fprintf(&b, "  normalised  %s\n", pair(a.Normalised, a.N, u.Normalised, u.N))
	fmt.Fprintf(&b, "  precision   %s (unambiguous %s); declined %d (unambiguous %d); wrong %d; any/unknown/never matches %d\n",
		score.Pct(a.Normalised, a.Covered), score.Pct(u.Normalised, u.Covered), a.Declined(), u.Declined(), a.Wrong(), a.TrivialMatches)
	fmt.Fprintf(&b, "  without error tests: coverage %s, exact %s, normalised %s\n",
		score.Pct(ne.Covered, ne.N), score.Pct(ne.Exact, ne.N), score.Pct(ne.Normalised, ne.N))
	fmt.Fprintf(&b, "  tests       %d: %s; restarts %d; %ds\n", s.Tests, statusCounts(s.Statuses), s.Restarts, s.Seconds)
	sa, su := self.Summary.All, self.Summary.Unambiguous
	fmt.Fprintf(&b, "self-check: N=%d covered=%s exact=%s normalised=%s (unambiguous exact %s); pass=%v\n",
		sa.N, score.Pct(sa.Covered, sa.N), score.Pct(sa.Exact, sa.N), score.Pct(sa.Normalised, sa.N), score.Pct(su.Exact, su.N), self.Pass)
	return b.String()
}

// baselinesAnswerer answers from `.types` files a checker wrote for the whole
// corpus (tsrs-test). Each file is parsed with the reference parser against
// the same test case, and an entry answers the reference entry with the same
// file, line, text and text anchor.
type baselinesAnswerer struct {
	commit  string
	dir     string
	roots   map[string]string
	sandbox string
	tmp     string
	// output is what the tool printed, for the log of a run that fails.
	output []byte
	// stop ends the signal watch that removes tmp and the tool's container;
	// it is nil when there is nothing to remove.
	stop func()
}

func (b *baselinesAnswerer) close() {
	if b.tmp != "" {
		removeTree(b.tmp)
	}
}

// removeTree is os.RemoveAll for a tree in which a tool may have taken the
// permissions of the harness user's own directories away.
func removeTree(dir string) {
	// WalkDir visits a directory before reading it.
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if d != nil && d.IsDir() {
			if fi, err := d.Info(); err == nil && fi.Mode().Perm()&0o700 != 0o700 {
				os.Chmod(p, fi.Mode()|0o700)
			}
		}
		return nil
	})
	if err := os.RemoveAll(dir); err != nil {
		logf("harness run: " + quoted(err).Error())
	}
}

// restoreModes gives the output directory and the suite directories the
// modes the harness made them with, which a tool can change on some hosts
// (podman on macOS). The harness owns them.
func restoreModes(dir string, roots map[string]string) {
	chmod := func(p string, mode fs.FileMode) {
		if fi, err := os.Lstat(p); err == nil && fi.IsDir() {
			os.Chmod(p, mode)
		}
	}
	chmod(dir, 0o777|os.ModeSticky)
	for s := range roots {
		chmod(filepath.Join(dir, s), 0o777)
	}
}

func newBaselinesAnswerer(ad *adapter.Adapter, dir, build, sandbox string, co *corpus.Corpus, roots map[string]string, noTestLog bool) (*baselinesAnswerer, error) {
	b := &baselinesAnswerer{commit: co.Lock.Commit, dir: dir, roots: roots, sandbox: "given"}
	if dir == "" {
		if sandbox != "local" {
			return nil, errors.New("run: --sandbox must be container or local")
		}
		logf("harness run: LOCAL MODE for " + ad.Name + ": the baselines tool runs UNSANDBOXED on the host with your user's access; debugging only")
		tmp, err := os.MkdirTemp("", "ts-conformance-baselines-")
		if err != nil {
			return nil, err
		}
		b.tmp, b.dir, b.sandbox = tmp, tmp, "local"
		// A signal during the tool's run must not leave tmp behind.
		b.stop = onSignal(func() { removeTree(tmp) })
		fail := func(err error) (*baselinesAnswerer, error) {
			b.close()
			b.stop()
			return nil, err
		}
		vars := map[string]string{"{build}": build, "{tests}": co.TestsDir, "{out}": tmp}
		argv, err := ad.Argv(vars)
		if err == nil {
			err = makeSuiteDirs(tmp, roots, 0o755)
		}
		if err != nil {
			return fail(err)
		}
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Env = append(runner.Env(os.Getenv("PATH")), ad.Environ(vars)...)
		// The tool's output is untrusted: it is capped and every line
		// quoted (safetext), never copied raw to the terminal or CI log.
		outBuf := &capWriter{max: 64 << 10}
		cmd.Stdout, cmd.Stderr = outBuf, outBuf
		logf("harness run: " + safetext.Quote(strings.Join(argv, " ")))
		err = cmd.Run()
		b.output = outBuf.b
		if err := b.accept(ad, err); err != nil {
			logTool(ad.Name, b.output, noTestLog)
			return fail(err)
		}
		return b, nil
	}
	if err := checkTree(b.dir); err != nil {
		b.close()
		return nil, err
	}
	return b, nil
}

// logTool logs what a baselines tool printed, which can hold its own result
// tables, so nothing of it with noTestLog.
func logTool(name string, out []byte, noTestLog bool) {
	if noTestLog {
		return
	}
	for _, l := range safetext.Lines(out, 50) {
		logf("  " + name + " " + l)
	}
}

// makeSuiteDirs creates <dir>/<suite>. They belong to the harness, so it can
// remove the files a container user wrote into them.
func makeSuiteDirs(dir string, roots map[string]string, mode fs.FileMode) error {
	for s := range roots {
		d := filepath.Join(dir, s)
		if err := os.Mkdir(d, mode); err != nil {
			return err
		}
		if err := os.Chmod(d, mode); err != nil { // not cut by the umask
			return err
		}
	}
	return nil
}

// toolTimeout bounds a baselines tool's one run over the whole corpus.
const toolTimeout = 30 * time.Minute

// runBaselinesContainer runs a baselines tool in the container sandbox
// (DESIGN.md 3.2). It sees the adapter build, the corpus's tests directory
// and the pinned lib files, all read-only, and a fresh output directory. The
// expected answers are never mounted: in the promoted layout they sit next
// to the tests directory, not inside it.
func runBaselinesContainer(ad *adapter.Adapter, c *runner.Container, co *corpus.Corpus, roots map[string]string, libs map[string][]byte, noTestLog bool) (*baselinesAnswerer, error) {
	// 0700, so the world-writable output directory below is unreachable for
	// other users of the host.
	tmp, err := os.MkdirTemp("", "ts-conformance-baselines-")
	if err != nil {
		return nil, err
	}
	b := &baselinesAnswerer{commit: co.Lock.Commit, roots: roots, sandbox: c.Name(), tmp: tmp, dir: filepath.Join(tmp, "out")}
	c.Mounts = append(c.Mounts,
		runner.Mount{Host: filepath.Join(co.TestsDir, "tests"), Container: "/corpus/tests"},
		runner.Mount{Host: b.dir, Container: "/out", Writable: true})
	// A mount point cannot be renamed or removed, so the tool cannot replace
	// a suite directory, whatever the host's file sharing makes of the
	// sticky bit.
	for _, s := range slices.Sorted(maps.Keys(roots)) {
		c.Mounts = append(c.Mounts, runner.Mount{Host: filepath.Join(b.dir, s), Container: "/out/" + s, Writable: true})
	}
	if err := mountLibs(c, filepath.Join(tmp, "lib"), libs); err != nil {
		removeTree(tmp)
		return nil, err
	}
	// A copy for the signal handler: Kill(nil) leaves c unable to start the
	// container that removes the tool's directories.
	cleaner := &runner.Container{Runtime: c.Runtime, Image: c.Image, Mounts: slices.Clone(c.Mounts),
		MemoryBytes: c.MemoryBytes, DiskBytes: c.DiskBytes, Pids: c.Pids, User: c.User}
	// Watched until the caller has closed b.
	b.stop = onSignal(func() {
		c.Kill(nil)
		restoreModes(b.dir, roots)
		removeAsContainer(cleaner, roots)
		removeTree(tmp)
	})
	fail := func(err error) (*baselinesAnswerer, error) {
		b.close()
		b.stop()
		return nil, err
	}
	if err := os.Mkdir(b.dir, 0o700); err != nil {
		return fail(err)
	}
	// The container's user is not the harness's. Sticky, so that it cannot
	// replace the suite directories.
	if err := os.Chmod(b.dir, 0o777|os.ModeSticky); err != nil {
		return fail(err)
	}
	if err := makeSuiteDirs(b.dir, roots, 0o777); err != nil {
		return fail(err)
	}
	vars := map[string]string{"{build}": "/adapter", "{tests}": "/corpus", "{out}": "/out"}
	argv, err := ad.Argv(vars)
	if err != nil {
		return fail(err)
	}
	cmd, err := c.Command(argv, append(runner.Env("/adapter/bin:/usr/local/bin:/usr/bin:/bin"), ad.Environ(vars)...))
	if err != nil {
		return fail(err)
	}
	outBuf := &capWriter{max: 64 << 10}
	cmd.Stdout, cmd.Stderr = outBuf, outBuf
	cmd.WaitDelay = 10 * time.Second
	logf("harness run: " + safetext.Quote(strings.Join(argv, " ")))
	if err := c.Start(cmd); err != nil {
		c.Kill(cmd)
		return fail(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var oom bool
	deadline := time.After(toolTimeout)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for running := true; running; {
		select {
		case err = <-done:
			oom, running = c.OOMKilled(), false
			c.Kill(cmd)
		case <-deadline:
			c.Kill(cmd)
			<-done
			err, running = fmt.Errorf("killed after %v", toolTimeout), false
		case <-tick.C:
			// The output mount has no size limit of its own.
			full := checkSize(b.dir, maxOutputTotal, maxOutputEntries)
			if full == nil {
				full = checkFree(b.dir, minFreeBytes)
			}
			if full != nil {
				c.Kill(cmd)
				<-done
				logTool(ad.Name, outBuf.b, noTestLog)
				restoreModes(b.dir, roots)
				removeAsContainer(c, roots)
				return fail(full)
			}
		}
	}
	b.output = outBuf.b
	if oom {
		logf("harness run: " + ad.Name + " had a process killed for memory")
	}
	// Directories the tool made below the suite ones belong to its user, so
	// the harness may not be able to remove them later. No container may run
	// after accept has checked the output.
	restoreModes(b.dir, roots)
	removeAsContainer(c, roots)
	if err := b.accept(ad, err); err != nil {
		logTool(ad.Name, b.output, noTestLog)
		return fail(err)
	}
	return b, nil
}

// removeAsContainer removes, as the tool's own user, the directories it
// made in /out, leaving the suite directories and the files in them. The
// tool may have taken its own permissions away, so they are restored first.
func removeAsContainer(c *runner.Container, roots map[string]string) {
	argv := []string{"/usr/bin/find", "/out", "-mindepth", "1", "-type", "d"}
	for s := range roots {
		argv = append(argv, "!", "-path", "/out/"+s)
	}
	argv = append(argv, "-prune",
		"-exec", "/bin/chmod", "-R", "u+rwx", "{}", ";",
		"-exec", "/bin/rm", "-rf", "{}", "+")
	cmd, err := c.Command(argv, runner.Env("/usr/bin:/bin"))
	if err != nil {
		return
	}
	cmd.WaitDelay = time.Second
	if err := c.Start(cmd); err == nil {
		t := time.AfterFunc(time.Minute, func() { c.Kill(cmd) })
		err = cmd.Wait()
		t.Stop()
		if err != nil {
			logf("harness run: removing the tool's directories: " + safetext.Quote(err.Error()))
		}
	}
	c.Kill(cmd)
}

// accept checks what a tool wrote and renames its output files to the
// <variant>.types the answerer reads. A tool may exit 1: a test runner does
// that when its output differs from the baselines, and it has none here. It
// still fails the run if it wrote no output.
func (b *baselinesAnswerer) accept(ad *adapter.Adapter, runErr error) error {
	var exit *exec.ExitError
	if runErr != nil && !(errors.As(runErr, &exit) && exit.ExitCode() == 1) {
		return fmt.Errorf("run: %s: %w", ad.Name, runErr)
	}
	if err := checkTree(b.dir); err != nil {
		return err
	}
	suffix := ad.OutputSuffix
	if suffix == "" {
		suffix = ".types"
	}
	n := 0
	for s := range b.roots {
		entries, err := os.ReadDir(filepath.Join(b.dir, s))
		if err != nil {
			return quoted(err)
		}
		for _, e := range entries {
			variant, ok := strings.CutSuffix(e.Name(), suffix)
			if !ok || e.IsDir() {
				continue
			}
			n++
			if suffix == ".types" {
				continue
			}
			if err := os.Rename(filepath.Join(b.dir, s, e.Name()), filepath.Join(b.dir, s, variant+".types")); err != nil {
				return quoted(err)
			}
		}
	}
	if n == 0 {
		return fmt.Errorf("run: %s wrote no %s file (exit: %v)", ad.Name, suffix, runErr)
	}
	return nil
}

// Caps on a .types file before it is parsed. Parsing keeps many times the
// file's size in memory (16 MiB of output took 1.7 GB, and 8 MiB of minimal
// entries over 4 GB): the cost is per line, and every record id repeats its
// section name, which JSON escaping can make six times as long. The largest
// baseline at the pin is 5 MiB and 70,000 lines, and its longest section line
// under 200 bytes. At these caps the worst input found takes 1.2 GB.
const (
	maxTypesFile   = 8 << 20
	maxTypesLines  = 200_000
	maxSectionLine = 256
)

func checkTypesFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return quoted(err)
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxTypesFile+1))
	if err != nil {
		return quoted(err)
	}
	if len(b) > maxTypesFile {
		return fmt.Errorf("over %d bytes", maxTypesFile)
	}
	if bytes.Count(b, []byte("\n")) > maxTypesLines {
		return fmt.Errorf("over %d lines", maxTypesLines)
	}
	for l := range bytes.SplitSeq(b, []byte("\n")) {
		if !bytes.HasPrefix(l, []byte("=== ")) {
			continue
		}
		l = bytes.TrimSuffix(l, []byte("\r"))
		if len(l) > maxSectionLine || !utf8.Valid(l) || bytes.ContainsFunc(l, unicode.IsControl) {
			return fmt.Errorf("a section line over %d bytes or not printable", maxSectionLine)
		}
	}
	return nil
}

// capWriter keeps the first max bytes written to it and drops the rest.
type capWriter struct {
	b   []byte
	max int
}

func (w *capWriter) Write(p []byte) (int, error) {
	if room := w.max - len(w.b); room > 0 {
		w.b = append(w.b, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

// Caps on a tool's output, which is read after it ran.
const (
	maxOutputFile    = 64 << 20
	maxOutputTotal   = 1 << 30
	maxOutputEntries = 200_000
	// The walk cannot see a deleted file the tool still holds open, so a run
	// also stops before the output's filesystem fills up.
	minFreeBytes = 2 << 30
)

// checkFree fails when dir's filesystem has less than min bytes available.
func checkFree(dir string, min uint64) error {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return quoted(err)
	}
	if free := uint64(st.Bavail) * uint64(st.Bsize); free < min {
		return fmt.Errorf("run: %d bytes free on the output filesystem, need %d", free, min)
	}
	return nil
}

// quoted makes an error safe to print: file names in a tool's output are
// its own choice.
func quoted(err error) error {
	return errors.New("run: output: " + safetext.Quote(err.Error()))
}

// checkSize fails when dir holds more than maxBytes or maxEntries, or has a
// part that cannot be read. Files that vanish during the walk are ignored:
// the tool may still be running.
func checkSize(dir string, maxBytes int64, maxEntries int) error {
	var total int64
	n := 0
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		var fi fs.FileInfo
		if err == nil {
			fi, err = d.Info()
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !fi.IsDir() {
			total += fi.Size()
		}
		if n++; total > maxBytes || n > maxEntries {
			return fmt.Errorf("more than %d bytes or %d entries", maxBytes, maxEntries)
		}
		return nil
	})
	if err != nil {
		return quoted(err)
	}
	return nil
}

// checkTree accepts only directories and regular files with one link: the
// output is untrusted (DESIGN.md 3.2, Build).
func checkTree(dir string) error {
	if err := checkSize(dir, maxOutputTotal, maxOutputEntries); err != nil {
		return err
	}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if fi.IsDir() {
			return nil
		}
		if !fi.Mode().IsRegular() || nlink(fi) != 1 {
			return fmt.Errorf("%s is not a regular file with one link", p)
		}
		if fi.Size() > maxOutputFile {
			return fmt.Errorf("%s is too large", p)
		}
		return nil
	})
	if err != nil {
		return quoted(err)
	}
	return nil
}

// recordSink keeps the records of the types files it is given.
type recordSink struct{ recs []reference.Record }

func (r *recordSink) Put(name string, data []byte) error {
	if !strings.HasPrefix(name, "types/") {
		return nil
	}
	recs, err := readJSONL[reference.Record](data)
	r.recs = append(r.recs, recs...)
	return err
}

type spanKey struct {
	file, text string
	line       int
	start, end int
}

func keyOf(file string, line int, text string, start, end *int) spanKey {
	k := spanKey{file: file, text: text, line: line, start: -1, end: -1}
	if start != nil && end != nil {
		k.start, k.end = *start, *end
	}
	return k
}

func globEscape(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`)
	return r.Replace(s)
}

func (b *baselinesAnswerer) answer(suite string, in *reference.TestInput, qs []reference.Query) (*runner.Outcome, error) {
	variant := strings.TrimPrefix(in.Test, suite+"/")
	o := &runner.Outcome{Status: score.StatusOK, Answers: map[string]score.Answer{}}
	sdir := filepath.Join(b.dir, suite)
	path := filepath.Join(sdir, variant+".types")
	if _, err := os.Lstat(path); err != nil {
		o.Status, o.Detail = score.StatusCrash, "no .types file written for this test"
		return o, nil
	}
	if err := checkTypesFile(path); err != nil {
		o.Status, o.Detail = score.StatusParseError, "unreadable .types file: "+err.Error()
		return o, nil
	}
	rs := &recordSink{}
	if _, err := reference.BuildSuite(suite, sdir, b.roots[suite], &reference.Outputs{Answers: rs}, globEscape(variant+".types")); err != nil {
		o.Status, o.Detail = score.StatusParseError, "unreadable .types file: "+err.Error()
		return o, nil
	}
	// The checker's entries, by key, in order: entries with the same key
	// answer the reference's entries with that key in turn.
	got := map[spanKey][]string{}
	for _, r := range rs.recs {
		k := keyOf(r.File, r.Line, r.Text, r.Start, r.End)
		got[k] = append(got[k], r.Type)
	}
	for _, q := range qs {
		if q.Start == nil || has(q.Flags, reference.FlagUnanchored) {
			continue
		}
		// Query files are virtual paths, records use the baseline's section
		// names; an id is <test>#<section>#<index>.
		i, j := strings.Index(q.ID, "#"), strings.LastIndex(q.ID, "#")
		if i < 0 || j <= i {
			return nil, fmt.Errorf("query id %q has no section", q.ID)
		}
		k := keyOf(q.ID[i+1:j], q.Line, q.Text, q.Start, q.End)
		if q.End != nil {
			k.start, k.end = reference.TextAnchor(b.commit, q.ID, q.Text, k.start, k.end)
		}
		if ts := got[k]; len(ts) > 0 {
			t := ts[0]
			got[k] = ts[1:]
			o.Answers[q.ID] = score.Answer{Type: &t}
		} else {
			o.Answers[q.ID] = score.Answer{Reason: "no-entry"}
		}
	}
	return o, nil
}
