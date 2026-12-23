// span-roundtrip is a reference-side audit of the pinned tsgo span dump.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ericsssan/ts-conformance/harness/internal/corpus"
	"github.com/ericsssan/ts-conformance/harness/internal/lock"
	"github.com/ericsssan/ts-conformance/harness/internal/testcase"
)

const commit = "1e4744d68260a7cb91b62b12edc3f6a2187faaf1"

var seed = [][2]string{
	{"compiler", "abstractPropertyBasics(target=es2015).types"},
	{"compiler", "checkJsxNotSetError.types"},
	{"compiler", "extendedUnicodePlaneIdentifiers.types"},
	{"compiler", "extendedUnicodePlaneIdentifiersJSDoc.types"},
	{"compiler", "declarationEmitReexportedSymlinkReference.types"},
	{"compiler", "forLoopEndingMultilineComments.types"},
	{"conformance", "conditionalTypes1.types"},
}

type request struct {
	Test             string
	CurrentDirectory string
	Options          map[string]string
	Symlinks         map[string]string
	Files            []struct{ Name, Text string }
}

func main() {
	dumper := flag.String("dumper", "", "absolute path to the pinned dumper binary")
	suite := flag.String("suite", "seed", "seed, compiler, or conformance")
	offset := flag.Int("offset", 0, "starting index in the sorted suite")
	limit := flag.Int("limit", 50, "number of baselines to check (maximum 100)")
	flag.Parse()
	if *offset < 0 || *limit < 1 || *limit > 100 || !filepath.IsAbs(*dumper) || flag.NArg() != 0 ||
		(*suite != "seed" && *suite != "compiler" && *suite != "conformance") ||
		(*suite == "seed" && *offset != 0) {
		flag.Usage()
		os.Exit(2)
	}
	os.Exit(run(*dumper, *suite, *offset, *limit))
}

func run(dumper, suite string, offset, limit int) int {
	l, err := lock.Load("corpus.lock")
	if err != nil {
		return fail(err)
	}
	if l.Commit != commit {
		return fail(fmt.Errorf("span dumper pins %s, corpus pins %s", commit, l.Commit))
	}
	cache, err := corpus.CacheRoot()
	if err != nil {
		return fail(err)
	}
	c, err := corpus.Open(l, cache)
	if err != nil {
		return fail(err)
	}
	root, err := os.OpenRoot(c.TestsDir)
	if err != nil {
		return fail(err)
	}
	defer root.Close()
	scratch, err := os.MkdirTemp("", "span-roundtrip-")
	if err != nil {
		return fail(err)
	}
	defer os.RemoveAll(scratch)

	batch := seed
	if suite != "seed" {
		paths, err := filepath.Glob(filepath.Join(c.SuitePaths(suite).BaselineDir, "*.types"))
		if err != nil {
			return fail(err)
		}
		if offset >= len(paths) {
			return fail(fmt.Errorf("offset %d outside suite of %d baselines", offset, len(paths)))
		}
		batch = nil
		for _, p := range paths[offset:min(offset+limit, len(paths))] {
			batch = append(batch, [2]string{suite, filepath.Base(p)})
		}
	}
	return runBatch(suite, offset, batch, func(test string, item [2]string, spans *spanCounts) (string, error) {
		return compare(dumper, scratch, test, filepath.Join(c.SuitePaths(item[0]).BaselineDir, item[1]), root, spans)
	})
}

func runBatch(suite string, offset int, batch [][2]string, compareCase func(string, [2]string, *spanCounts) (string, error)) int {
	matched, mismatched, skipped := 0, 0, 0
	var spans spanCounts
	for _, item := range batch {
		test := item[0] + "/" + strings.TrimSuffix(item[1], ".types")
		reason, err := compareCase(test, item, &spans)
		if suite == "seed" && err == nil {
			err = checkSeedSkip(test, reason)
		}
		switch {
		case err != nil:
			mismatched++
			fmt.Printf("MISMATCH %s: %v\n", test, err)
		case reason != "":
			skipped++
			fmt.Printf("SKIP %s: %s\n", test, reason)
		default:
			matched++
		}
	}
	fmt.Printf("%s offset=%d checked=%d matched=%d mismatched=%d skipped=%d\n",
		suite, offset, len(batch), matched, mismatched, skipped)
	fmt.Printf("spans compared=%d ambiguous=%d unanchored=%d\n", spans.compared, spans.ambiguous, spans.unanchored)
	if suite == "seed" && skipped != 1 {
		return fail(fmt.Errorf("seed skipped %d cases, expected exactly one", skipped))
	}
	if mismatched > 0 || matched == 0 {
		return 1
	}
	return 0
}

func fail(err error) int {
	fmt.Fprintln(os.Stderr, err)
	return 1
}

func checkSeedSkip(test, reason string) error {
	expected := ""
	if test == "compiler/declarationEmitReexportedSymlinkReference" {
		expected = linkSkip
	}
	if reason != expected {
		return fmt.Errorf("seed skip reason %q, expected %q", reason, expected)
	}
	return nil
}

const linkSkip = "link directive is not supported"

func compare(dumper, scratch, test, baselinePath string, root *os.Root, spans *spanCounts) (string, error) {
	want, err := os.ReadFile(baselinePath)
	if err != nil {
		return "", err
	}
	// The header locates the input case. No section text or types go into
	// the request. Compare the complete original byte slice after rendering.
	first, _, _ := bytes.Cut(want, []byte("\n"))
	header, ok := strings.CutPrefix(strings.TrimSuffix(string(first), "\r"), "//// [")
	header, suffix := strings.CutSuffix(header, "] ////")
	if !ok || !suffix || !strings.HasPrefix(header, "tests/cases/") || path.Clean(header) != header {
		return "", fmt.Errorf("invalid case header %q", first)
	}
	src, err := fs.ReadFile(root.FS(), filepath.FromSlash(header))
	if err != nil {
		return "", err
	}
	source := testcase.Decode(src)
	tc := testcase.Split(source, header)
	settings := testcase.Settings(source)
	opts, ok := testcase.VariantOptions(settings, path.Base(test))
	switch {
	case !ok:
		return "", fmt.Errorf("variant option differs from case directives")
	case !utf8.ValidString(source):
		return "invalid UTF-8 after case decoding", nil
	case tc.InvalidPath != "":
		return "invalid virtual path: " + tc.InvalidPath, nil
	case opts["libfiles"] != "":
		return "requires upstream tests/lib fixtures", nil
	case settings["link"] != "":
		return linkSkip, nil
	}
	req := request{Test: test, CurrentDirectory: tc.CurrentDirectory, Options: opts, Symlinks: tc.Symlinks}
	for _, unit := range tc.Units {
		switch strings.ToLower(path.Base(unit.Name)) {
		case "tsconfig.json", "jsconfig.json":
			return "embedded project config is not supported", nil
		}
		if strings.Contains(unit.Content, "/.lib/") {
			return "requires upstream tests/lib fixtures", nil
		}
		req.Files = append(req.Files, struct{ Name, Text string }{unit.Path, unit.Content})
	}
	b, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	out := filepath.Join(scratch, "spans.jsonl")
	if err := os.Remove(out); err != nil && !os.IsNotExist(err) {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, dumper, "-test.run=^TestDumpSpans$", "-span-output="+out)
	cmd.Dir = scratch
	cmd.Env = []string{"GOMAXPROCS=4"}
	cmd.Stdin = bytes.NewReader(b)
	if log, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("dumper: %w: %s", err, log)
	}
	f, err := os.Open(out)
	if err != nil {
		return "", fmt.Errorf("dumper produced no span output: %w", err)
	}
	defer f.Close()
	var facts []fact
	got, err := render(header, test, tc.Units, f, func(f fact) { facts = append(facts, f) })
	if err != nil {
		return "", err
	}
	if err := difference(want, []byte(got)); err != nil {
		return "", err
	}
	return "", spans.auditSpans(test, want, tc.Units, facts)
}

func difference(want, got []byte) error {
	if bytes.Equal(want, got) {
		return nil
	}
	i := 0
	for i < len(want) && i < len(got) && want[i] == got[i] {
		i++
	}
	return fmt.Errorf("byte %d (committed %d bytes, rendered %d bytes): committed %q, rendered %q",
		i, len(want), len(got), want[i:min(i+40, len(want))], got[i:min(i+40, len(got))])
}
