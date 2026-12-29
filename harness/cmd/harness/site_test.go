package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ericsssan/ts-conformance/harness/internal/adapter"
	"github.com/ericsssan/ts-conformance/harness/internal/score"
)

const siteCommit = "0123456789abcdef0123456789abcdef01234567"

// siteRepo is publishRepo with a scope for adapter "x", and the args of
// `harness site` for it. The summary's figures are made up.
func siteRepo(t *testing.T) (dir, out string, args []string, good *RunSummary) {
	t.Helper()
	dir, flags, good := publishRepo(t)
	writeFile(t, filepath.Join(dir, "adapters", "x", "adapter.toml"), "name = \"x\"\nrepository = \"https://github.com/o/r\"\nkind = \"protocol\"\n"+
		"run = [\"{build}/a\"]\nimage = \""+testImage+"\"\nlib = \"own\"\nscope = \"<b>made up</b>\"\n")
	sum, err := dirSHA256(filepath.Join(dir, "adapters", "x"))
	if err != nil {
		t.Fatal(err)
	}
	good.AdapterSHA256 = sum
	out = filepath.Join(dir, "out")
	args = append(flags, "--readme", "../../../README.md", "--commit", siteCommit, "--out", out)
	return dir, out, args, good
}

func TestSite(t *testing.T) {
	dir, out, args, good := siteRepo(t)
	p := filepath.Join(dir, "summary.json")
	js := marshal(t, good)
	if strings.Contains(js, `"by_language"`) || strings.Contains(js, `"by_suite"`) {
		t.Fatal("historical fixture has a breakdown")
	}
	writeFile(t, p, js)
	if err := cmdSite(append(args, p)); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"index.html", "methodology.html", "checkers/x.html", "style.css"} {
		b, err := os.ReadFile(filepath.Join(out, f))
		if err != nil {
			t.Fatal(err)
		}
		if f == "checkers/x.html" {
			for _, want := range []string{
				"&lt;b&gt;made up&lt;/b&gt;", "v1.2.3",
				"The source language breakdown was not recorded for this run.",
				"The reference suite breakdown was not recorded for this run.",
			} {
				if !strings.Contains(string(b), want) {
					t.Errorf("no %q", want)
				}
			}
			for _, bad := range []string{"<th>Language</th>", "<th>Suite</th>"} {
				if strings.Contains(string(b), bad) {
					t.Errorf("historical summary has %q", bad)
				}
			}
		}
	}
	if err := cmdSite(append(args, p)); err == nil {
		t.Error("wrote into a directory that is not empty")
	}
}

func TestSiteLanguageBreakdown(t *testing.T) {
	dir, out, args, good := siteRepo(t)
	all := score.Counts{N: 7, Covered: 4, Exact: 2, Normalised: 3, TrivialMatches: 1}
	good.Summary.All, good.Summary.Unambiguous, good.Summary.NoErrorTests = all, all, all
	good.Summary.ByLanguage = &score.LanguageCounts{
		TS:    score.Counts{N: 4, Covered: 3, Exact: 1, Normalised: 2, TrivialMatches: 1},
		DTS:   score.Counts{N: 1},
		Other: score.Counts{N: 2, Covered: 1, Exact: 1, Normalised: 1},
	}
	p := filepath.Join(dir, "summary.json")
	writeFile(t, p, marshal(t, good))
	if err := cmdSite(append(args, p)); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(out, "checkers/x.html"))
	if err != nil {
		t.Fatal(err)
	}
	page := string(b)
	for _, want := range []string{
		"&lt;b&gt;made up&lt;/b&gt;",
		"<th>Language</th><th>Entries</th><th>Coverage</th><th>Exact match</th><th>Normalised match</th><th>Precision</th><th>Declined</th><th>Wrong</th><th>Matches on any, unknown, never</th>",
		`<th scope="row">ts</th><td>4</td><td>75.00%</td><td>25.00%</td><td>50.00%</td><td>66.67%</td><td>1</td><td>1</td><td>1</td>`,
		`<th scope="row">d.ts</th><td>1</td><td>0.00%</td><td>0.00%</td><td>0.00%</td><td>n/a</td><td>1</td><td>0</td><td>0</td>`,
		`<th scope="row">other</th><td>2</td><td>50.00%</td><td>50.00%</td><td>50.00%</td><td>100.00%</td><td>1</td><td>0</td><td>0</td>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q", want)
		}
	}
	for _, language := range []string{"tsx", "js", "jsx", "mts", "cts"} {
		want := `<th scope="row">` + language + `</th><td>0</td><td>n/a</td><td>n/a</td><td>n/a</td><td>n/a</td><td>0</td><td>0</td><td>0</td>`
		if !strings.Contains(page, want) {
			t.Errorf("no empty row for %s", language)
		}
	}
	for _, bad := range []string{"<b>made up</b>", "The source language breakdown was not recorded"} {
		if strings.Contains(page, bad) {
			t.Errorf("has %q", bad)
		}
	}
}

func TestSiteSuiteBreakdown(t *testing.T) {
	compiler := score.Counts{N: 4, Covered: 3, Exact: 1, Normalised: 2, TrivialMatches: 1}
	for _, tc := range []struct {
		name        string
		conformance score.Counts
		all         score.Counts
		want        string
	}{
		{"with answers", score.Counts{N: 2, Covered: 1, Exact: 1, Normalised: 1},
			score.Counts{N: 6, Covered: 4, Exact: 2, Normalised: 3, TrivialMatches: 1},
			`<td>2</td><td>50.00%</td><td>50.00%</td><td>50.00%</td><td>100.00%</td><td>1</td><td>0</td><td>0</td>`},
		{"all declined", score.Counts{N: 1}, score.Counts{N: 5, Covered: 3, Exact: 1, Normalised: 2, TrivialMatches: 1},
			`<td>1</td><td>0.00%</td><td>0.00%</td><td>0.00%</td><td>n/a</td><td>1</td><td>0</td><td>0</td>`},
		{"empty", score.Counts{}, compiler,
			`<td>0</td><td>n/a</td><td>n/a</td><td>n/a</td><td>n/a</td><td>0</td><td>0</td><td>0</td>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, out, args, good := siteRepo(t)
			good.Summary.All, good.Summary.Unambiguous, good.Summary.NoErrorTests = tc.all, tc.all, tc.all
			good.Summary.BySuite = map[string]score.Counts{"compiler": compiler, "conformance": tc.conformance}
			p := filepath.Join(dir, "summary.json")
			writeFile(t, p, marshal(t, good))
			if err := cmdSite(append(args, p)); err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(filepath.Join(out, "checkers/x.html"))
			if err != nil {
				t.Fatal(err)
			}
			page := string(b)
			for _, want := range []string{
				"&lt;b&gt;made up&lt;/b&gt;",
				"<th>Suite</th><th>Entries</th><th>Coverage</th><th>Exact match</th><th>Normalised match</th><th>Precision</th><th>Declined</th><th>Wrong</th><th>Matches on any, unknown, never</th>",
				`<th scope="row">compiler</th><td>4</td><td>75.00%</td><td>25.00%</td><td>50.00%</td><td>66.67%</td><td>1</td><td>1</td><td>1</td></tr>` + "\n" +
					`<tr><th scope="row">conformance</th>` + tc.want,
			} {
				if !strings.Contains(page, want) {
					t.Errorf("no %q", want)
				}
			}
			for _, bad := range []string{"<b>made up</b>", "The reference suite breakdown was not recorded"} {
				if strings.Contains(page, bad) {
					t.Errorf("has %q", bad)
				}
			}
		})
	}
}

func TestSiteOutputDir(t *testing.T) {
	dir := t.TempDir()
	sep := string(filepath.Separator)
	out := dir + sep + "." + sep
	got, err := siteOutputDir(out)
	if err != nil || got != dir {
		t.Errorf("siteOutputDir(%q) = %q, %v, want %q, nil", out, got, err, dir)
	}

	writeFile(t, filepath.Join(dir, "keep.txt"), "keep")
	got, err = siteOutputDir(out)
	if want := dir + " is not empty"; got != "" || err == nil || err.Error() != want {
		t.Errorf("siteOutputDir(%q) = %q, %v, want empty path and error %q", out, got, err, want)
	}
}

// One summary publish-check refuses stops the whole site.
func TestSiteRefusesUnpublishable(t *testing.T) {
	dir, out, args, good := siteRepo(t)
	ok := filepath.Join(dir, "ok.json")
	writeFile(t, ok, marshal(t, good))
	bad := *good
	bad.DebugOnly = true
	p := filepath.Join(dir, "bad.json")
	writeFile(t, p, marshal(t, &bad))
	if err := cmdSite(append(args, ok, p)); err == nil || !strings.Contains(err.Error(), "debug_only") {
		t.Errorf("err = %v", err)
	}
	writeFile(t, p, strings.Repeat(" ", maxSummaryBytes)+marshal(t, good))
	if err := cmdSite(append(args, p)); err == nil || !strings.Contains(err.Error(), "bytes") {
		t.Errorf("err = %v", err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Errorf("out was written: %v", err)
	}
}

// With --results every adapter has a row, and only the summary its job
// reported, of that adapter, is used.
func TestSiteResults(t *testing.T) {
	for name, tc := range map[string]struct {
		// x is what the file of adapter x holds and sum the sha256 given for
		// it, both made from the good summary.
		x, sum func(good string) string
		why    string
	}{
		"good":          {},
		"no job output": {sum: func(string) string { return "" }, why: "reported no summary"},
		"no file":       {x: func(string) string { return "" }, why: "no readable"},
		"another file":  {sum: func(g string) string { return sha256Hex([]byte(g + " ")) }, why: "not the one"},
		"refused":       {x: func(g string) string { return strings.Replace(g, `"partial":false`, `"partial":true`, 1) }, why: "refused"},
		"too large":     {x: func(g string) string { return strings.Repeat(" ", maxSummaryBytes) + g }, why: "no readable"},
		"other checker": {why: "of another checker"},
	} {
		t.Run(name, func(t *testing.T) {
			dir, out, args, good := siteRepo(t)
			// Adapter "pinned" has a scope and a result throughout.
			toml := filepath.Join(dir, "adapters", "pinned", "adapter.toml")
			b, err := os.ReadFile(toml)
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, toml, string(b)+"scope = \"pinned scope\"\n")
			other := *good
			other.Checker, other.CheckerVersion = "pinned", "1.0"
			if other.AdapterSHA256, err = dirSHA256(filepath.Dir(toml)); err != nil {
				t.Fatal(err)
			}
			results := filepath.Join(dir, "results")
			op := marshal(t, &other)
			writeFile(t, filepath.Join(results, "pinned", "summary.json"), op)

			text := marshal(t, good)
			if tc.x != nil {
				text = tc.x(text)
			}
			if name == "other checker" {
				// A publishable summary, in the wrong checker's place.
				text = op
			}
			if text != "" {
				writeFile(t, filepath.Join(results, "x", "summary.json"), text)
			}
			sum := sha256Hex([]byte(text))
			if tc.sum != nil {
				sum = tc.sum(text)
			}
			why := tc.why
			got, missing, err := readResults(results, map[string]string{"x": sum, "pinned": sha256Hex([]byte(op))},
				mustRepo(t, dir), filepath.Join(dir, "adapters"))
			if err != nil {
				t.Fatal(err)
			}
			if _, w := readResult(filepath.Join(results, "x", "summary.json"), "x", sum, mustRepo(t, dir), filepath.Join(dir, "adapters")); why == "" != (w == "") || !strings.Contains(w, why) {
				t.Errorf("why = %q, want %q", w, why)
			}
			if want := 2 - min(len(why), 1); len(got) != want || len(missing) != 2-want {
				t.Errorf("%d used, missing %v", len(got), missing)
			}

			err = cmdSite(append(args, "--results", results, "--sha256", "x="+sum, "--sha256", "pinned="+sha256Hex([]byte(op))))
			if why == "" && err != nil || why != "" && (err == nil || !strings.Contains(err.Error(), "no result for x")) {
				t.Errorf("err = %v", err)
			}
			index, err := os.ReadFile(filepath.Join(out, "index.html"))
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(string(index), "No result in this run."); got != (why != "") {
				t.Errorf("a row without result: %v", got)
			}
			if _, err := os.Stat(filepath.Join(out, "checkers", "x.html")); (err == nil) != (why == "") {
				t.Errorf("page of x: %v", err)
			}
		})
	}
}

// Without the tsgo reference row nothing is written (DESIGN.md 4.4).
func TestSiteResultsNeedReference(t *testing.T) {
	dir, out, args, good := siteRepo(t)
	writeFile(t, filepath.Join(dir, "adapters", tsgoAdapter, "adapter.toml"), "")
	results := filepath.Join(dir, "results")
	text := marshal(t, good)
	writeFile(t, filepath.Join(results, "x", "summary.json"), text)
	err := cmdSite(append(args, "--results", results, "--sha256", "x="+sha256Hex([]byte(text))))
	if err == nil || !strings.Contains(err.Error(), "nothing written") {
		t.Errorf("err = %v", err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Errorf("out was written: %v", err)
	}
}

func TestSiteResultsFlags(t *testing.T) {
	_, _, args, _ := siteRepo(t)
	for _, extra := range [][]string{
		{},
		{"--results", "r", "summary.json"},
		{"--sha256", "x=1", "summary.json"},
		{"--results", "r", "--sha256", "x"},
		{"--results", "r", "--sha256", "x=1", "--sha256", "x=1"},
		{"--results", "r", "--sha256", "nobody=1"},
		// No result of any adapter.
		{"--results", "r"},
	} {
		if err := cmdSite(append(slices.Clone(args), extra...)); err == nil {
			t.Errorf("%q: no error", extra)
		}
	}
}

func mustRepo(t *testing.T, dir string) *repoFiles {
	t.Helper()
	repo, err := loadRepo(filepath.Join(dir, "corpus.lock"), filepath.Join(dir, "harness.toml"))
	if err != nil {
		t.Fatal(err)
	}
	return repo
}

// Every adapter of this repository states a scope, or the site refuses it.
func TestAdaptersStateScope(t *testing.T) {
	ents, err := os.ReadDir("../../../adapters")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		ad, err := adapter.Load("../../../adapters", e.Name())
		if err != nil {
			t.Fatal(err)
		}
		if ad.Scope == "" || strings.Contains(ad.Scope, "\n") {
			t.Errorf("%s: scope = %q", ad.Name, ad.Scope)
		}
	}
}

// The pages print commands that build what build.sh pins, so adapter.toml
// states that version, and no other is accepted.
func TestAdapterVersionsMatchBuild(t *testing.T) {
	for _, name := range []string{"ez-checker", "tsrs"} {
		b, err := os.ReadFile("../../../adapters/" + name + "/build.sh")
		if err != nil {
			t.Fatal(err)
		}
		tag := regexp.MustCompile(`(?m)^tag=(\S+)$`).FindSubmatch(b)
		commit := regexp.MustCompile(`(?m)^commit=([0-9a-f]{8})[0-9a-f]*$`).FindSubmatch(b)
		if tag == nil || commit == nil {
			t.Fatalf("%s: no tag or commit in build.sh", name)
		}
		ad, err := adapter.Load("../../../adapters", name)
		if err != nil {
			t.Fatal(err)
		}
		if want := string(tag[1]) + " (" + string(commit[1]) + ")"; ad.Version != want {
			t.Errorf("%s: version = %q, build.sh pins %q", name, ad.Version, want)
		}
		// tsrs releases are numbered after the TypeScript they follow.
		if v := strings.Split(strings.TrimPrefix(string(tag[1]), "v"), "."); name == "tsrs" &&
			!strings.Contains(ad.Scope, "TypeScript "+v[0]+"."+v[1]) {
			t.Errorf("tsrs: scope does not name TypeScript %s.%s", v[0], v[1])
		}
	}
}

func TestEmptyDir(t *testing.T) {
	dir := t.TempDir()
	for _, ok := range []string{dir, filepath.Join(dir, "none")} {
		if err := emptyDir(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	file := filepath.Join(dir, "file")
	writeFile(t, file, "x")
	if emptyDir(file) == nil {
		t.Error("a file counts as an empty directory")
	}
	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	if os.Geteuid() != 0 && emptyDir(locked) == nil {
		t.Error("an unreadable directory counts as empty")
	}
}
