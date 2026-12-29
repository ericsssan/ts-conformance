// Command harness is the ts-conformance harness.
//
//	harness fetch                         fetch the pinned corpus into the cache
//	harness reference --out DIR           write tier 1 reference files and counts
//	harness selfcheck [--out DIR]         score the reference against itself
//	harness archive --out DIR             build the inputs and answers archives
//	harness archive --check               rebuild in memory, compare with corpus.lock
//	harness verify --inputs F --answers F check archives against corpus.lock
//	harness run --adapter NAME --out DIR  run an adapter, score it, self-check
//	harness publish-check SUMMARY.json... fail unless the results may be published
//	                                      (--lock, --config, --adapters: the checkout they must match)
//	harness site --commit C --out DIR SUMMARY.json...
//	                                      build the results pages from publishable summaries
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/ericsssan/ts-conformance/harness/internal/archive"
	"github.com/ericsssan/ts-conformance/harness/internal/config"
	"github.com/ericsssan/ts-conformance/harness/internal/corpus"
	"github.com/ericsssan/ts-conformance/harness/internal/lock"
	"github.com/ericsssan/ts-conformance/harness/internal/normalise"
	"github.com/ericsssan/ts-conformance/harness/internal/reference"
	"github.com/ericsssan/ts-conformance/harness/internal/score"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	args := os.Args[2:]
	switch os.Args[1] {
	case "fetch":
		err = cmdFetch(args)
	case "reference":
		err = cmdReference(args)
	case "selfcheck":
		err = cmdSelfcheck(args)
	case "archive":
		err = cmdArchive(args)
	case "verify":
		err = cmdVerify(args)
	case "run":
		err = cmdRun(args)
	case "run-diff":
		err = cmdRunDiff(args, os.Stdout)
	case "publish-check":
		err = cmdPublishCheck(args)
	case "site":
		err = cmdSite(args)
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "harness:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: harness fetch|reference|selfcheck|archive|verify|run|publish-check|site [--lock corpus.lock] [--config harness.toml] [--out DIR] [--filter GLOB] [--inputs F --answers F]")
	fmt.Fprintln(os.Stderr, "       harness run-diff OLD_DIR NEW_DIR")
	os.Exit(2)
}

type common struct {
	lockPath, configPath string
	out, filter          string
	inputs, answers      string
	check                bool
	lock                 *lock.Lock
	config               *config.Config
}

// flags parses the common flags and loads and validates corpus.lock and
// harness.toml, which every command does before anything else.
func flags(name string, args []string, needOut bool) (*common, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	c := &common{}
	fs.StringVar(&c.lockPath, "lock", "corpus.lock", "path to corpus.lock")
	fs.StringVar(&c.configPath, "config", "harness.toml", "path to harness.toml")
	fs.StringVar(&c.out, "out", "", "output directory (must not exist or be empty)")
	if name != "fetch" && name != "verify" {
		fs.StringVar(&c.filter, "filter", "", "only baselines whose file name matches this glob (debugging; counts are partial and the self-check never passes)")
	}
	if name == "archive" {
		fs.BoolVar(&c.check, "check", false, "hash the archives without writing them and fail if they differ from corpus.lock")
	}
	if name == "verify" {
		fs.StringVar(&c.inputs, "inputs", "", "inputs archive")
		fs.StringVar(&c.answers, "answers", "", "answers archive")
	}
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if fs.NArg() != 0 {
		return nil, fmt.Errorf("%s: unexpected argument %q", name, fs.Arg(0))
	}
	if needOut && c.out == "" && !c.check {
		return nil, errors.New(name + ": --out is required")
	}
	var err error
	if c.lock, err = lock.Load(c.lockPath); err != nil {
		return nil, err
	}
	if c.config, err = config.Load(c.configPath); err != nil {
		return nil, err
	}
	return c, nil
}

func logf(s string) { fmt.Fprintln(os.Stderr, s) }

func cmdFetch(args []string) error {
	c, err := flags("fetch", args, false)
	if err != nil {
		return err
	}
	root, err := corpus.CacheRoot()
	if err != nil {
		return err
	}
	_, err = corpus.Fetch(c.lock, root, logf)
	return err
}

// Counts is written to <out>/counts.json and the answers manifest.
type Counts struct {
	Tag            string                   `json:"typescript_tag"`
	Commit         string                   `json:"typescript_commit"`
	Layout         string                   `json:"layout"`
	Suites         []*reference.SuiteCounts `json:"suites"`
	Total          reference.SuiteCounts    `json:"total"`
	ParserVersion  string                   `json:"parser_version"`
	TestsCommit    string                   `json:"tests_commit"`
	AnchorSourceOf string                   `json:"anchor_source"`
	// Partial is set when --filter restricted the baselines.
	Partial bool `json:"partial,omitempty"`
}

const parserVersion = "5"

func pinOf(l *lock.Lock) archive.Pin {
	p := archive.Pin{Tag: l.Tag, Commit: l.Commit, TestsCommit: l.Commit, Layout: l.Layout, Suites: l.Suites}
	if l.Layout == lock.LayoutSubmodule {
		p.TestsCommit = l.SubmoduleCommit
	}
	return p
}

func openCorpus(c *common) (*corpus.Corpus, error) {
	root, err := corpus.CacheRoot()
	if err != nil {
		return nil, err
	}
	return corpus.Open(c.lock, root)
}

// build runs the tier 1 reference over every suite of the pin into out.
func build(c *common, co *corpus.Corpus, out *reference.Outputs) (*Counts, error) {
	l := c.lock
	outputs := *out
	outputs.ReferenceCommit = l.Commit
	pin := pinOf(l)
	counts := &Counts{Tag: l.Tag, Commit: l.Commit, Layout: l.Layout, ParserVersion: parserVersion,
		TestsCommit: pin.TestsCommit, AnchorSourceOf: "test case files split as tsgo's runner does", Partial: c.filter != ""}
	counts.Total.Suite = "total"
	for _, s := range l.Suites {
		p := co.SuitePaths(s)
		logf("reference " + s)
		sc, err := reference.BuildSuite(s, p.BaselineDir, p.TestsRoot, &outputs, c.filter)
		if err != nil {
			return nil, err
		}
		counts.Suites = append(counts.Suites, sc)
		counts.Total.Add(sc)
	}
	// A filtered build does not see every record.
	if c.filter == "" {
		if err := checkSpanList(l.Commit, counts.Total.AppliedCorrections); err != nil {
			return nil, err
		}
	}
	return counts, nil
}

// checkSpanList fails if a listed span correction is not among applied.
func checkSpanList(commit string, applied []string) error {
	dead := reference.UnappliedSpanCorrections(commit, applied)
	if len(dead) == 0 {
		return nil
	}
	return fmt.Errorf("%d listed span corrections match no record (unknown id, or wrong text or old span), first: %s",
		len(dead), strings.Join(dead[:min(len(dead), 10)], ", "))
}

// claimName marks an output directory as one run's while it writes there.
const claimName = ".harness-claim"
const claimCompanion = "._" + claimName

// outputNames is everything reference and selfcheck write into --out.
var outputNames = []string{"types", "tests", "queries", "counts.json"}

// writeOutput claims dir, which must not exist or be empty, and runs write,
// which fills the directory it is given: dir with its symlinks resolved. If
// write fails, outputNames are removed from it, so the files of a failed
// reference cannot be taken for good ones; a partial (--filter) run is for
// debugging and keeps them.
func writeOutput(dir string, partial bool, write func(dir string) error) (err error) {
	claim, created, err := claimDir(dir)
	if err != nil {
		return err
	}
	dir = filepath.Dir(claim.Name())
	defer func() {
		failed := err != nil && !partial
		if failed {
			if ownErr := checkClaimOwnership(claim); ownErr != nil {
				err = errors.Join(err, ownErr, claim.Close())
				return
			}
			if rmErr := discard(dir); rmErr != nil {
				err = errors.Join(err, fmt.Errorf("removing the output of the failed run: %w", rmErr))
			}
		}
		// The claim goes last, so no other run starts during the removal.
		if rmErr := releaseOutputClaim(claim); rmErr != nil {
			err = errors.Join(err, rmErr)
			return
		}
		if failed && created {
			// Not empty means someone else put something there.
			if rmErr := os.Remove(dir); rmErr != nil && !errors.Is(rmErr, fs.ErrExist) {
				err = errors.Join(err, rmErr)
			}
		}
	}()
	return write(dir)
}

// claimableOutputDir validates the same cleaned path the writers will use,
// without creating anything.
func claimableOutputDir(dir string) (string, error) {
	dir = filepath.Clean(dir)
	if err := checkOutputEntries(dir, false); err != nil {
		return "", err
	}
	return dir, nil
}

// claimDir creates dir if needed and claims it for this run. The claim's
// path uses the resolved directory for both writes and cleanup.
func claimDir(dir string) (claim *os.File, created bool, err error) {
	dir, err = claimableOutputDir(dir)
	if err != nil {
		return nil, false, err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return nil, false, err
	}
	switch err := os.Mkdir(dir, 0o755); {
	case err == nil:
		created = true
	case !errors.Is(err, fs.ErrExist):
		return nil, false, err
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, false, err
	}
	claim, err = createOutputClaim(resolved)
	if err != nil {
		return nil, false, err
	}
	// Another run may have finished since the first listing.
	if err := checkOutputEntries(resolved, true); err != nil {
		return nil, false, errors.Join(err, releaseOutputClaim(claim))
	}
	return claim, created, nil
}

func createOutputClaim(dir string) (*os.File, error) {
	path := filepath.Join(dir, claimName)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return nil, existingOutputClaim(path)
	}
	return f, err
}

func existingOutputClaim(path string) error {
	return fmt.Errorf("output directory has a claim at %q; remove it only if no harness run is using the directory", path)
}

func checkOutputEntries(dir string, claimed bool) error {
	ents, err := os.ReadDir(dir)
	if !claimed && errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	nonempty := false
	for _, ent := range ents {
		switch ent.Name() {
		case claimName:
			if !claimed {
				return existingOutputClaim(filepath.Join(dir, claimName))
			}
		case claimCompanion:
			// macOS may leave this AppleDouble file after claim removal.
			nonempty = nonempty || !ent.Type().IsRegular()
		default:
			nonempty = true
		}
	}
	if nonempty {
		return fmt.Errorf("%s is not empty", dir)
	}
	return nil
}

func checkClaimOwnership(claim *os.File) error {
	owned, err := claim.Stat()
	if err != nil {
		return err
	}
	current, err := os.Lstat(claim.Name())
	if err != nil {
		return err
	}
	if !os.SameFile(owned, current) {
		return fmt.Errorf("output claim at %q changed during the run", claim.Name())
	}
	return nil
}

func releaseOutputClaim(claim *os.File) (err error) {
	// Keep the original file open until removal so its identity stays valid.
	defer func() { err = errors.Join(err, claim.Close()) }()
	if err := checkClaimOwnership(claim); err != nil {
		return err
	}
	return os.Remove(claim.Name())
}

// discard removes what a run writes into dir, and nothing else.
func discard(dir string) (err error) {
	for _, name := range outputNames {
		err = errors.Join(err, os.RemoveAll(filepath.Join(dir, name)))
	}
	return err
}

func emptyDir(dir string) error {
	ents, err := os.ReadDir(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case len(ents) > 0:
		return fmt.Errorf("%s is not empty", dir)
	}
	return nil
}

func printJSON(v any) []byte {
	b, _ := json.MarshalIndent(v, "", "  ")
	b = append(b, '\n')
	os.Stdout.Write(b)
	return b
}

func cmdReference(args []string) error {
	c, err := flags("reference", args, true)
	if err != nil {
		return err
	}
	co, err := openCorpus(c)
	if err != nil {
		return err
	}
	return writeOutput(c.out, c.filter != "", func(dir string) error {
		c.out = dir
		return writeReference(c, co)
	})
}

func writeReference(c *common, co *corpus.Corpus) error {
	d := reference.DirSink(c.out)
	counts, err := build(c, co, &reference.Outputs{Answers: d, Inputs: d})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(c.out, "counts.json"), printJSON(counts), 0o644)
}

// SelfCheck is the tier 1 self-check result: parsed baselines scored against
// themselves. It checks the parser and the scorer only (DESIGN.md 4.4). The
// constant `any` reference row is scored in the same pass.
type SelfCheck struct {
	Summary     score.Summary `json:"summary"`
	ConstantAny score.Summary `json:"constant_any"`
	// Distinct reference type strings, and how many the normaliser's full
	// grammar parsed (the rest get whitespace normalisation only).
	TypeStrings        int  `json:"type_strings"`
	TypeStringsGrammar int  `json:"type_strings_grammar"`
	Partial            bool `json:"partial,omitempty"`
	Pass               bool `json:"pass"`
}

// selfScorer is a reference.Sink that reads back every answers file it is
// given (so the JSONL round trip is part of the check) and scores each
// record against its own type and against the constant `any` row.
type selfScorer struct {
	next  reference.Sink
	self  *score.Scorer
	any   *score.Scorer
	seen  map[string]bool
	res   SelfCheck
	files int
}

func newSelfScorer(next reference.Sink) *selfScorer {
	return &selfScorer{next: next, seen: map[string]bool{},
		self: score.New(normalise.Normalise, normalise.Version),
		any:  score.New(normalise.Normalise, normalise.Version)}
}

func (s *selfScorer) Put(name string, data []byte) error {
	if s.next != nil {
		if err := s.next.Put(name, data); err != nil {
			return err
		}
	}
	if !strings.HasPrefix(name, "types/") {
		return nil
	}
	s.files++
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var r reference.Record
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			return fmt.Errorf("%s: %v", name, err)
		}
		if !s.seen[r.Type] {
			s.seen[r.Type] = true
			s.res.TypeStrings++
			if _, ok := normalise.Parse(r.Type); ok {
				s.res.TypeStringsGrammar++
			}
		}
		answer := r.Type
		s.self.Add(&r, &answer)
		s.any.Add(&r, score.ConstantAny(r.ID))
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("%s: %v", name, err)
	}
	return nil
}

func (s *selfScorer) result() *SelfCheck {
	s.res.Summary, s.res.ConstantAny = s.self.S, s.any.S
	return &s.res
}

func cmdSelfcheck(args []string) error {
	c, err := flags("selfcheck", args, false)
	if err != nil {
		return err
	}
	co, err := openCorpus(c)
	if err != nil {
		return err
	}
	if c.out == "" {
		return selfcheck(c, co)
	}
	return writeOutput(c.out, c.filter != "", func(dir string) error {
		c.out = dir
		return selfcheck(c, co)
	})
}

// selfcheck scores the reference against itself, writing it to c.out if set.
func selfcheck(c *common, co *corpus.Corpus) error {
	out := &reference.Outputs{}
	var next reference.Sink
	if c.out != "" {
		next = reference.DirSink(c.out)
		out.Inputs = next
	}
	ss := newSelfScorer(next)
	out.Answers = ss
	counts, err := build(c, co, out)
	if err != nil {
		return err
	}
	if c.out != "" {
		if err := os.WriteFile(filepath.Join(c.out, "counts.json"), printJSON(counts), 0o644); err != nil {
			return err
		}
	} else {
		printJSON(counts)
	}
	res := ss.result()
	fails := selfCheckFailures(res.Summary, &counts.Total, c.lock.SelfCheck, counts.Partial)
	res.Partial = counts.Partial
	res.Pass = len(fails) == 0 && !counts.Partial
	printJSON(res)
	a, z := res.Summary.All, res.ConstantAny.All
	fmt.Printf("self-check: N=%d covered=%s exact=%s normalised=%s (of covered: exact %s); unambiguous exact=%s; pass=%v\n",
		a.N, score.Pct(a.Covered, a.N), score.Pct(a.Exact, a.N), score.Pct(a.Normalised, a.N),
		score.Pct(a.Exact, a.Covered), score.Pct(res.Summary.Unambiguous.Exact, res.Summary.Unambiguous.N), res.Pass)
	fmt.Printf("constant any: covered=%s exact=%s normalised=%s\n",
		score.Pct(z.Covered, z.N), score.Pct(z.Exact, z.N), score.Pct(z.Normalised, z.N))
	if len(fails) > 0 {
		return errors.New("self-check failed: " + strings.Join(fails, "; "))
	}
	if counts.Partial {
		return errors.New("partial run (--filter): the filtered baselines passed, but a filtered self-check is never a pass")
	}
	return nil
}

// selfCheckFailures applies the scorer's self-check and the corpus limits
// from corpus.lock. With a --filter the run is partial: the corpus limits
// are not applied (the caller never reports such a run as a pass).
func selfCheckFailures(s score.Summary, t *reference.SuiteCounts, lim lock.SelfCheckLimits, partial bool) []string {
	f := score.SelfCheckFailures(s, t.Unanchored)
	if t.MissingTestFile != 0 {
		f = append(f, fmt.Sprintf("%d baselines without a test file", t.MissingTestFile))
	}
	if t.VariantMismatch != 0 {
		f = append(f, fmt.Sprintf("%d variants name option values their test does not list", t.VariantMismatch))
	}
	if !partial {
		if t.Unanchored > lim.MaxUnanchored {
			f = append(f, fmt.Sprintf("unanchored %d > %d", t.Unanchored, lim.MaxUnanchored))
		}
		if t.MisalignedSections > lim.MaxMisaligned {
			f = append(f, fmt.Sprintf("misaligned sections %d > %d", t.MisalignedSections, lim.MaxMisaligned))
		}
	}
	return f
}

// cmdArchive builds both archives of the pin in one pass and prints their sha256.
func cmdArchive(args []string) error {
	c, err := flags("archive", args, true)
	if err != nil {
		return err
	}
	if c.filter != "" {
		return errors.New("archive: --filter is not allowed; an archive is always the whole pin")
	}
	co, err := openCorpus(c)
	if err != nil {
		return err
	}
	if c.check && c.out != "" {
		return errors.New("archive: --check writes nothing; drop --out")
	}
	inPath, ansPath := "", ""
	if !c.check {
		if err := os.MkdirAll(c.out, 0o755); err != nil {
			return err
		}
		inPath, ansPath = filepath.Join(c.out, "inputs.tar.gz"), filepath.Join(c.out, "answers.tar.gz")
	}
	a, err := newPinArchives(c.lock, co, inPath, ansPath)
	if err != nil {
		return err
	}
	counts, err := build(c, co, &reference.Outputs{Answers: a.ans, Inputs: a.in})
	if err != nil {
		a.abort()
		return err
	}
	inSum, ansSum, err := a.close(counts)
	if err != nil {
		return err
	}
	logf(fmt.Sprintf("tar bytes: inputs %d, answers %d", a.in.Size(), a.ans.Size()))
	fmt.Printf("inputs_sha256     = %q\nanswers_sha256    = %q\n", inSum, ansSum)
	if inSum != c.lock.InputsSHA256 || ansSum != c.lock.AnswersSHA256 {
		if c.check {
			return errors.New("archive --check: the rebuilt archives differ from corpus.lock")
		}
		logf("archive: these differ from corpus.lock; a pin change PR records them there")
	} else if c.check {
		fmt.Println("archive --check: both archives match corpus.lock")
	}
	return nil
}

func cmdVerify(args []string) error {
	c, err := flags("verify", args, false)
	if err != nil {
		return err
	}
	if c.inputs == "" && c.answers == "" {
		return errors.New("verify: give --inputs, --answers or both")
	}
	pin := pinOf(c.lock)
	for _, a := range []struct{ path, kind, want string }{
		{c.inputs, archive.KindInputs, c.lock.InputsSHA256},
		{c.answers, archive.KindAnswers, c.lock.AnswersSHA256},
	} {
		if a.path == "" {
			continue
		}
		got, err := archive.Open(a.path, a.kind, a.want, pin)
		if err != nil {
			return err
		}
		fmt.Printf("%s: %s archive ok, sha256 %s, %d files\n", a.path, a.kind, got.SHA256, len(got.Files))
	}
	return nil
}

// pinArchives are the two reference archives of a pin while they are built.
type pinArchives struct {
	in, ans *archive.Writer
	libs    []corpus.LibFile
}

// newPinArchives starts both archives; with empty paths they are only hashed.
func newPinArchives(l *lock.Lock, co *corpus.Corpus, inPath, ansPath string) (*pinArchives, error) {
	libs, err := co.LibFiles()
	if err != nil {
		return nil, err
	}
	lic, err := co.LicenseFiles()
	if err != nil {
		return nil, err
	}
	return startArchives(pinOf(l), libs, lic, inPath, ansPath)
}

func startArchives(pin archive.Pin, libs []corpus.LibFile, lic map[string][]byte, inPath, ansPath string) (*pinArchives, error) {
	in, err := archive.Create(inPath, archive.KindInputs, pin, parserVersion)
	if err != nil {
		return nil, err
	}
	ans, err := archive.Create(ansPath, archive.KindAnswers, pin, parserVersion)
	if err != nil {
		in.Abort()
		return nil, err
	}
	a := &pinArchives{in: in, ans: ans, libs: libs}
	for _, w := range []*archive.Writer{in, ans} {
		for _, n := range archive.LicenseFiles {
			if err := w.Put(n, lic[n]); err != nil {
				a.abort()
				return nil, err
			}
		}
	}
	return a, nil
}

// put adds one file of the reference to the archive that holds it.
func (a *pinArchives) put(name string, data []byte) error {
	if strings.HasPrefix(name, "types/") {
		return a.ans.Put(name, data)
	}
	return a.in.Put(name, data)
}

func (a *pinArchives) abort() {
	a.in.Abort()
	a.ans.Abort()
}

// close finishes both archives and returns their sha256.
func (a *pinArchives) close(counts *Counts) (inSum, ansSum string, err error) {
	if err = a.in.SetExtra("lib_files", a.libs); err == nil {
		err = a.ans.SetExtra("counts", counts)
	}
	if err == nil {
		inSum, err = a.in.Close()
	}
	if err == nil {
		ansSum, err = a.ans.Close()
	}
	if err != nil {
		a.abort()
		return "", "", err
	}
	return inSum, ansSum, nil
}
