package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ericsssan/ts-conformance/harness/internal/adapter"
	"github.com/ericsssan/ts-conformance/harness/internal/safetext"
	"github.com/ericsssan/ts-conformance/harness/internal/site"
)

// cmdSite builds the results pages from run summaries. It takes only those
// publish-check accepts. It publishes nothing.
//
// Summaries given as arguments are all used, or nothing is written. With
// --results there is a row for every adapter: see readResults.
func cmdSite(args []string) error {
	fs := flag.NewFlagSet("site", flag.ContinueOnError)
	var lockPath, configPath, adaptersDir, readme, commit, out, results string
	hashes := map[string]string{}
	fs.StringVar(&lockPath, "lock", "corpus.lock", "path to corpus.lock")
	fs.StringVar(&configPath, "config", "harness.toml", "path to harness.toml")
	fs.StringVar(&adaptersDir, "adapters", "adapters", "adapters directory")
	fs.StringVar(&readme, "readme", "README.md", "README whose Disclaimer section starts every page")
	fs.StringVar(&commit, "commit", "", "the ts-conformance commit the runs were made from, shown in the reproduce commands")
	fs.StringVar(&out, "out", "", "write the site here (must not exist or be empty)")
	fs.StringVar(&results, "results", "", "read <dir>/<adapter>/summary.json of every adapter, in place of summary.json arguments")
	fs.Func("sha256", "with --results: <adapter>=<sha256 of its summary.json>, as the job that made it reports it", func(v string) error {
		name, sum, ok := strings.Cut(v, "=")
		if _, dup := hashes[name]; !ok || dup {
			return errors.New("want <adapter>=<sha256>, once per adapter")
		}
		hashes[name] = sum
		return nil
	})
	if err := fs.Parse(args); err != nil {
		return err
	}
	if out == "" || commit == "" || (results == "") == (fs.NArg() == 0) {
		return errors.New("site: --commit, --out and either --results or one or more summary.json files are required")
	}
	if results == "" && len(hashes) != 0 {
		return errors.New("site: --sha256 goes with --results")
	}
	repo, err := loadRepo(lockPath, configPath)
	if err != nil {
		return err
	}
	md, err := os.ReadFile(readme)
	if err != nil {
		return err
	}
	in := &site.Input{Commit: commit, Readme: string(md), Tag: repo.lock.Tag, TSCommit: repo.lock.Commit,
		TimeoutSecs: repo.config.Limits.TimeoutSeconds, MemoryBytes: repo.config.Limits.MemoryBytes,
		ToolMinutes: int64(toolTimeout / time.Minute)}
	var summaries []*RunSummary
	var missing []string
	for _, p := range fs.Args() {
		s, err := checkSummary(p, repo, adaptersDir)
		if err != nil {
			return fmt.Errorf("%s: %w", safetext.Quote(p), err)
		}
		summaries = append(summaries, s)
	}
	if results != "" {
		if summaries, missing, err = readResults(results, hashes, repo, adaptersDir); err != nil {
			return err
		}
	}
	for _, s := range summaries {
		ad, err := adapter.Load(adaptersDir, s.Checker)
		if err != nil {
			return err
		}
		var command string
		if ad.Kind == adapter.KindBaselines {
			command = strings.Join(ad.Run, " ")
		}
		in.Checkers = append(in.Checkers, site.Checker{Name: s.Checker, Repository: s.Repository, Version: s.CheckerVersion,
			Scope: ad.Scope, Command: command, Reference: s.Checker == tsgoAdapter, Sandbox: s.Sandbox, Summary: s.Summary, Tests: s.Tests,
			Placeholders: s.PlaceholderAnswer, Restarts: s.Restarts, Statuses: s.Statuses, Image: s.Image,
			ParserVersion: s.ParserVersion})
	}
	for _, name := range missing {
		ad, err := adapter.Load(adaptersDir, name)
		if err != nil {
			return err
		}
		in.Checkers = append(in.Checkers, site.Checker{Name: name, Scope: ad.Scope, NoResult: true})
	}
	pages, err := site.Build(in)
	if err != nil {
		return err
	}
	out, err = siteOutputDir(out)
	if err != nil {
		return err
	}
	for name, data := range pages {
		p := filepath.Join(out, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			return err
		}
	}
	if missing != nil {
		return fmt.Errorf("site: written, but with no result for %s", strings.Join(missing, ", "))
	}
	return nil
}

// siteOutputDir checks the destination and returns the path to use for page writes.
func siteOutputDir(dir string) (string, error) {
	dir = filepath.Clean(dir)
	if err := emptyDir(dir); err != nil {
		return "", err
	}
	return dir, nil
}

// readResults reads dir/<name>/summary.json for every adapter. The files come
// from the jobs that ran the checkers and are not trusted: one is used only if
// it has the sha256 its job reported, publish-check accepts it and it is of
// that adapter. The other adapters are returned as missing. Why a file was
// refused is not logged in detail, as that can repeat its figures. Without the
// tsgo row, which checks the harness, there are no results (DESIGN.md 4.4).
func readResults(dir string, hashes map[string]string, repo *repoFiles, adaptersDir string) (good []*RunSummary, missing []string, err error) {
	entries, err := os.ReadDir(adaptersDir)
	if err != nil {
		return nil, nil, err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	for name := range hashes {
		if !slices.Contains(names, name) {
			return nil, nil, fmt.Errorf("site: --sha256 of %s, which is not an adapter", safetext.Quote(name))
		}
	}
	for _, name := range names {
		s, why := readResult(filepath.Join(dir, name, "summary.json"), name, hashes[name], repo, adaptersDir)
		switch {
		case why == "":
			good = append(good, s)
		case name == tsgoAdapter:
			return nil, nil, fmt.Errorf("site: nothing written: the %s reference row: %s", name, why)
		default:
			logf("site: " + name + ": " + why)
			missing = append(missing, name)
		}
	}
	return good, missing, nil
}

// readResult returns the summary at path, or why it is not used.
func readResult(path, name, want string, repo *repoFiles, adaptersDir string) (*RunSummary, string) {
	if want == "" {
		return nil, "its job reported no summary"
	}
	b, err := readCapped(path, maxSummaryBytes)
	if err != nil {
		return nil, "no readable summary.json"
	}
	if sha256Hex(b) != want {
		return nil, "summary.json is not the one its job reported"
	}
	s, err := checkSummaryBytes(b, repo, adaptersDir)
	if err != nil {
		return nil, "publish-check refused summary.json"
	}
	if s.Checker != name {
		return nil, "summary.json is of another checker"
	}
	return s, ""
}
