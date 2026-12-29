package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/ericsssan/ts-conformance/harness/internal/adapter"
	"github.com/ericsssan/ts-conformance/harness/internal/config"
	"github.com/ericsssan/ts-conformance/harness/internal/lock"
	"github.com/ericsssan/ts-conformance/harness/internal/normalise"
	"github.com/ericsssan/ts-conformance/harness/internal/safetext"
	"github.com/ericsssan/ts-conformance/harness/internal/score"
)

// repoFiles are corpus.lock and harness.toml with the sha256 of the bytes
// that were parsed.
type repoFiles struct {
	lock                     *lock.Lock
	config                   *config.Config
	lockSHA256, configSHA256 string
}

func loadRepo(lockPath, configPath string) (*repoFiles, error) {
	lb, err := os.ReadFile(lockPath)
	if err != nil {
		return nil, err
	}
	cb, err := os.ReadFile(configPath)
	if err != nil {
		return nil, err
	}
	r := &repoFiles{lockSHA256: sha256Hex(lb), configSHA256: sha256Hex(cb)}
	if r.lock, err = lock.Parse(string(lb)); err != nil {
		return nil, err
	}
	if r.config, err = config.Parse(string(cb)); err != nil {
		return nil, err
	}
	return r, nil
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// dirSHA256 hashes every file of an adapter's directory, by name and
// content, in name order.
func dirSHA256(dir string) (string, error) {
	h := sha256.New()
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s is not a regular file", safetext.Quote(p))
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%q %d\n", filepath.ToSlash(rel), len(b))
		h.Write(b)
		return nil
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// checkerVersion is the version to record: the pin for the tsgo row, else
// adapter.toml's, else what --checker-version gave. A flag that contradicts
// the repository is an error, and so is a version that does not say which
// checker was measured.
func checkerVersion(ad *adapter.Adapter, l *lock.Lock, given string) (string, error) {
	pinned := ad.Version
	if ad.Name == tsgoAdapter {
		pinned = l.Tag + " (" + l.Commit + ")"
	}
	v := pinned
	switch {
	case pinned != "" && given != "" && given != pinned:
		return "", fmt.Errorf("run: --checker-version %q, but the repository pins %q", given, pinned)
	case pinned == "":
		v = given
	}
	if v != "" && !fixedVersion(v) {
		return "", fmt.Errorf("run: bad checker version %s; give a release tag with a version number (v1.2.3) or a commit", safetext.Quote(v))
	}
	return v, nil
}

// fixedVersionRE is a commit, or a release tag with a version number of at
// least two parts, optionally after a name (release/ezno-0.0.23) and before a
// semver suffix (-rc.1). Either may have a commit in parentheses after it.
var fixedVersionRE = regexp.MustCompile(`^([0-9a-fA-F]{7,40}|([A-Za-z][A-Za-z0-9_.]*[/_-])*v?[0-9]+(\.[0-9]+)+([+-][A-Za-z0-9._+-]*)?)( \([0-9a-fA-F]{7,40}\))?$`)

// fixedVersion reports whether v names a release or commit, not a branch or
// another name that moves. A ref is taken only from refs/tags/.
func fixedVersion(v string) bool {
	v = strings.TrimPrefix(v, "refs/tags/")
	return adapter.ValidVersion(v) && fixedVersionRE.MatchString(v) && !strings.HasPrefix(v, "refs/")
}

// testStatuses are the names `harness run` counts tests under.
var testStatuses = []string{score.StatusOK, score.StatusCrash, score.StatusParseError, score.StatusUnsupportedOptions,
	score.StatusTimeout, score.StatusOOM, score.StatusOutputLimit, score.StatusDiskLimit, score.StatusProtocolError,
	score.StatusInvalidPath}

// publishable refuses a run summary whose numbers must not be published. It
// fails closed: the summary has to say it is a complete run of the pinned
// inputs, in a container with the adapter's pinned image, with the lock,
// config and adapter of this checkout, that passed the harness self-check.
// The values are the run's own record: this catches a run of something else,
// not a summary edited by hand.
func publishable(s *RunSummary, repo *repoFiles, adaptersDir string) error {
	var why []string
	refuse := func(bad bool, reason string) {
		if bad {
			why = append(why, reason)
		}
	}
	refuse(s.DebugOnly, "marked debug_only")
	refuse(s.ImagePin != "digest", `image_pin is not "digest"`)
	refuse(s.Sandbox != "docker" && s.Sandbox != "podman", "not run in a container")
	refuse(s.Partial, "partial")
	refuse(s.Aborted != "", "aborted")
	refuse(!s.SelfCheckPassed, "the harness self-check did not pass")

	l := repo.lock
	refuse(s.LockSHA256 != repo.lockSHA256, "lock_sha256 is not this corpus.lock")
	refuse(s.ConfigSHA256 != repo.configSHA256, "config_sha256 is not this harness.toml")
	refuse(s.Tag != l.Tag || s.Commit != l.Commit, "not the pinned TypeScript")
	refuse(l.InputsSHA256 == "" || s.InputsSHA256 != l.InputsSHA256, "inputs_sha256 is not the pinned inputs")
	refuse(l.AnswersSHA256 == "" || s.AnswersSHA256 != l.AnswersSHA256, "answers_sha256 is not the pinned answers")
	refuse(s.ParserVersion != parserVersion, "another parser_version")
	refuse(s.Summary.NormaliserVersion != normalise.Version, "another normaliser_version")
	// left is compared before it is reduced, so no sum can overflow.
	left, over := s.Tests, false
	for name, c := range s.Statuses {
		refuse(!slices.Contains(testStatuses, name), "unknown status "+safetext.Quote(name))
		refuse(c < 0, "negative status count")
		if c > left {
			over = true
		} else if c > 0 {
			left -= c
		}
	}
	refuse(s.Tests <= 0 || over || left != 0, "statuses do not add up to tests")

	refuse(s.PlaceholderAnswer < 0 || s.Restarts < 0 || s.Seconds < 0, "negative count")
	all := s.Summary.All
	refuse(!possible(all) || !possibleSubset(s.Summary.Unambiguous, all) || !possibleSubset(s.Summary.NoErrorTests, all),
		"impossible metrics")
	if by := s.Summary.ByLanguage; by != nil {
		refuse(!languagePartition(by, all), "by_language does not partition all")
	}
	if by := s.Summary.BySuite; by != nil {
		refuse(!suitePartition(by, l.Suites, all), "by_suite does not partition all across the pinned suites")
	}
	if impact := s.Summary.NormaliserImpact; impact != nil && possible(all) {
		refuse(!impactPartition(impact, all.Normalised-all.Exact),
			"normaliser_impact does not partition normalised-only matches")
	}
	// The self-check of a run fails without entries of both.
	refuse(all.N <= 0 || s.Summary.Unambiguous.N <= 0, "no entries scored")
	// A placeholder answer is scored as declined.
	refuse(s.PlaceholderAnswer > all.Declined(), "more placeholder_answers than declined entries")

	ad, err := adapter.Load(adaptersDir, s.Checker)
	if err != nil {
		refuse(true, "no adapter for the checker: "+safetext.Quote(err.Error()))
	} else {
		sum, err := dirSHA256(ad.Dir)
		if err != nil {
			return err
		}
		refuse(s.AdapterSHA256 != sum, "adapter_sha256 is not this adapter")
		refuse(s.Repository != ad.Repository || s.Kind != ad.Kind, "repository or kind differ from the adapter's")
		refuse(ad.Image == "" || s.Image != ad.Image, "not the adapter's image")
		_, err = checkerVersion(ad, l, s.CheckerVersion)
		refuse(s.CheckerVersion == "" || err != nil, "no checker_version, or not the pinned one")
	}
	if why != nil {
		return errors.New("not publishable: " + strings.Join(why, ", "))
	}
	return nil
}

// possible reports whether scoring some entries can give c.
func possible(c score.Counts) bool {
	return c.Exact >= 0 && c.Exact <= c.Normalised && c.Normalised <= c.Covered && c.Covered <= c.N &&
		c.TrivialMatches >= 0 && c.TrivialMatches <= c.Normalised
}

func impactPartition(impact *score.NormaliserImpact, left int) bool {
	for _, count := range [...]int{impact.Whitespace, impact.MemberOrder, impact.Separators} {
		if count < 0 || count > left {
			return false
		}
		left -= count
	}
	return left == 0
}

// possibleSubset reports whether c can count some of the entries all counts:
// both c and the rest must be possible.
func possibleSubset(c, all score.Counts) bool {
	return possible(c) && possible(countsDifference(all, c))
}

func countsDifference(all, c score.Counts) score.Counts {
	return score.Counts{N: all.N - c.N, Covered: all.Covered - c.Covered, Exact: all.Exact - c.Exact,
		Normalised: all.Normalised - c.Normalised, TrivialMatches: all.TrivialMatches - c.TrivialMatches}
}

func languagePartition(by *score.LanguageCounts, all score.Counts) bool {
	return countsPartition(all, by.TS, by.TSX, by.DTS, by.JS, by.JSX, by.MTS, by.CTS, by.Other)
}

func suitePartition(by map[string]score.Counts, suites []string, all score.Counts) bool {
	pinned := make(map[string]struct{}, len(suites))
	for _, suite := range suites {
		pinned[suite] = struct{}{}
	}
	if len(by) != len(pinned) {
		return false
	}
	buckets := make([]score.Counts, 0, len(pinned))
	for suite := range pinned {
		bucket, ok := by[suite]
		if !ok {
			return false
		}
		buckets = append(buckets, bucket)
	}
	return countsPartition(all, buckets...)
}

func countsPartition(left score.Counts, buckets ...score.Counts) bool {
	for _, c := range buckets {
		// Subtract only possible counts so no intermediate difference can overflow.
		if !possible(left) || !possible(c) {
			return false
		}
		left = countsDifference(left, c)
	}
	return left == (score.Counts{})
}

// cmdPublishCheck fails unless every summary.json given may be published
// from this checkout. Whatever publishes results runs it first.
func cmdPublishCheck(args []string) error {
	fs := flag.NewFlagSet("publish-check", flag.ContinueOnError)
	var lockPath, configPath, adaptersDir string
	fs.StringVar(&lockPath, "lock", "corpus.lock", "path to corpus.lock")
	fs.StringVar(&configPath, "config", "harness.toml", "path to harness.toml")
	fs.StringVar(&adaptersDir, "adapters", "adapters", "adapters directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return errors.New("publish-check: give one or more summary.json files")
	}
	repo, err := loadRepo(lockPath, configPath)
	if err != nil {
		return err
	}
	for _, p := range fs.Args() {
		if _, err := checkSummary(p, repo, adaptersDir); err != nil {
			return fmt.Errorf("%s: %w", safetext.Quote(p), err)
		}
	}
	return nil
}

// maxSummaryBytes is far above what a run writes.
const maxSummaryBytes = 1 << 20

// checkSummary is checkSummaryBytes of the file at path.
func checkSummary(path string, repo *repoFiles, adaptersDir string) (*RunSummary, error) {
	b, err := readCapped(path, maxSummaryBytes)
	if err != nil {
		return nil, errors.New(safetext.Quote(err.Error()))
	}
	return checkSummaryBytes(b, repo, adaptersDir)
}

// checkSummaryBytes decodes one summary.json strictly: it must hold exactly what
// the harness would write for the values read from it, so that no field or
// metric is missing, null, unknown, in another letter case or inconsistent
// with another. The optional breakdowns may be absent in older
// summaries. Errors from reading and decoding can repeat the file's
// bytes, so they are quoted. It returns the summary only if it may be
// published.
func checkSummaryBytes(b []byte, repo *repoFiles, adaptersDir string) (*RunSummary, error) {
	bad := func(err error) error { return fmt.Errorf("not publishable: %w", err) }
	badDecode := func(err error) error { return bad(errors.New(safetext.Quote(err.Error()))) }
	if err := checkKeys(b); err != nil {
		return nil, badDecode(err)
	}
	var s RunSummary
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, badDecode(err)
	}
	written, err := json.Marshal(&s)
	if err != nil {
		return nil, badDecode(err)
	}
	var got, want any
	if err := json.Unmarshal(b, &got); err != nil {
		return nil, badDecode(err)
	}
	if err := json.Unmarshal(written, &want); err != nil {
		return nil, badDecode(err)
	}
	if d := firstDiff("summary.json", got, want); d != "" {
		return nil, bad(errors.New(d))
	}
	if err := publishable(&s, repo, adaptersDir); err != nil {
		return nil, err
	}
	return &s, nil
}

// readCapped reads a regular file of at most max bytes.
func readCapped(path string, max int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil {
		return nil, err
	} else if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err == nil && int64(len(b)) > max {
		err = fmt.Errorf("%s is over %d bytes", path, max)
	}
	return b, err
}

// firstDiff says where got, the decoded JSON at path at, differs from want,
// or returns "".
func firstDiff(at string, got, want any) string {
	g, gok := got.(map[string]any)
	w, wok := want.(map[string]any)
	if !gok || !wok {
		if reflect.DeepEqual(got, want) {
			return ""
		}
		return safetext.Quote(at) + " is not what the harness writes"
	}
	keys := slices.Collect(maps.Keys(w))
	for k := range g {
		if _, ok := w[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	for _, k := range keys {
		p := at + "." + k
		gv, gok := g[k]
		wv, wok := w[k]
		switch {
		case !gok:
			return "no field " + safetext.Quote(p)
		case !wok:
			return "unknown field " + safetext.Quote(p)
		}
		if d := firstDiff(p, gv, wv); d != "" {
			return d
		}
	}
	return ""
}

// checkKeys refuses data that is not one JSON value, or has an object with
// two keys that are equal when letter case is ignored: a reader that takes
// the other one would see another summary.
func checkKeys(b []byte) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	var value func(depth int) error
	value = func(depth int) error {
		t, err := dec.Token()
		if err != nil {
			return err
		}
		d, ok := t.(json.Delim)
		if !ok {
			return nil
		}
		if depth > 32 {
			return errors.New("nested too deeply")
		}
		seen := map[string]bool{}
		for dec.More() {
			if d == '{' {
				k, err := dec.Token()
				if err != nil {
					return err
				}
				name, _ := k.(string)
				if f := foldCase(name); seen[f] {
					return fmt.Errorf("repeated key %s", safetext.Quote(name))
				} else {
					seen[f] = true
				}
			}
			if err := value(depth + 1); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	}
	if err := value(0); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("data after the summary")
	}
	return nil
}

// foldCase maps every rune to the smallest one of its case fold orbit, as
// encoding/json does when it matches names.
func foldCase(s string) string {
	return strings.Map(func(r rune) rune {
		for {
			n := unicode.SimpleFold(r)
			if n <= r {
				return n
			}
			r = n
		}
	}, s)
}
