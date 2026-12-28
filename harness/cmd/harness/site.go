package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ericsssan/ts-conformance/harness/internal/adapter"
	"github.com/ericsssan/ts-conformance/harness/internal/safetext"
	"github.com/ericsssan/ts-conformance/harness/internal/site"
)

// cmdSite builds the results pages from run summaries. It takes only those
// publish-check accepts, and writes nothing unless all of them are. It
// publishes nothing.
func cmdSite(args []string) error {
	fs := flag.NewFlagSet("site", flag.ContinueOnError)
	var lockPath, configPath, adaptersDir, readme, commit, out string
	fs.StringVar(&lockPath, "lock", "corpus.lock", "path to corpus.lock")
	fs.StringVar(&configPath, "config", "harness.toml", "path to harness.toml")
	fs.StringVar(&adaptersDir, "adapters", "adapters", "adapters directory")
	fs.StringVar(&readme, "readme", "README.md", "README whose Disclaimer section starts every page")
	fs.StringVar(&commit, "commit", "", "the ts-conformance commit the runs were made from, shown in the reproduce commands")
	fs.StringVar(&out, "out", "", "write the site here (must not exist or be empty)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if out == "" || commit == "" || fs.NArg() == 0 {
		return errors.New("site: --commit, --out and one or more summary.json files are required")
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
	for _, p := range fs.Args() {
		s, err := checkSummary(p, repo, adaptersDir)
		if err != nil {
			return fmt.Errorf("%s: %w", safetext.Quote(p), err)
		}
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
	pages, err := site.Build(in)
	if err != nil {
		return err
	}
	if err := emptyDir(out); err != nil {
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
	return nil
}
