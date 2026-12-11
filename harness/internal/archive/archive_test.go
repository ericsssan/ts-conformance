package archive

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var pin = Pin{Tag: "v7.0.2", Commit: strings.Repeat("a", 40), TestsCommit: strings.Repeat("b", 40), Layout: "submodule", Suites: []string{"compiler"}}

func build(t *testing.T, dir, kind string, files [][2]string) (string, string) {
	t.Helper()
	p := filepath.Join(dir, kind+".tar.gz")
	w, err := Create(p, kind, pin, "1")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if err := w.Put(f[0], []byte(f[1])); err != nil {
			t.Fatal(err)
		}
	}
	w.SetExtra("counts", map[string]int{"n": len(files)})
	sum, err := w.Close()
	if err != nil {
		t.Fatal(err)
	}
	return p, sum
}

func TestRoundTripAndDeterminism(t *testing.T) {
	files := [][2]string{{"types/compiler/a.jsonl", "{}\n"}, {"types/compiler/b(x=1).jsonl", ""}}
	p1, s1 := build(t, t.TempDir(), KindAnswers, files)
	_, s2 := build(t, t.TempDir(), KindAnswers, files)
	if s1 != s2 {
		t.Fatal("same content, different archive hashes")
	}
	if h, _ := HashFile(p1); h != s1 {
		t.Fatalf("Close returned %s, file hashes to %s", s1, h)
	}
	a, err := Open(p1, KindAnswers, s1, pin)
	if err != nil {
		t.Fatal(err)
	}
	if string(a.Files["types/compiler/a.jsonl"]) != "{}\n" || len(a.Files) != 2 || strings.Join(strings.Fields(string(a.Manifest.Extra["counts"])), "") != `{"n":2}` {
		t.Errorf("got %+v", a)
	}
	// The trusted hash comes from the lock: empty or different is refused.
	if _, err := Open(p1, KindAnswers, "", pin); err == nil {
		t.Error("empty lock hash accepted")
	}
	if _, err := Open(p1, KindAnswers, strings.Repeat("0", 64), pin); err == nil || !strings.Contains(err.Error(), "corpus.lock") {
		t.Errorf("wrong hash: %v", err)
	}
	// Right hash, wrong expectations.
	if _, err := Open(p1, KindInputs, s1, pin); err == nil {
		t.Error("answers archive opened as inputs")
	}
	other := pin
	other.Commit = strings.Repeat("c", 40)
	if _, err := Open(p1, KindAnswers, s1, other); err == nil {
		t.Error("archive for another pin accepted")
	}
}

func TestWriterRefuses(t *testing.T) {
	w, err := Create(filepath.Join(t.TempDir(), "x.tar.gz"), KindInputs, pin, "1")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Abort()
	for _, n := range []string{"", "/abs", "../x", "a/../b", "a\\b", ManifestName} {
		if err := w.Put(n, nil); err == nil {
			t.Errorf("name %q accepted", n)
		}
	}
	w.Put("tests/a.json", nil)
	if err := w.Put("tests/a.json", nil); err == nil {
		t.Error("duplicate accepted")
	}
}

// raw writes an archive by hand, so the reader can be given what the
// writer never produces.
func raw(t *testing.T, entries []tar.Header, bodies []string) (string, string) {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	for i := range entries {
		entries[i].Size = int64(len(bodies[i]))
		if entries[i].Typeflag == 0 {
			entries[i].Typeflag = tar.TypeReg
		}
		if entries[i].Typeflag != tar.TypeReg {
			entries[i].Size = 0
			bodies[i] = ""
		}
		if err := tw.WriteHeader(&entries[i]); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte(bodies[i]))
	}
	tw.Close()
	gz.Close()
	p := filepath.Join(t.TempDir(), "x.tar.gz")
	os.WriteFile(p, b.Bytes(), 0o644)
	s := sha256.Sum256(b.Bytes())
	return p, hex.EncodeToString(s[:])
}

func manifest(files map[string]string) string {
	m := Manifest{Kind: KindAnswers, FormatVersion: FormatVersion, Pin: pin, ParserVersion: "1", Files: map[string]string{}}
	for n, body := range files {
		s := sha256.Sum256([]byte(body))
		m.Files[n] = hex.EncodeToString(s[:])
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func TestReaderRefuses(t *testing.T) {
	good := map[string]string{"types/a.jsonl": "x"}
	cases := map[string]struct {
		h []tar.Header
		b []string
	}{
		"manifest hash mismatch": {[]tar.Header{{Name: "types/a.jsonl"}, {Name: ManifestName}}, []string{"y", manifest(good)}},
		"file not in manifest":   {[]tar.Header{{Name: "types/a.jsonl"}, {Name: "types/b.jsonl"}, {Name: ManifestName}}, []string{"x", "z", manifest(good)}},
		"manifest not last":      {[]tar.Header{{Name: ManifestName}, {Name: "types/a.jsonl"}}, []string{manifest(good), "x"}},
		"no manifest":            {[]tar.Header{{Name: "types/a.jsonl"}}, []string{"x"}},
		"symlink":                {[]tar.Header{{Name: "types/a.jsonl", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}, {Name: ManifestName}}, []string{"", manifest(good)}},
		"dotdot":                 {[]tar.Header{{Name: "types/../../a.jsonl"}, {Name: ManifestName}}, []string{"x", manifest(good)}},
		"duplicate":              {[]tar.Header{{Name: "types/a.jsonl"}, {Name: "types/a.jsonl"}, {Name: ManifestName}}, []string{"x", "x", manifest(good)}},
		"wrong part":             {[]tar.Header{{Name: "tests/a.json"}, {Name: ManifestName}}, []string{"x", manifest(map[string]string{"tests/a.json": "x"})}},
		"unknown manifest field": {[]tar.Header{{Name: "types/a.jsonl"}, {Name: ManifestName}}, []string{"x", strings.Replace(manifest(good), `{`, `{"trust_me":true,`, 1)}},
	}
	for name, c := range cases {
		p, sum := raw(t, c.h, c.b)
		if _, err := Open(p, KindAnswers, sum, pin); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	p, sum := raw(t, []tar.Header{{Name: "types/a.jsonl"}, {Name: ManifestName}}, []string{"x", manifest(good)})
	if _, err := Open(p, KindAnswers, sum, pin); err != nil {
		t.Errorf("hand-made good archive: %v", err)
	}
}
