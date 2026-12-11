// Command harness is the ts-conformance harness.
//
//	harness fetch                    fetch the pinned corpus into the cache
//	harness reference --out DIR      write tier 1 reference records and counts
//	harness selfcheck --out DIR      reference, then score it against itself
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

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
	switch os.Args[1] {
	case "fetch":
		err = cmdFetch(os.Args[2:])
	case "reference":
		_, _, err = cmdReference(os.Args[2:], "reference")
	case "selfcheck":
		err = cmdSelfcheck(os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "harness:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: harness fetch|reference|selfcheck [--lock corpus.lock] [--out DIR]")
	os.Exit(2)
}

type common struct {
	lockPath string
	out      string
	filter   string
}

func flags(name string, args []string, needOut bool) (*common, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	c := &common{}
	fs.StringVar(&c.lockPath, "lock", "corpus.lock", "path to corpus.lock")
	fs.StringVar(&c.out, "out", "", "output directory (must not exist or be empty)")
	fs.StringVar(&c.filter, "filter", "", "only baselines whose file name matches this glob (debugging; counts are partial)")
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if needOut && c.out == "" {
		return nil, errors.New(name + ": --out is required")
	}
	return c, nil
}

func logf(s string) { fmt.Fprintln(os.Stderr, s) }

func cmdFetch(args []string) error {
	c, err := flags("fetch", args, false)
	if err != nil {
		return err
	}
	l, err := lock.Load(c.lockPath)
	if err != nil {
		return err
	}
	root, err := corpus.CacheRoot()
	if err != nil {
		return err
	}
	_, err = corpus.Fetch(l, root, logf)
	return err
}

// Counts is written to <out>/counts.json.
type Counts struct {
	Tag            string                   `json:"typescript_tag"`
	Commit         string                   `json:"typescript_commit"`
	Layout         string                   `json:"layout"`
	Suites         []*reference.SuiteCounts `json:"suites"`
	Total          reference.SuiteCounts    `json:"total"`
	ParserVersion  string                   `json:"parser_version"`
	TestsCommit    string                   `json:"tests_commit"`
	AnchorSourceOf string                   `json:"anchor_source"`
}

const parserVersion = "1"

func cmdReference(args []string, name string) (*common, *Counts, error) {
	c, err := flags(name, args, true)
	if err != nil {
		return nil, nil, err
	}
	l, err := lock.Load(c.lockPath)
	if err != nil {
		return nil, nil, err
	}
	root, err := corpus.CacheRoot()
	if err != nil {
		return nil, nil, err
	}
	co, err := corpus.Open(l, root)
	if err != nil {
		return nil, nil, err
	}
	if ents, err := os.ReadDir(c.out); err == nil && len(ents) > 0 {
		return nil, nil, fmt.Errorf("%s is not empty", c.out)
	}
	typesDir := filepath.Join(c.out, "types")
	counts := Counts{Tag: l.Tag, Commit: l.Commit, Layout: l.Layout, ParserVersion: parserVersion,
		TestsCommit: l.Commit, AnchorSourceOf: "test case files split as tsgo's runner does"}
	if l.Layout == lock.LayoutSubmodule {
		counts.TestsCommit = l.SubmoduleCommit
	}
	counts.Total.Suite = "total"
	for _, s := range l.Suites {
		p := co.SuitePaths(s)
		logf("reference " + s)
		sc, err := reference.BuildSuite(s, p.BaselineDir, p.TestsRoot, typesDir, c.filter)
		if err != nil {
			return nil, nil, err
		}
		counts.Suites = append(counts.Suites, sc)
		t := &counts.Total
		t.BaselineFiles += sc.BaselineFiles
		t.Variants += sc.Variants
		t.ErrorTests += sc.ErrorTests
		t.Sections += sc.Sections
		t.MissingTestFile += sc.MissingTestFile
		t.UnmatchedSections += sc.UnmatchedSections
		t.MisalignedSections += sc.MisalignedSections
		t.DuplicateUnits += sc.DuplicateUnits
		t.Stats.Add(sc.Stats)
	}
	b, _ := json.MarshalIndent(counts, "", "  ")
	if err := os.WriteFile(filepath.Join(c.out, "counts.json"), append(b, '\n'), 0o644); err != nil {
		return nil, nil, err
	}
	fmt.Println(string(b))
	return c, &counts, nil
}

// SelfCheck is the tier 1 self-check result: parsed baselines scored against
// themselves. It checks the parser and the scorer only (DESIGN.md 4.4).
type SelfCheck struct {
	Summary score.Summary `json:"summary"`
	// Distinct reference type strings, and how many the normaliser's full
	// grammar parsed (the rest get whitespace normalisation only).
	TypeStrings        int  `json:"type_strings"`
	TypeStringsGrammar int  `json:"type_strings_grammar"`
	Pass               bool `json:"pass"`
}

// Self-check limits on the reference at the pin (v7.0.2). Lowering them is
// fine; raising them needs a reason in the pull request.
const (
	maxUnanchored = 678
	maxMisaligned = 3
)

func cmdSelfcheck(args []string) error {
	c, counts, err := cmdReference(args, "selfcheck")
	if err != nil {
		return err
	}
	res, err := selfScore(filepath.Join(c.out, "types"))
	if err != nil {
		return err
	}
	fails := selfCheckFailures(res.Summary, &counts.Total, c.filter != "")
	res.Pass = len(fails) == 0
	b, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(b))
	a := res.Summary.All
	fmt.Printf("self-check: N=%d covered=%s exact=%s normalised=%s (of covered: exact %s); unambiguous exact=%s; pass=%v\n",
		a.N, score.Pct(a.Covered, a.N), score.Pct(a.Exact, a.N), score.Pct(a.Normalised, a.N),
		score.Pct(a.Exact, a.Covered), score.Pct(res.Summary.Unambiguous.Exact, res.Summary.Unambiguous.N), res.Pass)
	if !res.Pass {
		return errors.New("self-check failed: " + strings.Join(fails, "; "))
	}
	return nil
}

// selfCheckFailures applies the scorer's self-check and the corpus limits.
// With a --filter the run is partial and the limits are not applied, but
// something must still be checked.
func selfCheckFailures(s score.Summary, t *reference.SuiteCounts, partial bool) []string {
	f := score.SelfCheckFailures(s, t.Unanchored)
	if t.MissingTestFile != 0 {
		f = append(f, fmt.Sprintf("%d baselines without a test file", t.MissingTestFile))
	}
	if !partial {
		if t.Unanchored > maxUnanchored {
			f = append(f, fmt.Sprintf("unanchored %d > %d", t.Unanchored, maxUnanchored))
		}
		if t.MisalignedSections > maxMisaligned {
			f = append(f, fmt.Sprintf("misaligned sections %d > %d", t.MisalignedSections, maxMisaligned))
		}
	}
	return f
}

// selfScore scores every record under typesDir against its own type, as a
// perfect checker would answer every query it is sent.
func selfScore(typesDir string) (*SelfCheck, error) {
	sc := score.New(normalise.Normalise, normalise.Version)
	seen := map[string]bool{}
	res := &SelfCheck{}
	var files []string
	err := filepath.WalkDir(typesDir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".jsonl") {
			files = append(files, p)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	for _, p := range files {
		f, err := os.Open(p)
		if err != nil {
			return nil, err
		}
		s := bufio.NewScanner(f)
		s.Buffer(make([]byte, 1<<20), 64<<20)
		for s.Scan() {
			var r reference.Record
			if err := json.Unmarshal(s.Bytes(), &r); err != nil {
				f.Close()
				return nil, fmt.Errorf("%s: %v", p, err)
			}
			if !seen[r.Type] {
				seen[r.Type] = true
				res.TypeStrings++
				if _, ok := normalise.Parse(r.Type); ok {
					res.TypeStringsGrammar++
				}
			}
			answer := r.Type
			sc.Add(&r, &answer)
		}
		f.Close()
		if err := s.Err(); err != nil {
			return nil, fmt.Errorf("%s: %v", p, err)
		}
	}
	res.Summary = sc.S
	return res, nil
}
