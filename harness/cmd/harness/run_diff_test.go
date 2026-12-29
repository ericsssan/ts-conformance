package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ericsssan/ts-conformance/harness/internal/normalise"
	"github.com/ericsssan/ts-conformance/harness/internal/reference"
	"github.com/ericsssan/ts-conformance/harness/internal/score"
)

type diffEntry struct {
	id     string
	answer *string
}

func writeDiffRun(t *testing.T, version string, entries []diffEntry, edit func(*RunSummary)) string {
	t.Helper()
	dir := t.TempDir()
	writer, err := newEntryWriter(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.file.Close()
	sink := runSink{sc: score.New(normalise.Normalise, normalise.Version), entries: writer}
	for _, e := range entries {
		ref := reference.Record{ID: e.id, File: "a.ts", Type: "string | number"}
		if err := sink.scoreEntry(&ref, e.answer, "compiler"); err != nil {
			t.Fatal(err)
		}
	}
	digest, err := writer.finish()
	if err != nil {
		t.Fatal(err)
	}
	s := RunSummary{
		Checker: "demo", Repository: "https://github.com/example/demo", Kind: "protocol", CheckerVersion: version,
		Tag: "v7.0.2", Commit: strings.Repeat("a", 40), ParserVersion: parserVersion,
		InputsSHA256: strings.Repeat("b", 64), AnswersSHA256: strings.Repeat("c", 64), EntriesSHA256: digest,
		Partial: true, Sample: 2, Summary: sink.sc.S,
	}
	if edit != nil {
		edit(&s)
	}
	if err := writeJSON(filepath.Join(dir, "summary.json"), &s); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestRunDiff(t *testing.T) {
	exact, norm, wrong := "string | number", "number | string", "boolean"
	old := writeDiffRun(t, "v1.0", []diffEntry{{"z", &exact}, {"b", nil}, {"a", &norm}}, nil)
	newer := writeDiffRun(t, "v2.0", []diffEntry{{"b", &wrong}, {"z", &exact}, {"a", &exact}}, nil)
	for _, tc := range []struct{ dir, want string }{
		{newer, "Checker \"demo\": \"v1.0\" -> \"v2.0\"\n2 of 3 entries changed\nnull -> wrong: 1\nnormalised -> exact: 1\nexact -> exact: 1\n\"a\": normalised -> exact\n\"b\": null -> wrong\n"},
		{old, "Checker \"demo\": \"v1.0\" -> \"v1.0\"\n0 of 3 entries changed\nnull -> null: 1\nnormalised -> normalised: 1\nexact -> exact: 1\n"},
	} {
		var out bytes.Buffer
		if err := cmdRunDiff([]string{old, tc.dir}, &out); err != nil {
			t.Fatal(err)
		}
		if out.String() != tc.want {
			t.Errorf("got:\n%s\nwant:\n%s", out.String(), tc.want)
		}
	}
}

func TestRunDiffRejectsIncomparableRuns(t *testing.T) {
	entries := []diffEntry{{"a", nil}, {"b", nil}}
	old := writeDiffRun(t, "v1.0", entries, nil)
	for _, tc := range []struct {
		name, want string
		entries    []diffEntry
		edit       func(*RunSummary)
		fileEdit   func(string) error
	}{
		{name: "checker", want: "matching checker", edit: func(s *RunSummary) { s.Checker = "different" }},
		{name: "repository", want: "matching repository", edit: func(s *RunSummary) { s.Repository += "-fork" }},
		{name: "pin", want: "matching typescript_commit", edit: func(s *RunSummary) { s.Commit = strings.Repeat("d", 40) }},
		{name: "inputs", want: "matching inputs_sha256", edit: func(s *RunSummary) { s.InputsSHA256 = strings.Repeat("d", 64) }},
		{name: "answers", want: "matching answers_sha256", edit: func(s *RunSummary) { s.AnswersSHA256 = strings.Repeat("d", 64) }},
		{name: "sample", want: "matching sampling", edit: func(s *RunSummary) { s.Sample++ }},
		{name: "aborted", want: "aborted run", edit: func(s *RunSummary) { s.Aborted = "too many failures" }},
		{name: "historical", want: "run --entries", edit: func(s *RunSummary) { s.EntriesSHA256 = "" }},
		{name: "missing-file", want: entriesName, fileEdit: os.Remove},
		{name: "missing-entry", want: "is missing entries", fileEdit: func(path string) error {
			return os.WriteFile(path, []byte("[\"a\",\"null\"]\n"), 0o644)
		}},
		{name: "mismatched-id", want: "entry \"b\" is missing", entries: []diffEntry{{"a", nil}, {"c", nil}}},
		{name: "duplicate-id", want: "duplicate entry ID", fileEdit: func(path string) error {
			return os.WriteFile(path, []byte("[\"a\",\"null\"]\n[\"a\",\"null\"]\n"), 0o644)
		}},
		{name: "wrong-hash", want: "hash does not match", edit: func(s *RunSummary) { s.EntriesSHA256 = strings.Repeat("0", 64) }},
		{name: "wrong-totals", want: "outcome counts do not match", edit: func(s *RunSummary) { s.Summary.All.Covered++ }},
		{name: "long-line", want: "token too long", fileEdit: func(path string) error {
			return os.WriteFile(path, bytes.Repeat([]byte("x"), maxEntryLine+1), 0o644)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selected := tc.entries
			if selected == nil {
				selected = entries
			}
			newer := writeDiffRun(t, "v2.0", selected, tc.edit)
			if tc.fileEdit != nil {
				if err := tc.fileEdit(filepath.Join(newer, entriesName)); err != nil {
					t.Fatal(err)
				}
			}
			var out bytes.Buffer
			err := cmdRunDiff([]string{old, newer}, &out)
			if err == nil || !strings.Contains(err.Error(), tc.want) || out.Len() > 0 {
				t.Fatalf("got error %v and output %q, want %q and no output", err, &out, tc.want)
			}
		})
	}
}

func TestRunDiffRepeatedReferenceID(t *testing.T) {
	id, exact := "compiler/repeated#file.ts#0", "string | number"
	old := writeDiffRun(t, "v1.0", []diffEntry{{id, nil}, {id, nil}}, nil)
	newer := writeDiffRun(t, "v2.0", []diffEntry{{id, nil}, {id, &exact}}, nil)
	var out bytes.Buffer
	if err := cmdRunDiff([]string{old, newer}, &out); err != nil {
		t.Fatal(err)
	}
	if want := "\"compiler/repeated#file.ts#0#occurrence=2\": null -> exact\n"; !strings.HasSuffix(out.String(), want) {
		t.Errorf("got:\n%s\nwant last line %q", &out, want)
	}
}
