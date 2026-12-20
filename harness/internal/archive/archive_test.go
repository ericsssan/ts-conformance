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

func TestCheckNameUTF8(t *testing.T) {
	if err := checkName("tests/file\xff.ts"); err == nil {
		t.Error("checkName accepted invalid UTF-8")
	}
	if err := checkName("tests/file\ufffd.ts"); err != nil {
		t.Errorf("checkName rejected a valid replacement character: %v", err)
	}
}

func TestFoldKey(t *testing.T) {
	for _, tc := range []struct {
		name, first, second string
		equal               bool
	}{
		{"composed and decomposed", "tests/caf\u00e9.ts", "tests/cafe\u0301.ts", true},
		{"case and composition", "tests/CAF\u00c9.ts", "tests/cafe\u0301.ts", true},
		{"normalization before folding", "tests/\u0130.ts", "tests/I\u0307.ts", true},
		{"normalization after folding", "tests/\u01f0.ts", "tests/J\u030c.ts", true},
		{"case only", "tests/A.ts", "tests/a.ts", true},
		{"different accents", "tests/caf\u00e9.ts", "tests/caf\u00e8.ts", false},
		{"compatibility equivalents", "tests/\uff21.ts", "tests/A.ts", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first, second := foldKey(tc.first), foldKey(tc.second)
			if (first == second) != tc.equal {
				t.Errorf("foldKey(%q) = %q, foldKey(%q) = %q, want equal = %t", tc.first, first, tc.second, second, tc.equal)
			}
		})
	}
}

func build(t *testing.T, dir, kind string, files [][2]string) (string, string) {
	t.Helper()
	p := filepath.Join(dir, kind+".tar.gz")
	w, err := Create(p, kind, pin, "1")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range LicenseFiles {
		if err := w.Put(n, []byte("license "+n)); err != nil {
			t.Fatal(err)
		}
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
	const decomposedName = "types/compiler/cafe\u0301(x=1).jsonl"
	files := [][2]string{{"types/compiler/a.jsonl", "{}\n"}, {decomposedName, ""}}
	p1, s1 := build(t, t.TempDir(), KindAnswers, files)
	_, s2 := build(t, t.TempDir(), KindAnswers, files)
	if s1 != s2 {
		t.Fatal("same content, different archive hashes")
	}
	// The lock hash is of the uncompressed tar, not the gzip bytes.
	tb, err := Decompress(p1)
	if err != nil {
		t.Fatal(err)
	}
	if h := sha256.Sum256(tb); hex.EncodeToString(h[:]) != s1 {
		t.Fatalf("Close returned %s, tar hashes to %x", s1, h)
	}
	// Hash-only mode (`archive --check`) gives the same value.
	hw, _ := Create("", KindAnswers, pin, "1")
	for _, n := range LicenseFiles {
		hw.Put(n, []byte("license "+n))
	}
	for _, f := range files {
		hw.Put(f[0], []byte(f[1]))
	}
	hw.SetExtra("counts", map[string]int{"n": len(files)})
	if s3, err := hw.Close(); err != nil || s3 != s1 {
		t.Fatalf("hash-only: %s %v, want %s", s3, err, s1)
	}
	a, err := Open(p1, KindAnswers, s1, pin)
	if err != nil {
		t.Fatal(err)
	}
	if string(a.Files["types/compiler/a.jsonl"]) != "{}\n" || len(a.Files) != 4 || string(a.Files["LICENSE.txt"]) != "license LICENSE.txt" || strings.Join(strings.Fields(string(a.Manifest.Extra["counts"])), "") != `{"n":2}` {
		t.Errorf("got %+v", a)
	}
	if _, ok := a.Files[decomposedName]; !ok || a.Manifest.Files[decomposedName] == "" {
		t.Errorf("original name %q missing from files or manifest", decomposedName)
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
	for _, n := range []string{"", "/abs", "..", "../x", "a/../b", "a\\b", ManifestName} {
		if err := w.Put(n, nil); err == nil {
			t.Errorf("name %q accepted", n)
		}
	}
	w.Put("tests/a.json", nil)
	if err := w.Put("tests/a.json", nil); err == nil {
		t.Error("duplicate accepted")
	}
	if err := w.Put("tests/A.json", nil); err == nil {
		t.Error("case-fold collision accepted")
	}
	// No license, no archive.
	w2, _ := Create(filepath.Join(t.TempDir(), "y.tar.gz"), KindInputs, pin, "1")
	w2.Put("tests/a.json", nil)
	if _, err := w2.Close(); err == nil || !strings.Contains(err.Error(), "LICENSE.txt") {
		t.Errorf("archive without license: %v", err)
	}
}

// raw writes an archive by hand, so the reader can be given what the
// writer never produces.
func raw(t *testing.T, entries []tar.Header, bodies []string) (string, string) {
	t.Helper()
	var tb bytes.Buffer
	tw := tar.NewWriter(&tb)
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
	return gzipped(t, tb.Bytes(), nil)
}

// gzipped writes tar bytes gzip-compressed, then extra bytes, and returns
// the path and the tar's sha256.
func gzipped(t *testing.T, tarBytes, extra []byte) (string, string) {
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	gz.Write(tarBytes)
	gz.Close()
	b.Write(extra)
	p := filepath.Join(t.TempDir(), "x.tar.gz")
	os.WriteFile(p, b.Bytes(), 0o644)
	s := sha256.Sum256(tarBytes)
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

// lic is the two license entries every good archive starts with.
func lic(h []tar.Header, b []string) ([]tar.Header, []string) {
	for i := len(LicenseFiles) - 1; i >= 0; i-- {
		h = append([]tar.Header{{Name: LicenseFiles[i]}}, h...)
		b = append([]string{"L"}, b...)
	}
	return h, b
}

func withLic(files map[string]string) map[string]string {
	m := map[string]string{}
	for k, v := range files {
		m[k] = v
	}
	for _, n := range LicenseFiles {
		m[n] = "L"
	}
	return m
}

func TestReaderRefuses(t *testing.T) {
	good := withLic(map[string]string{"types/a.jsonl": "x"})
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
		"wrong part":             {[]tar.Header{{Name: "tests/a.json"}, {Name: ManifestName}}, []string{"x", manifest(withLic(map[string]string{"tests/a.json": "x"}))}},
		"case-fold collision":    {[]tar.Header{{Name: "types/a.jsonl"}, {Name: "types/A.jsonl"}, {Name: ManifestName}}, []string{"x", "x", manifest(good)}},
		"bare dotdot":            {[]tar.Header{{Name: ".."}, {Name: ManifestName}}, []string{"x", manifest(good)}},
		"unknown manifest field": {[]tar.Header{{Name: "types/a.jsonl"}, {Name: ManifestName}}, []string{"x", strings.Replace(manifest(good), `{`, `{"trust_me":true,`, 1)}},
	}
	for name, c := range cases {
		h, b := lic(c.h, c.b)
		p, sum := raw(t, h, b)
		if _, err := Open(p, KindAnswers, sum, pin); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	h, b := lic([]tar.Header{{Name: "types/a.jsonl"}, {Name: ManifestName}}, []string{"x", manifest(good)})
	p, sum := raw(t, h, b)
	if _, err := Open(p, KindAnswers, sum, pin); err != nil {
		t.Errorf("hand-made good archive: %v", err)
	}
	// Without the license files.
	p, sum = raw(t, []tar.Header{{Name: "types/a.jsonl"}, {Name: ManifestName}}, []string{"x", manifest(map[string]string{"types/a.jsonl": "x"})})
	if _, err := Open(p, KindAnswers, sum, pin); err == nil || !strings.Contains(err.Error(), "LICENSE.txt") {
		t.Errorf("no license: %v", err)
	}
}

func TestOpenHashesBeforeParsing(t *testing.T) {
	// Garbage that is not a tar at all, with the wrong hash: the error is
	// the hash mismatch, so no header was parsed first.
	p, _ := gzipped(t, []byte("not a tar"), nil)
	if _, err := Open(p, KindAnswers, strings.Repeat("0", 64), pin); err == nil || !strings.Contains(err.Error(), "corpus.lock") {
		t.Errorf("garbage: %v", err)
	}
	// Bytes after the gzip member are refused.
	p, sum := gzipped(t, make([]byte, 1024), []byte("trailer"))
	if _, err := Open(p, KindAnswers, sum, pin); err == nil || !strings.Contains(err.Error(), "after the gzip") {
		t.Errorf("trailer: %v", err)
	}
	// Not gzip at all.
	q := filepath.Join(t.TempDir(), "plain.tar")
	os.WriteFile(q, make([]byte, 1024), 0o644)
	if _, err := Open(q, KindAnswers, sum, pin); err == nil {
		t.Error("uncompressed file accepted")
	}
}

func TestDecompressCaps(t *testing.T) {
	// Over the compressed cap: refused from stat, before any read.
	p := filepath.Join(t.TempDir(), "big.tar.gz")
	f, _ := os.Create(p)
	f.Truncate(maxCompressed + 1)
	f.Close()
	if _, err := Decompress(p); err == nil || !strings.Contains(err.Error(), "compressed cap") {
		t.Errorf("sparse oversized file: %v", err)
	}
	// A small gzip that expands past the tar cap.
	defer func(c int64) { maxTar = c }(maxTar)
	maxTar = 4 << 20
	var b bytes.Buffer
	gz, _ := gzip.NewWriterLevel(&b, gzip.BestCompression)
	zero := make([]byte, 1<<20)
	for i := 0; int64(i) <= maxTar>>20; i++ {
		gz.Write(zero)
	}
	gz.Close()
	q := filepath.Join(t.TempDir(), "bomb.tar.gz")
	os.WriteFile(q, b.Bytes(), 0o644)
	if _, err := Decompress(q); err == nil || !strings.Contains(err.Error(), "tar cap") {
		t.Errorf("gzip bomb: %v", err)
	}
}

func TestReadShortBody(t *testing.T) {
	// A header that claims more bytes than the stream holds.
	var tb bytes.Buffer
	tw := tar.NewWriter(&tb)
	tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "types/a.jsonl", Size: 4096, Mode: 0o644})
	tw.Write(make([]byte, 100))
	if _, err := read(tb.Bytes()[:512+100]); err == nil {
		t.Error("short body accepted")
	}
}
