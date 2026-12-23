package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompareAuditsByteMatchingDump(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "tests", "cases")
	if err := os.MkdirAll(source, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "a.ts"), []byte("a; a;"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	baseline := filepath.Join(dir, "a.types")
	const want = "//// [tests/cases/a.ts] ////\r\n\r\n=== a.ts ===\r\na; a;\r\n>a : any\r\n>a : any\r\n\r\n"
	if err := os.WriteFile(baseline, []byte(want), 0o600); err != nil {
		t.Fatal(err)
	}
	const section = `{"test":"compiler/a","file":"/.src/a.ts","section":true}` + "\n"
	const first = `{"test":"compiler/a","file":"/.src/a.ts","line":1,"kind":"Identifier","start":0,"end":1,"text":"a","type":"any"}` + "\n"
	const second = `{"test":"compiler/a","file":"/.src/a.ts","line":1,"kind":"Identifier","start":3,"end":4,"text":"a","type":"any"}` + "\n"
	for _, tc := range []struct{ name, dump, problem string }{
		{"matching and audited", first + second, ""},
		{"byte match with swapped spans", second + first, "Tier 1 span"},
		{"different baseline text", first, "byte "},
		{"nonempty entry without a span", strings.Replace(first, `"start":0,"end":1,`, "", 1) + second, "missing span"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dumper := filepath.Join(dir, "dumper")
			script := "#!/bin/sh\ncat > \"${2#-span-output=}\" <<'JSON'\n" + section + tc.dump + "JSON\n"
			if err := os.WriteFile(dumper, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			var spans spanCounts
			reason, err := compare(dumper, dir, "compiler/a", baseline, root, &spans)
			if reason != "" || tc.problem == "" && err != nil ||
				tc.problem != "" && (err == nil || !strings.Contains(err.Error(), tc.problem)) {
				t.Fatalf("compare got reason %q and error %v, expected problem %q", reason, err, tc.problem)
			}
			wantCompared := 2
			if tc.problem == "byte " || tc.problem == "missing span" {
				wantCompared = 0
			}
			if spans != (spanCounts{compared: wantCompared}) {
				t.Errorf("span counts %+v, want compared=%d", spans, wantCompared)
			}
		})
	}
}

func TestRunBatchSeedSkipCount(t *testing.T) {
	link := [2]string{"compiler", "declarationEmitReexportedSymlinkReference.types"}
	match := [2]string{"compiler", "a.types"}
	for _, tc := range []struct {
		name    string
		batch   [][2]string
		reasons []string
		want    int
	}{
		{"one skip and one match", [][2]string{link, match}, []string{linkSkip, ""}, 0},
		{"no skip", [][2]string{match}, []string{""}, 1},
		{"two skips", [][2]string{link, link, match}, []string{linkSkip, linkSkip, ""}, 1},
		{"wrong skip with correct count", [][2]string{link, match}, []string{linkSkip, linkSkip}, 1},
		{"only skip", [][2]string{link}, []string{linkSkip}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reasons := tc.reasons
			got := runBatch("seed", 0, tc.batch, func(_ string, _ [2]string, _ *spanCounts) (string, error) {
				reason := reasons[0]
				reasons = reasons[1:]
				return reason, nil
			})
			if got != tc.want || len(reasons) != 0 {
				t.Errorf("runBatch got %d with %d comparisons left, want %d", got, len(reasons), tc.want)
			}
		})
	}
}
