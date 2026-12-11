// Package archive writes and checks the two reference archives of a pin
// (DESIGN.md 2.3): the inputs archive (tests/ and queries/, no types) and
// the answers archive (types/).
//
// An archive is a gzip-compressed tar of regular files written in a fixed
// order with fixed metadata, so the same reference always gives the same
// bytes with the same Go version, followed by manifest.json, which lists the
// sha256 of every other file. The trusted values are inputs_sha256 and
// answers_sha256 in corpus.lock: Open hashes the archive and compares it
// with the lock first, and only then checks the manifest against the
// archive's contents, never the other way round.
package archive

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"strings"
)

// Kinds of archive.
const (
	KindInputs  = "inputs"
	KindAnswers = "answers"
)

// FormatVersion changes when the archive layout changes.
const FormatVersion = 1

// ManifestName is the last file of every archive.
const ManifestName = "manifest.json"

// Size caps for reading an archive: a corrupt or hostile archive cannot make
// the reader allocate or decompress without bound.
const (
	MaxFileBytes  = 64 << 20
	MaxTotalBytes = 8 << 30
	MaxFiles      = 1 << 20
)

// Pin names the corpus an archive was built from.
type Pin struct {
	Tag         string   `json:"typescript_tag"`
	Commit      string   `json:"typescript_commit"`
	TestsCommit string   `json:"tests_commit"`
	Layout      string   `json:"layout"`
	Suites      []string `json:"suites"`
}

// Manifest is manifest.json.
type Manifest struct {
	Kind          string `json:"kind"`
	FormatVersion int    `json:"format_version"`
	Pin
	ParserVersion string `json:"parser_version"`
	// Extra is kind-specific data (counts, lib files).
	Extra map[string]json.RawMessage `json:"extra,omitempty"`
	// Files maps every other file in the archive to its sha256.
	Files map[string]string `json:"files"`
}

// Writer is a reference.Sink that writes one archive.
type Writer struct {
	f     *os.File
	h     io.Writer
	sum   func() []byte
	gz    *gzip.Writer
	tw    *tar.Writer
	m     Manifest
	names map[string]bool
}

// Create starts an archive at path, which must not exist.
func Create(p, kind string, pin Pin, parserVersion string) (*Writer, error) {
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	gz, _ := gzip.NewWriterLevel(io.MultiWriter(f, h), gzip.BestCompression)
	// No name or time in the gzip header: the bytes depend only on content.
	return &Writer{f: f, h: h, sum: func() []byte { return h.Sum(nil) }, gz: gz, tw: tar.NewWriter(gz),
		m:     Manifest{Kind: kind, FormatVersion: FormatVersion, Pin: pin, ParserVersion: parserVersion, Files: map[string]string{}},
		names: map[string]bool{}}, nil
}

func (w *Writer) Put(name string, data []byte) error {
	if err := checkName(name); err != nil {
		return err
	}
	if name == ManifestName || w.names[name] {
		return fmt.Errorf("archive: duplicate file %s", name)
	}
	if len(data) > MaxFileBytes {
		return fmt.Errorf("archive: %s is %d bytes, over the %d cap", name, len(data), MaxFileBytes)
	}
	w.names[name] = true
	s := sha256.Sum256(data)
	w.m.Files[name] = hex.EncodeToString(s[:])
	return w.put(name, data)
}

func (w *Writer) put(name string, data []byte) error {
	hdr := &tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o644, Size: int64(len(data)), Format: tar.FormatPAX}
	if err := w.tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err := w.tw.Write(data)
	return err
}

// SetExtra records kind-specific data in the manifest.
func (w *Writer) SetExtra(key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if w.m.Extra == nil {
		w.m.Extra = map[string]json.RawMessage{}
	}
	w.m.Extra[key] = b
	return nil
}

// Close writes the manifest, finishes the archive and returns its sha256.
func (w *Writer) Close() (string, error) {
	b, err := json.MarshalIndent(&w.m, "", " ")
	if err == nil {
		err = w.put(ManifestName, append(b, '\n'))
	}
	if err == nil {
		err = w.tw.Close()
	}
	if err == nil {
		err = w.gz.Close()
	}
	if cerr := w.f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(w.f.Name())
		return "", err
	}
	return hex.EncodeToString(w.sum()), nil
}

// Abort removes a partly written archive.
func (w *Writer) Abort() {
	w.f.Close()
	os.Remove(w.f.Name())
}

func checkName(name string) error {
	if name == "" || strings.HasPrefix(name, "/") || strings.ContainsAny(name, "\x00\\") || path.Clean(name) != name || name == "." || strings.HasPrefix(name, "../") {
		return fmt.Errorf("archive: bad file name %q", name)
	}
	return nil
}

// Archive is an opened, verified archive held in memory by file name.
type Archive struct {
	Manifest Manifest
	Files    map[string][]byte
	SHA256   string
}

// HashFile returns the sha256 of a file's bytes as stored.
func HashFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Open reads the archive at p and checks it, in this order: its sha256
// against want (the value from corpus.lock; empty is refused), then every
// entry (regular files with clean, unique names, within the size caps),
// then the manifest against the archive (same kind and pin, and exactly the
// files and hashes found). The whole compressed file is read once into
// memory, so the bytes hashed are the bytes parsed.
func Open(p, kind, want string, pin Pin) (*Archive, error) {
	if want == "" {
		return nil, fmt.Errorf("%s: corpus.lock has no %s_sha256; build the archives and record their hashes first", p, kind)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	s := sha256.Sum256(raw)
	got := hex.EncodeToString(s[:])
	if got != want {
		return nil, fmt.Errorf("%s: sha256 %s, corpus.lock %s_sha256 is %s", p, got, kind, want)
	}
	a, err := read(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	a.SHA256 = got
	if err := a.check(kind, pin); err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	return a, nil
}

func read(raw []byte) (*Archive, error) {
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	gz.Multistream(false)
	tr := tar.NewReader(gz)
	a := &Archive{Files: map[string][]byte{}}
	var total int64
	var manifest []byte
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if manifest != nil {
			return nil, fmt.Errorf("%s is not the last file", ManifestName)
		}
		if hdr.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("%s: not a regular file (type %q)", hdr.Name, hdr.Typeflag)
		}
		if err := checkName(hdr.Name); err != nil {
			return nil, err
		}
		if hdr.Size < 0 || hdr.Size > MaxFileBytes {
			return nil, fmt.Errorf("%s: size %d over the cap", hdr.Name, hdr.Size)
		}
		if total += hdr.Size; total > MaxTotalBytes || len(a.Files) >= MaxFiles {
			return nil, errors.New("archive over the size or file-count cap")
		}
		if _, dup := a.Files[hdr.Name]; dup {
			return nil, fmt.Errorf("duplicate file %s", hdr.Name)
		}
		b, err := io.ReadAll(io.LimitReader(tr, hdr.Size))
		if err != nil {
			return nil, err
		}
		if hdr.Name == ManifestName {
			manifest = b
			continue
		}
		a.Files[hdr.Name] = b
	}
	// Only zero padding may follow the end of the tar stream.
	rest, err := io.ReadAll(io.LimitReader(gz, 1<<20+1))
	if err != nil {
		return nil, err
	}
	if len(rest) > 1<<20 || bytes.ContainsFunc(rest, func(r rune) bool { return r != 0 }) {
		return nil, errors.New("data after the end of the tar stream")
	}
	if manifest == nil {
		return nil, fmt.Errorf("no %s", ManifestName)
	}
	dec := json.NewDecoder(bytes.NewReader(manifest))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&a.Manifest); err != nil {
		return nil, fmt.Errorf("%s: %v", ManifestName, err)
	}
	return a, nil
}

func (a *Archive) check(kind string, pin Pin) error {
	m := &a.Manifest
	if m.Kind != kind || m.FormatVersion != FormatVersion {
		return fmt.Errorf("manifest says kind %q format %d, want %q format %d", m.Kind, m.FormatVersion, kind, FormatVersion)
	}
	if m.Tag != pin.Tag || m.Commit != pin.Commit || m.TestsCommit != pin.TestsCommit || m.Layout != pin.Layout ||
		strings.Join(m.Suites, ",") != strings.Join(pin.Suites, ",") {
		return fmt.Errorf("manifest pin %+v differs from corpus.lock %+v", m.Pin, pin)
	}
	got := map[string]string{}
	for n, b := range a.Files {
		s := sha256.Sum256(b)
		got[n] = hex.EncodeToString(s[:])
	}
	if !maps.Equal(got, m.Files) {
		for n, h := range m.Files {
			if got[n] != h {
				return fmt.Errorf("manifest lists %s with sha256 %s, archive has %q", n, h, got[n])
			}
		}
		for n := range got {
			if _, ok := m.Files[n]; !ok {
				return fmt.Errorf("%s is in the archive but not in the manifest", n)
			}
		}
	}
	prefixes := map[string][]string{KindInputs: {"tests/", "queries/"}, KindAnswers: {"types/"}}[kind]
	for n := range a.Files {
		ok := false
		for _, p := range prefixes {
			ok = ok || strings.HasPrefix(n, p)
		}
		if !ok {
			return fmt.Errorf("%s does not belong in the %s archive", n, kind)
		}
	}
	return nil
}
