package reference

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
)

// Sink receives the files of a reference, one whole file at a time, by
// slash-separated name relative to the reference root.
type Sink interface {
	Put(name string, data []byte) error
}

// DirSink writes files under a directory.
type DirSink string

func (d DirSink) Put(name string, data []byte) error {
	p := filepath.Join(string(d), filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o644)
}

// Outputs says where BuildSuite writes. A nil sink skips that part.
type Outputs struct {
	// ReferenceCommit enables span corrections verified against this pin.
	ReferenceCommit string
	// Answers gets types/<suite>/<variant>.jsonl (records with types).
	Answers Sink
	// Inputs gets tests/<suite>/<variant>.json (what an adapter is sent)
	// and queries/<suite>/<variant>.jsonl (records without types).
	Inputs Sink
}

// TestInput is tests/<suite>/<variant>.json: one request to an adapter
// without its queries (DESIGN.md 3.2).
type TestInput struct {
	Test string `json:"test"`
	// Case is the test case file, relative to the tests root.
	Case string `json:"case"`
	// Status is "ok" or "invalid-path"; an invalid-path test has no files
	// and is never sent to an adapter.
	Status      string `json:"status"`
	InvalidPath string `json:"invalid_path,omitempty"`
	// Options are the variant's `// @option` values as written (names
	// lower-cased); the variant's own options are set to its values.
	Options          map[string]string `json:"options"`
	CurrentDirectory string            `json:"current_directory"`
	Files            []InputFile       `json:"files"`
	Symlinks         map[string]string `json:"symlinks,omitempty"`
}

// InputFile is one file of a test, by absolute virtual path.
type InputFile struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

// Query is one line of queries/<suite>/<variant>.jsonl: a record without
// its type. File is the absolute virtual path of the file, as in
// TestInput.Files. Unanchored queries are listed but never sent.
type Query struct {
	ID    string   `json:"id"`
	File  string   `json:"file"`
	Line  int      `json:"line"`
	Start *int     `json:"start,omitempty"`
	End   *int     `json:"end,omitempty"`
	Text  string   `json:"text"`
	Flags []string `json:"flags,omitempty"`
}

func jsonl[T any](items []T) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	for i := range items {
		if err := enc.Encode(&items[i]); err != nil {
			return nil, err
		}
	}
	return b.Bytes(), nil
}

func jsonDoc(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	err := enc.Encode(v)
	return b.Bytes(), err
}
