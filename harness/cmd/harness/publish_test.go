package main

import (
	"encoding/json"
	"maps"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ericsssan/ts-conformance/harness/internal/adapter"
	"github.com/ericsssan/ts-conformance/harness/internal/normalise"
	"github.com/ericsssan/ts-conformance/harness/internal/reference"
	"github.com/ericsssan/ts-conformance/harness/internal/score"
)

const testImage = "docker.io/library/alpine@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc"

// publishRepo is a checkout of its own: copies of corpus.lock and
// harness.toml, and the adapters "x" (version given at run time) and
// "pinned". It returns the publish-check flags for it and a summary of
// adapter "x" that they accept.
func publishRepo(t *testing.T) (dir string, flags []string, good *RunSummary) {
	t.Helper()
	dir = t.TempDir()
	for _, f := range []string{"corpus.lock", "harness.toml"} {
		b, err := os.ReadFile("../../../" + f)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, f), string(b))
	}
	for name, extra := range map[string]string{"x": "", "pinned": "version = \"1.0\"\n"} {
		writeFile(t, filepath.Join(dir, "adapters", name, "adapter.toml"), "name = \""+name+"\"\nrepository = \"https://github.com/o/r\"\nkind = \"protocol\"\n"+
			"run = [\"{build}/a\"]\nimage = \""+testImage+"\"\nlib = \"own\"\n"+extra)
	}
	flags = []string{"--lock", filepath.Join(dir, "corpus.lock"), "--config", filepath.Join(dir, "harness.toml"), "--adapters", filepath.Join(dir, "adapters")}
	repo, err := loadRepo(flags[1], flags[3])
	if err != nil {
		t.Fatal(err)
	}
	sum, err := dirSHA256(filepath.Join(dir, "adapters", "x"))
	if err != nil {
		t.Fatal(err)
	}
	l := repo.lock
	good = &RunSummary{Checker: "x", Repository: "https://github.com/o/r", Kind: "protocol", CheckerVersion: "v1.2.3",
		LockSHA256: repo.lockSHA256, ConfigSHA256: repo.configSHA256, AdapterSHA256: sum,
		InputsSHA256: l.InputsSHA256, AnswersSHA256: l.AnswersSHA256, Sandbox: "docker", Image: testImage, ImagePin: "digest",
		Tag: l.Tag, Commit: l.Commit, ParserVersion: parserVersion, Summary: scored(nil),
		Tests: 2, Statuses: map[string]int{"ok": 1, "crash": 1}, SelfCheckPassed: true}
	return dir, flags, good
}

// scored is the summary of one string entry per answer (nil declines).
func scored(answers ...*string) score.Summary {
	sc := score.New(normalise.Normalise, normalise.Version)
	for _, a := range answers {
		sc.Add(&reference.Record{Type: "string"}, a)
	}
	return sc.S
}

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func publishCheck(t *testing.T, flags []string, js string) error {
	t.Helper()
	p := filepath.Join(t.TempDir(), "summary.json")
	writeFile(t, p, js)
	return cmdPublishCheck(append(flags, p))
}

func marshal(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestPublishCheckSelfCheck: publish-check accepts a summary as `harness run`
// writes it; a run that fails the harness self-check still writes one, which
// is refused.
func TestPublishCheckSelfCheck(t *testing.T) {
	for _, fails := range [][]string{nil, {"x"}} {
		_, flags, sum := publishRepo(t)
		sum.Summary.ByLanguage = &score.LanguageCounts{TS: sum.Summary.All}
		out := t.TempDir()
		err := writeRun(out, sum, newSelfScorer(nil).result(), &Counts{}, fails)
		if (err == nil) != (fails == nil) {
			t.Errorf("run %v: %v", fails, err)
		}
		if err := cmdPublishCheck(append(flags, filepath.Join(out, "summary.json"))); (err == nil) != (fails == nil) {
			t.Errorf("publish-check %v: %v", fails, err)
		}
	}
}

func TestPublishCheck(t *testing.T) {
	_, flags, good := publishRepo(t)
	var fields map[string]any
	if err := json.Unmarshal([]byte(marshal(t, good)), &fields); err != nil {
		t.Fatal(err)
	}
	// with returns the good summary with field k set to v, or left out.
	with := func(k string, v ...any) string {
		m := maps.Clone(fields)
		delete(m, k)
		if len(v) == 1 {
			m[k] = v[0]
		}
		return marshal(t, m)
	}
	js := marshal(t, good)
	// add puts one more member in front of the good summary's.
	add := func(member string) string { return "{" + member + "," + js[1:] }
	other := strings.Repeat("0", 64)
	cases := map[string]string{
		"debug_only":         with("debug_only", true),
		"unpinned":           with("image_pin", "unpinned"),
		"other image":        with("image", "docker.io/library/alpine@sha256:"+other),
		"local":              with("sandbox", "local"),
		"partial":            with("partial", true),
		"aborted":            with("aborted", "x"),
		"failed selfcheck":   with("selfcheck_passed", false),
		"other lock":         with("lock_sha256", other),
		"other config":       with("config_sha256", other),
		"other adapter":      with("adapter_sha256", other),
		"other inputs":       with("inputs_sha256", other),
		"other answers":      with("answers_sha256", other),
		"other tag":          with("typescript_tag", "v7.9.9"),
		"other commit":       with("typescript_commit", other[:40]),
		"other parser":       with("parser_version", "0"),
		"other normaliser":   with("summary", map[string]any{"normaliser_version": "0"}),
		"other repository":   with("repository", "https://github.com/o/other"),
		"other kind":         with("kind", "baselines"),
		"unknown checker":    with("checker", "y"),
		"path as checker":    with("checker", "../adapters/x"),
		"empty version":      with("checker_version", ""),
		"bad version":        with("checker_version", "a\nb"),
		"moving version":     with("checker_version", "HEAD"),
		"missing tests":      with("tests", 3),
		"no tests":           with("statuses", map[string]int{}),
		"unknown field":      with("debugOnly", true),
		"field in caps":      strings.Replace(js, `"sandbox"`, `"Sandbox"`, 1),
		"repeated key":       add(`"debug_only":true`),
		"repeated in caps":   add(`"DEBUG_ONLY":true`),
		"repeated long s":    add(`"ſandbox":"local"`),
		"repeated nested":    with("statuses", map[string]int{"ok": 1, "OK": 1}),
		"repeated in metric": strings.Replace(js, `"normaliser_version"`, `"All":{},"normaliser_version"`, 1),
		"trailing data":      js + js,
		"empty":              `{}`,
	}
	for _, k := range []string{"debug_only", "partial", "aborted", "checker_version", "lock_sha256", "config_sha256",
		"adapter_sha256", "inputs_sha256", "answers_sha256", "selfcheck_passed", "image", "image_pin", "sandbox"} {
		cases["no "+k] = with(k)
		cases["null "+k] = with(k, nil)
	}
	for name, c := range cases {
		if publishCheck(t, flags, c) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for name, c := range map[string]string{"as written": js, "as a map": marshal(t, fields)} {
		if err := publishCheck(t, flags, c); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if cmdPublishCheck(flags) == nil {
		t.Error("no files accepted")
	}
}

// TestPublishCheckRepoChanged: a summary is refused once a file it is bound
// to has changed.
func TestPublishCheckRepoChanged(t *testing.T) {
	for _, f := range []string{"corpus.lock", "harness.toml", "adapters/x/adapter.toml", "adapters/x/main.go"} {
		dir, flags, good := publishRepo(t)
		p := filepath.Join(dir, f)
		b, _ := os.ReadFile(p)
		writeFile(t, p, string(b)+"# changed\n")
		if publishCheck(t, flags, marshal(t, good)) == nil {
			t.Errorf("accepted after %s changed", f)
		}
	}
}

// TestPublishCheckSummary: the metrics and statuses are decoded strictly,
// and the metrics of a real run, with and without answers, are accepted.
func TestPublishCheckSummary(t *testing.T) {
	_, flags, good := publishRepo(t)
	right, wrong := "string", "number"
	// Without answers, then with them: the edits below need the second.
	for i, m := range []score.Summary{good.Summary, scored(&right, &wrong, nil)} {
		good.Summary = m
		if err := publishCheck(t, flags, marshal(t, good)); err != nil {
			t.Errorf("summary %d: %v", i, err)
		}
	}
	js := marshal(t, good)
	// edit returns the summary with change applied to it.
	edit := func(change func(top, summary, all map[string]any)) string {
		var m map[string]any
		if err := json.Unmarshal([]byte(js), &m); err != nil {
			t.Fatal(err)
		}
		s := m["summary"].(map[string]any)
		change(m, s, s["all"].(map[string]any))
		return marshal(t, m)
	}
	cases := map[string]string{
		"no summary":                  edit(func(m, _, _ map[string]any) { delete(m, "summary") }),
		"null summary":                edit(func(m, _, _ map[string]any) { m["summary"] = nil }),
		"precision":                   edit(func(_, _, a map[string]any) { a["precision"] = 1.0 }),
		"null precision with answers": edit(func(_, _, a map[string]any) { a["precision"] = nil }),
		"declined":                    edit(func(_, _, a map[string]any) { a["declined"] = 0 }),
		"wrong":                       edit(func(_, _, a map[string]any) { a["wrong"] = 0 }),
		"unknown metric":              edit(func(_, _, a map[string]any) { a["extra"] = 0 }),
		"status in caps":              edit(func(m, _, _ map[string]any) { m["statuses"] = map[string]int{"OK": 1, "crash": 1} }),
		"negative status":             edit(func(m, _, _ map[string]any) { m["statuses"] = map[string]int{"ok": 3, "crash": -1} }),
		"negative restarts":           edit(func(m, _, _ map[string]any) { m["restarts"] = -1 }),
		"no restarts":                 edit(func(m, _, _ map[string]any) { delete(m, "restarts") }),
	}
	for _, k := range []string{"all", "unambiguous", "no_error_tests", "normaliser_version"} {
		cases["no "+k] = edit(func(_, s, _ map[string]any) { delete(s, k) })
		cases["null "+k] = edit(func(_, s, _ map[string]any) { s[k] = nil })
		cases["caps "+k] = edit(func(_, s, _ map[string]any) { s[strings.ToUpper(k)] = s[k]; delete(s, k) })
	}
	for _, k := range []string{"n", "covered", "exact", "normalised", "trivial_matches", "declined", "wrong", "precision"} {
		cases["no "+k] = edit(func(_, _, a map[string]any) { delete(a, k) })
		cases["caps "+k] = edit(func(_, _, a map[string]any) { a[strings.ToUpper(k)] = a[k]; delete(a, k) })
		if k != "precision" {
			cases["null "+k] = edit(func(_, _, a map[string]any) { a[k] = nil })
		}
	}
	for name, c := range cases {
		if publishCheck(t, flags, c) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// Counts no scoring can give, with the derived fields to match.
	for name, c := range map[string]score.Counts{
		"negative":         {N: -1, Covered: -1, Exact: -1, Normalised: -1, TrivialMatches: -1},
		"covered over n":   {N: 1, Covered: 2},
		"normalised over":  {N: 2, Covered: 1, Normalised: 2},
		"exact over":       {N: 2, Covered: 2, Exact: 2, Normalised: 1},
		"trivial over":     {N: 2, Covered: 2, Normalised: 1, TrivialMatches: 2},
		"negative n alone": {N: -1},
		"negative exact":   {N: 1, Exact: -1},
		"negative trivial": {N: 1, TrivialMatches: -1},
		"all zero":         {},
	} {
		bad := *good
		bad.Summary.All, bad.Summary.Unambiguous, bad.Summary.NoErrorTests = c, c, c
		if publishCheck(t, flags, marshal(t, &bad)) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// good.Summary.All is 3 entries, 2 covered, 1 exact and normalised.
	for name, change := range map[string]func(s *RunSummary){
		"subset n over":     func(s *RunSummary) { s.Summary.Unambiguous.N = 4 },
		"subset exact over": func(s *RunSummary) { s.Summary.NoErrorTests = score.Counts{N: 3, Covered: 2, Exact: 2, Normalised: 2} },
		"rest impossible": func(s *RunSummary) {
			s.Summary.NoErrorTests = score.Counts{N: 3, Covered: 1, Exact: 1, Normalised: 1, TrivialMatches: 1}
		},
		"no unambiguous": func(s *RunSummary) { s.Summary.Unambiguous = score.Counts{} },
		"placeholders":   func(s *RunSummary) { s.PlaceholderAnswer = 2 },
		"wrapping statuses": func(s *RunSummary) {
			s.Statuses = map[string]int{"ok": math.MaxInt, "crash": math.MaxInt, "timeout": 4}
		},
	} {
		bad := *good
		change(&bad)
		if publishCheck(t, flags, marshal(t, &bad)) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestPublishCheckLanguageBreakdown(t *testing.T) {
	_, flags, good := publishRepo(t)
	right, wrong := "string", "number"
	good.Summary = scored(&right, &wrong, nil)
	good.Summary.ByLanguage = &score.LanguageCounts{
		TS: score.Counts{N: 2, Covered: 1, Exact: 1, Normalised: 1},
		JS: score.Counts{N: 1, Covered: 1},
	}
	js := marshal(t, good)
	if err := publishCheck(t, flags, js); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*score.LanguageCounts){
		"too few entries":  func(b *score.LanguageCounts) { b.TS.N-- },
		"too many entries": func(b *score.LanguageCounts) { b.Other.N++ },
		"coverage":         func(b *score.LanguageCounts) { b.JS.Covered-- },
		"exact":            func(b *score.LanguageCounts) { b.TS.Exact-- },
		"normalised":       func(b *score.LanguageCounts) { b.JS.Normalised++ },
		"trivial":          func(b *score.LanguageCounts) { b.TS.TrivialMatches++ },
		"wrapping entries": func(b *score.LanguageCounts) { b.TS.N = math.MaxInt; b.TSX.N = math.MaxInt },
		"negative bucket":  func(b *score.LanguageCounts) { b.TS.N++; b.Other.N-- },
	} {
		bad := *good
		by := *good.Summary.ByLanguage
		change(&by)
		bad.Summary.ByLanguage = &by
		err := publishCheck(t, flags, marshal(t, &bad))
		if err == nil || !strings.Contains(err.Error(), "by_language does not partition all") {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, broken := range map[string]string{
		"caps bucket":    strings.Replace(js, `"tsx":`, `"TSX":`, 1),
		"duplicate":      strings.Replace(js, `"tsx":`, `"tsx":{},"tsx":`, 1),
		"unknown bucket": strings.Replace(js, `"tsx":`, `"coffee":`, 1),
		"derived metric": strings.Replace(js, `"ts":{"n":2,"covered":1,"exact":1,"normalised":1,"trivial_matches":0,"declined":1`,
			`"ts":{"n":2,"covered":1,"exact":1,"normalised":1,"trivial_matches":0,"declined":0`, 1),
	} {
		if broken == js || publishCheck(t, flags, broken) == nil {
			t.Errorf("%s: accepted or did not modify fixture", name)
		}
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(js), &fields); err != nil {
		t.Fatal(err)
	}
	summary := fields["summary"].(map[string]any)
	missing := summary["by_language"].(map[string]any)
	delete(missing, "tsx")
	for name, breakdown := range map[string]any{"null": nil, "empty": map[string]any{}, "missing tsx": missing} {
		summary["by_language"] = breakdown
		if publishCheck(t, flags, marshal(t, fields)) == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	// The current format still fits the existing cap, which the reader enforces.
	if len(js) >= maxSummaryBytes {
		t.Fatalf("summary length %d exceeds available space", len(js))
	}
	atCap := js + strings.Repeat(" ", maxSummaryBytes-len(js))
	if err := publishCheck(t, flags, atCap); err != nil {
		t.Fatalf("at size cap: %v", err)
	}
	if err := publishCheck(t, flags, atCap+" "); err == nil || !strings.Contains(err.Error(), "bytes") {
		t.Errorf("over size cap: %v", err)
	}
}

func TestPublishCheckSuiteBreakdown(t *testing.T) {
	_, flags, good := publishRepo(t)
	right, wrong := "string", "number"
	good.Summary = scored(&right, &wrong, nil)
	if err := publishCheck(t, flags, marshal(t, good)); err != nil {
		t.Fatalf("historical summary: %v", err)
	}
	compiler := score.Counts{N: 2, Covered: 1, Exact: 1, Normalised: 1}
	conformance := score.Counts{N: 1, Covered: 1}
	good.Summary.BySuite = map[string]score.Counts{"compiler": compiler, "conformance": conformance}
	js := marshal(t, good)
	if err := publishCheck(t, flags, js); err != nil {
		t.Fatalf("suite breakdown: %v", err)
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(js), &fields); err != nil {
		t.Fatal(err)
	}
	summary := fields["summary"].(map[string]any)
	for name, by := range map[string]any{
		"null":             nil,
		"empty":            map[string]any{},
		"missing suite":    map[string]score.Counts{"compiler": good.Summary.All},
		"unexpected suite": map[string]score.Counts{"compiler": compiler, "other": conformance},
		"extra suite":      map[string]score.Counts{"compiler": compiler, "conformance": conformance, "extra": {}},
		"wrong case":       map[string]score.Counts{"Compiler": compiler, "conformance": conformance},
		"null bucket":      map[string]any{"compiler": compiler, "conformance": nil},
		"short sum":        map[string]score.Counts{"compiler": compiler, "conformance": {}},
		"wrong outcome":    map[string]score.Counts{"compiler": compiler, "conformance": {N: 1, Covered: 1, Normalised: 1}},
		"impossible count": map[string]score.Counts{"compiler": {N: 4, Covered: 2, Exact: 1, Normalised: 1}, "conformance": {N: -1}},
		"overflow":         map[string]score.Counts{"compiler": {N: math.MaxInt}, "conformance": {N: math.MaxInt}},
	} {
		summary["by_suite"] = by
		if err := publishCheck(t, flags, marshal(t, fields)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	broken := strings.Replace(js, `"compiler":{"n":2,"covered":1,"exact":1,"normalised":1,"trivial_matches":0,"declined":1`,
		`"compiler":{"n":2,"covered":1,"exact":1,"normalised":1,"trivial_matches":0,"declined":0`, 1)
	if broken == js || publishCheck(t, flags, broken) == nil {
		t.Error("inconsistent derived count accepted or fixture unchanged")
	}
	good.Summary.BySuite = map[string]score.Counts{"compiler": good.Summary.All, "conformance": {}}
	if err := publishCheck(t, flags, marshal(t, good)); err != nil {
		t.Fatalf("zero bucket: %v", err)
	}
	if len(js) >= maxSummaryBytes {
		t.Fatalf("summary length %d exceeds available space", len(js))
	}
	atCap := js + strings.Repeat(" ", maxSummaryBytes-len(js))
	if err := publishCheck(t, flags, atCap); err != nil {
		t.Fatalf("at size cap: %v", err)
	}
	if err := publishCheck(t, flags, atCap+" "); err == nil || !strings.Contains(err.Error(), "bytes") {
		t.Errorf("over size cap: %v", err)
	}
}

func TestPublishCheckNormaliserImpact(t *testing.T) {
	_, flags, good := publishRepo(t)
	if err := publishCheck(t, flags, marshal(t, good)); err != nil {
		t.Fatalf("historical summary: %v", err)
	}
	good.Summary.NormaliserImpact = &score.NormaliserImpact{}
	if err := publishCheck(t, flags, marshal(t, good)); err != nil {
		t.Fatalf("zero impact: %v", err)
	}

	sc := score.NewWithNormaliserImpact()
	for _, pair := range [][2]string{{"A", " A "}, {"A | B", "B | A"}, {"{ a: A | B; }", "{a:B|A}"}} {
		sc.Add(&reference.Record{Type: pair[0]}, &pair[1])
	}
	good.Summary = sc.S
	js := marshal(t, good)
	if err := publishCheck(t, flags, js); err != nil {
		t.Fatalf("recorded impact: %v", err)
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(js), &fields); err != nil {
		t.Fatal(err)
	}
	summary := fields["summary"].(map[string]any)
	for name, impact := range map[string]any{
		"null":         nil,
		"empty":        map[string]int{},
		"missing rule": map[string]int{"whitespace": 1, "member_order": 2},
		"extra rule":   map[string]int{"whitespace": 1, "member_order": 1, "separators": 1, "extra": 0},
		"wrong case":   map[string]int{"Whitespace": 1, "member_order": 1, "separators": 1},
		"null count":   map[string]any{"whitespace": nil, "member_order": 1, "separators": 2},
		"negative":     score.NormaliserImpact{Whitespace: -1, MemberOrder: 3, Separators: 1},
		"short sum":    score.NormaliserImpact{Whitespace: 2},
		"over total":   score.NormaliserImpact{Whitespace: 3, MemberOrder: 1},
		"overflow":     score.NormaliserImpact{Whitespace: math.MaxInt, MemberOrder: math.MaxInt, Separators: 5},
	} {
		t.Run(name, func(t *testing.T) {
			summary["normaliser_impact"] = impact
			if err := publishCheck(t, flags, marshal(t, fields)); err == nil || !strings.Contains(err.Error(), "normaliser_impact") {
				t.Errorf("publish-check: %v", err)
			}
		})
	}
}

// TestPublishCheckErrorsQuoted: an error cannot put the file's bytes, or its
// name's, on a line of their own in a CI log.
func TestPublishCheckErrorsQuoted(t *testing.T) {
	_, flags, good := publishRepo(t)
	js := marshal(t, good)
	for name, c := range map[string]string{
		"syntax":     "\x1b",
		"wrong type": `{"statuses":{"\n::error::x\u001b":"y"}}`,
		"big number": strings.Replace(js, `"tests":2`, `"tests":1e999`, 1),
		"field name": `{"\n::error::x\u001b":1,` + js[1:],
		"status":     strings.Replace(js, `"ok":1`, `"\n::error::x":1`, 1),
	} {
		err := publishCheck(t, flags, c)
		if err == nil || strings.ContainsAny(err.Error(), "\n\x1b") {
			t.Errorf("%s: %q", name, err)
		}
	}
	err := cmdPublishCheck(append(flags, filepath.Join(t.TempDir(), "a\n::error::\x1b")))
	if err == nil || strings.ContainsAny(err.Error(), "\n\x1b") {
		t.Errorf("missing file: %q", err)
	}
}

// TestCheckerVersion: the version the repository pins is recorded and cannot
// be replaced, and publish-check holds a summary to it.
func TestCheckerVersion(t *testing.T) {
	dir, flags, good := publishRepo(t)
	sum, err := dirSHA256(filepath.Join(dir, "adapters", "pinned"))
	if err != nil {
		t.Fatal(err)
	}
	good.Checker, good.AdapterSHA256 = "pinned", sum
	for v, ok := range map[string]bool{"1.0": true, "2.0": false} {
		good.CheckerVersion = v
		if err := publishCheck(t, flags, marshal(t, good)); (err == nil) != ok {
			t.Errorf("%s: %v", v, err)
		}
	}
	repo, err := loadRepo(flags[1], flags[3])
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, pinned, given, want string
		ok                        bool
	}{
		{"x", "", "", "", true},
		{"x", "", "v2.0", "v2.0", true},
		{"x", "", "-v", "", false},
		{"pinned", "1.0", "", "1.0", true},
		{"pinned", "1.0", "2.0", "", false},
		{tsgoAdapter, "", "", repo.lock.Tag + " (" + repo.lock.Commit + ")", true},
		{tsgoAdapter, "", "v2", "", false},
		{"x", "", "latest", "", false},
		{"x", "", "Main", "", false},
		{"x", "", "HEAD", "", false},
		{"x", "", "master", "", false},
		{"x", "", "refs/heads/main", "", false},
		{"x", "", "main (abc1234)", "", false},
		{"x", "", "main/", "", false},
		{"x", "", "refs/heads/main/", "", false},
		{"x", "", " main", "", false},
		{"x", "", "main\n", "", false},
		{"x", "", "nightly", "", false},
		{"x", "", "canary", "", false},
		{"x", "", "stable", "", false},
		{"x", "", "trunk", "", false},
		{"x", "", "dev", "", false},
		{"x", "", "v0", "", false},
		{"x", "", "v0 (main)", "", false},
		{"x", "", "v2", "", false},
		{"x", "", "v1.x", "", false},
		{"x", "", "1.0\n", "", false},
		{"x", "", "v1.0 ", "", false},
		{"x", "", "refs/heads/release-1.0", "", false},
		{"x", "", "refs/tags/refs/heads/release-1.0", "", false},
		{"x", "", "v1.0/main", "", false},
		{"x", "", "release/ezno-0.0.23 (f270633a)", "release/ezno-0.0.23 (f270633a)", true},
		{"x", "", "refs/tags/v7.0.2", "refs/tags/v7.0.2", true},
		{"x", "", "v1.2.3-rc.1", "v1.2.3-rc.1", true},
		{"x", "", "7.0.0-dev.20260101.1", "7.0.0-dev.20260101.1", true},
		{"x", "", "0123456789abcdef0123456789abcdef01234567", "0123456789abcdef0123456789abcdef01234567", true},
		{"x", "", "abc1234", "abc1234", true},
		{"pinned", "latest", "", "", false},
	} {
		got, err := checkerVersion(&adapter.Adapter{Name: tc.name, Version: tc.pinned}, repo.lock, tc.given)
		if got != tc.want || (err == nil) != tc.ok {
			t.Errorf("%+v: %q, %v", tc, got, err)
		}
	}
}
