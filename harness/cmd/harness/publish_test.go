package main

import (
	"encoding/json"
	"maps"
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
		Tag: l.Tag, Commit: l.Commit, ParserVersion: parserVersion, Summary: score.New(normalise.Normalise, normalise.Version).S,
		Tests: 2, Statuses: map[string]int{"ok": 1, "crash": 1}, SelfCheckPassed: true}
	return dir, flags, good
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
	sc := score.New(normalise.Normalise, normalise.Version)
	for _, a := range []string{"string", "number"} {
		sc.Add(&reference.Record{Type: "string"}, &a)
	}
	sc.Add(&reference.Record{Type: "string"}, nil)
	for name, m := range map[string]score.Summary{"no answers": good.Summary, "answers": sc.S} {
		good.Summary = m
		if err := publishCheck(t, flags, marshal(t, good)); err != nil {
			t.Errorf("%s: %v", name, err)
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
	} {
		bad := *good
		bad.Summary.NoErrorTests = c
		if publishCheck(t, flags, marshal(t, &bad)) == nil {
			t.Errorf("%s: accepted", name)
		}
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
		{"x", "", "v2", "v2", true},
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
		{"pinned", "latest", "", "", false},
		{"x", "", "release/ezno-0.0.23 (f270633a)", "release/ezno-0.0.23 (f270633a)", true},
		{"x", "", "mainline-1.0", "mainline-1.0", true},
		{"x", "", "0123456789abcdef0123456789abcdef01234567", "0123456789abcdef0123456789abcdef01234567", true},
	} {
		got, err := checkerVersion(&adapter.Adapter{Name: tc.name, Version: tc.pinned}, repo.lock, tc.given)
		if got != tc.want || (err == nil) != tc.ok {
			t.Errorf("%+v: %q, %v", tc, got, err)
		}
	}
}
