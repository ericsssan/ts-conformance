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
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"unicode"

	"github.com/ericsssan/ts-conformance/harness/internal/adapter"
	"github.com/ericsssan/ts-conformance/harness/internal/config"
	"github.com/ericsssan/ts-conformance/harness/internal/lock"
	"github.com/ericsssan/ts-conformance/harness/internal/normalise"
	"github.com/ericsssan/ts-conformance/harness/internal/safetext"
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
// the repository is an error.
func checkerVersion(ad *adapter.Adapter, l *lock.Lock, given string) (string, error) {
	pinned := ad.Version
	if ad.Name == tsgoAdapter {
		pinned = l.Tag + " (" + l.Commit + ")"
	}
	switch {
	case pinned != "" && given != "" && given != pinned:
		return "", fmt.Errorf("run: --checker-version %q, but the repository pins %q", given, pinned)
	case pinned != "":
		return pinned, nil
	case given != "" && !adapter.ValidVersion(given):
		return "", fmt.Errorf("run: bad --checker-version %q", given)
	}
	return given, nil
}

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
	n := 0
	for _, c := range s.Statuses {
		n += c
	}
	refuse(s.Tests <= 0 || n != s.Tests, "statuses do not add up to tests")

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
		if err := checkSummary(p, repo, adaptersDir); err != nil {
			return fmt.Errorf("%s: %w", safetext.Quote(p), err)
		}
	}
	return nil
}

func checkSummary(path string, repo *repoFiles, adaptersDir string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	bad := func(err error) error { return fmt.Errorf("not publishable: %w", err) }
	if err := checkKeys(b); err != nil {
		return bad(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(b, &fields); err != nil {
		return bad(err)
	}
	// encoding/json matches field names in any letter case; only the names
	// as written are accepted.
	known := summaryFields()
	for k := range fields {
		if !known[k] {
			return bad(fmt.Errorf("unknown field %s", safetext.Quote(k)))
		}
	}
	for _, k := range []string{"debug_only", "partial", "aborted"} {
		if v, ok := fields[k]; !ok || string(v) == "null" {
			return bad(fmt.Errorf("no %s field", k))
		}
	}
	var s RunSummary
	if err := json.Unmarshal(b, &s); err != nil {
		return bad(err)
	}
	return publishable(&s, repo, adaptersDir)
}

// summaryFields are the JSON names of RunSummary.
func summaryFields() map[string]bool {
	m := map[string]bool{}
	t := reflect.TypeFor[RunSummary]()
	for i := range t.NumField() {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		m[name] = true
	}
	return m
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
