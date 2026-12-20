// Package archive writes and checks the two reference archives of a pin
// (DESIGN.md 2.3): the inputs archive (tests/ and queries/, no types) and
// the answers archive (types/).
//
// An archive is a tar of regular files written in a fixed order with fixed
// metadata, followed by manifest.json, which lists the sha256 of every other
// file. Both archives carry TypeScript's LICENSE.txt and
// ThirdPartyNoticeText.txt from the pinned tree (Apache-2.0 section 4).
//
// The trusted values are inputs_sha256 and answers_sha256 in corpus.lock,
// and they are the sha256 of the uncompressed tar, whose bytes depend only
// on the content. gzip is transport only: deflate output can change between
// Go releases, so the compressed bytes are never hashed. Open decompresses
// under a size cap, hashes the tar and compares it with the lock first, and
// only then parses any header or checks the manifest, never the other way
// round.
package archive

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Kinds of archive.
const (
	KindInputs  = "inputs"
	KindAnswers = "answers"
)

// FormatVersion changes when the archive layout changes.
const FormatVersion = 2

// ManifestName is the last file of every archive.
const ManifestName = "manifest.json"

// LicenseFiles are TypeScript's license and notice, copied from the pinned
// tree into the root of both archives. Every archive must have them.
var LicenseFiles = []string{"LICENSE.txt", "ThirdPartyNoticeText.txt"}

// Size caps for reading an archive: a corrupt or hostile archive cannot make
// the reader allocate or decompress without bound. The compressed file is
// stat'ed and refused over MaxCompressedBytes before it is read, and the
// tar is refused as soon as it decompresses past MaxTarBytes. At v7.0.2 each
// tar is about 148 MiB (about 10 MiB compressed), so the caps leave room for
// corpus growth without letting a hostile file cost more than 512 MiB.
const (
	MaxFileBytes       = 64 << 20
	MaxTarBytes        = 512 << 20
	MaxCompressedBytes = 64 << 20
	MaxFiles           = 1 << 20
)

// The caps Decompress applies; tests lower them.
var maxCompressed, maxTar int64 = MaxCompressedBytes, MaxTarBytes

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
	f     *os.File // nil when only hashing
	h     hash.Hash
	gz    *gzip.Writer // nil when only hashing
	tw    *tar.Writer
	size  *countWriter
	kind  string
	m     Manifest
	names map[string]string // fold key -> name
}

type countWriter struct{ n int64 }

func (c *countWriter) Write(b []byte) (int, error) { c.n += int64(len(b)); return len(b), nil }

// Create starts an archive at path, which must not exist. With path "" the
// archive is only hashed and nothing is written (`harness archive --check`).
func Create(p, kind string, pin Pin, parserVersion string) (*Writer, error) {
	w := &Writer{h: sha256.New(), size: &countWriter{}, kind: kind,
		m:     Manifest{Kind: kind, FormatVersion: FormatVersion, Pin: pin, ParserVersion: parserVersion, Files: map[string]string{}},
		names: map[string]string{}}
	tarOut := io.MultiWriter(w.h, w.size)
	if p != "" {
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return nil, err
		}
		w.f = f
		// No name or time in the gzip header. The compressed bytes are
		// not hashed; only the tar is (package comment).
		w.gz, _ = gzip.NewWriterLevel(f, gzip.BestCompression)
		tarOut = io.MultiWriter(tarOut, w.gz)
	}
	w.tw = tar.NewWriter(tarOut)
	return w, nil
}

// foldKey normalizes before case folding so canonically equivalent names
// start with the same spelling, then normalizes the folded result back to NFC.
func foldKey(name string) string {
	name = norm.NFC.String(name)
	return norm.NFC.String(strings.ToLower(strings.ToUpper(name)))
}

func (w *Writer) Put(name string, data []byte) error {
	if err := checkName(name); err != nil {
		return err
	}
	key := foldKey(name)
	if name == ManifestName || w.names[key] != "" {
		return fmt.Errorf("archive: duplicate file %s after case folding and NFC normalization", name)
	}
	if len(data) > MaxFileBytes {
		return fmt.Errorf("archive: %s is %d bytes, over the %d cap", name, len(data), MaxFileBytes)
	}
	w.names[key] = name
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

// Close writes the manifest, finishes the archive and returns the sha256 of
// the uncompressed tar, the value corpus.lock records.
func (w *Writer) Close() (string, error) {
	var err error
	for _, n := range LicenseFiles {
		if _, ok := w.m.Files[n]; !ok && err == nil {
			err = fmt.Errorf("archive: %s missing (TypeScript's license must ship with the archive)", n)
		}
	}
	if err == nil {
		var b []byte
		b, err = json.MarshalIndent(&w.m, "", " ")
		if err == nil {
			err = w.put(ManifestName, append(b, '\n'))
		}
	}
	if err == nil {
		err = w.tw.Close()
	}
	if err == nil && w.size.n > MaxTarBytes {
		err = fmt.Errorf("archive: tar is %d bytes, over the %d reader cap; raise MaxTarBytes with a reason", w.size.n, MaxTarBytes)
	}
	if err == nil && w.gz != nil {
		err = w.gz.Close()
	}
	if w.f != nil {
		if cerr := w.f.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			if fi, serr := os.Stat(w.f.Name()); serr != nil || fi.Size() > MaxCompressedBytes {
				err = fmt.Errorf("archive: %s over the %d compressed cap (%v)", w.f.Name(), MaxCompressedBytes, serr)
			}
		}
		if err != nil {
			os.Remove(w.f.Name())
		}
	}
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(w.h.Sum(nil)), nil
}

// Size is the number of tar bytes written so far.
func (w *Writer) Size() int64 { return w.size.n }

// Abort removes a partly written archive.
func (w *Writer) Abort() {
	if w.f != nil {
		w.f.Close()
		os.Remove(w.f.Name())
	}
}

func checkName(name string) error {
	if !utf8.ValidString(name) || name == "" || strings.HasPrefix(name, "/") || strings.ContainsAny(name, "\x00\\") || path.Clean(name) != name || name == "." || name == ".." || strings.HasPrefix(name, "../") {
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

// Open reads the archive at p and checks it, in this order: the compressed
// file's size (stat'ed before reading) against MaxCompressedBytes; the
// whole gzip stream decompressed into memory, refused past MaxTarBytes;
// the sha256 of that tar against want (the value from corpus.lock; empty is
// refused); and only then every entry (regular files with clean names,
// unique even when case is folded, within the size caps, each read in full)
// and the manifest against the archive (same kind and pin, exactly the
// files and hashes found, both license files present). No header is parsed
// before the hash matches, and the bytes hashed are the bytes parsed.
func Open(p, kind, want string, pin Pin) (*Archive, error) {
	if want == "" {
		return nil, fmt.Errorf("%s: corpus.lock has no %s_sha256; build the archives and record their hashes first", p, kind)
	}
	tb, err := Decompress(p)
	if err != nil {
		return nil, err
	}
	s := sha256.Sum256(tb)
	got := hex.EncodeToString(s[:])
	if got != want {
		return nil, fmt.Errorf("%s: tar sha256 %s, corpus.lock %s_sha256 is %s", p, got, kind, want)
	}
	a, err := read(tb)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	a.SHA256 = got
	if err := a.check(kind, pin); err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	return a, nil
}

// Decompress returns the tar inside the gzip file at p, within the caps. It
// parses no tar header. Exactly one gzip member is allowed, with nothing
// after it.
func Decompress(p string) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: not a regular file", p)
	}
	if fi.Size() > maxCompressed {
		return nil, fmt.Errorf("%s: %d bytes, over the %d compressed cap", p, fi.Size(), maxCompressed)
	}
	br := bufio.NewReader(io.LimitReader(f, maxCompressed+1))
	gz, err := gzip.NewReader(br)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	gz.Multistream(false)
	tb, err := io.ReadAll(io.LimitReader(gz, maxTar+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	if int64(len(tb)) > maxTar {
		return nil, fmt.Errorf("%s: decompresses past the %d tar cap", p, maxTar)
	}
	if _, err := br.ReadByte(); err != io.EOF {
		return nil, fmt.Errorf("%s: data after the gzip stream", p)
	}
	return tb, nil
}

func read(tb []byte) (*Archive, error) {
	r := bytes.NewReader(tb)
	tr := tar.NewReader(r)
	a := &Archive{Files: map[string][]byte{}}
	folded := map[string]string{}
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
		if total += hdr.Size; total > MaxTarBytes || len(a.Files) >= MaxFiles {
			return nil, errors.New("archive over the size or file-count cap")
		}
		key := foldKey(hdr.Name)
		if prev, dup := folded[key]; dup {
			return nil, fmt.Errorf("duplicate file %s (as %s after case folding and NFC normalization)", hdr.Name, prev)
		}
		folded[key] = hdr.Name
		b := make([]byte, hdr.Size)
		if _, err := io.ReadFull(tr, b); err != nil {
			return nil, fmt.Errorf("%s: read %v, header says %d bytes", hdr.Name, err, hdr.Size)
		}
		if hdr.Name == ManifestName {
			manifest = b
			continue
		}
		a.Files[hdr.Name] = b
	}
	// Only zero padding may follow the end of the tar stream.
	rest, _ := io.ReadAll(r)
	if bytes.ContainsFunc(rest, func(r rune) bool { return r != 0 }) {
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
	for _, n := range LicenseFiles {
		if _, ok := a.Files[n]; !ok {
			return fmt.Errorf("no %s (TypeScript's license must ship with the archive)", n)
		}
	}
	prefixes := map[string][]string{KindInputs: {"tests/", "queries/"}, KindAnswers: {"types/"}}[kind]
	for n := range a.Files {
		ok := slices.Contains(LicenseFiles, n)
		for _, p := range prefixes {
			ok = ok || strings.HasPrefix(n, p)
		}
		if !ok {
			return fmt.Errorf("%s does not belong in the %s archive", n, kind)
		}
	}
	return nil
}
