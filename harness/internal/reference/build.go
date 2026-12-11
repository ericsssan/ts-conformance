package reference

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ericsssan/ts-conformance/harness/internal/testcase"
)

var pathReplacer = strings.NewReplacer("/.ts/", "", "/.lib/", "", "/.src/", "")

// SuiteCounts summarises one suite.
type SuiteCounts struct {
	Suite              string `json:"suite"`
	BaselineFiles      int    `json:"baseline_files"`
	Variants           int    `json:"variants"` // baselines with `(option=value)` in the name
	ErrorTests         int    `json:"error_tests"`
	Sections           int    `json:"sections"`
	MissingTestFile    int    `json:"missing_test_file"`  // baselines whose test case was not found
	UnmatchedSections  int    `json:"unmatched_sections"` // sections with no file of that name in the test
	MisalignedSections int    `json:"misaligned_sections"`
	// Files of a test case whose baseline name another file of the same
	// test already has; the later file wins.
	DuplicateUnits int `json:"duplicate_units"`
	Stats
}

// BuildSuite parses every `.types` file in baselineDir (sorted by name),
// anchors it against the test case under testsRoot, and writes
// outDir/<suite>/<variant>.jsonl. outDir may be empty to skip writing.
// filter, if set, is a glob on baseline file names.
func BuildSuite(suite, baselineDir, testsRoot, outDir, filter string) (*SuiteCounts, error) {
	glob := "*.types"
	if filter != "" {
		glob = filter
	}
	names, err := filepath.Glob(filepath.Join(baselineDir, glob))
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	c := &SuiteCounts{Suite: suite}
	// Test files are read through an os.Root so a baseline header cannot
	// reach outside the tests root, by `..` or by a symlink.
	root, err := os.OpenRoot(testsRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if outDir != "" {
		if err := os.MkdirAll(filepath.Join(outDir, suite), 0o755); err != nil {
			return nil, err
		}
	}
	for _, path := range names {
		if !strings.HasSuffix(path, ".types") {
			continue
		}
		base := filepath.Base(path)
		variant := VariantName(base)
		c.BaselineFiles++
		if strings.Contains(variant, "(") {
			c.Variants++
		}
		inErr := exists(filepath.Join(baselineDir, variant+".errors.txt"))
		if inErr {
			c.ErrorTests++
		}
		recs, err := buildOne(c, suite+"/"+variant, path, root, inErr)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", base, err)
		}
		if outDir != "" {
			if err := writeJSONL(filepath.Join(outDir, suite, variant+".jsonl"), recs); err != nil {
				return nil, err
			}
		}
	}
	return c, nil
}

// readTest reads the test case a baseline header names. The header must be
// a local path (not absolute, no `..`); os.Root keeps symlinks inside root.
func readTest(root *os.Root, header string) ([]byte, error) {
	p := filepath.FromSlash(header)
	if header == "" || !filepath.IsLocal(p) {
		return nil, fmt.Errorf("baseline header %q is not a path inside the tests root", header)
	}
	f, err := root.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

func buildOne(c *SuiteCounts, prefix, path string, root *os.Root, inErr bool) ([]Record, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	bl, err := ParseBaseline(string(b))
	if err != nil {
		return nil, err
	}
	units := map[string]testcase.Unit{}
	code, err := readTest(root, bl.Header)
	switch {
	case err == nil:
		for _, u := range testcase.Split(testcase.Decode(code), bl.Header).Units {
			if _, dup := units[u.BaselineName]; dup {
				c.DuplicateUnits++
			}
			units[u.BaselineName] = u
		}
	case errors.Is(err, fs.ErrNotExist):
		c.MissingTestFile++
	default:
		return nil, err
	}
	var all []Record
	for _, sec := range bl.Sections {
		c.Sections++
		in := FileInput{Name: sec.Name}
		u, ok := units[sec.Name]
		if ok {
			in.Source = NewSource(u.Content)
			lines := in.Source.Lines()
			for i := range lines {
				lines[i] = pathReplacer.Replace(lines[i])
			}
			in.Entries, err = Align(sec, lines)
			if err != nil {
				c.MisalignedSections++
				in.Source = nil
			}
		} else {
			c.UnmatchedSections++
		}
		if in.Source == nil {
			// Keep the entries in the denominator; with no source they
			// all end up unanchored.
			in.Entries = entriesWithoutSource(sec)
		}
		recs, st := BuildRecords(prefix, in, inErr)
		c.Stats.Add(st)
		all = append(all, recs...)
	}
	return all, nil
}

// entriesWithoutSource numbers the `>` lines of a section by the count of
// preceding source lines. Only used when the section cannot be aligned.
func entriesWithoutSource(sec Section) []RawEntry {
	var out []RawEntry
	n := 0
	for _, l := range sec.Lines {
		if l.Entry {
			out = append(out, RawEntry{Line: max(n-1, 0), Raw: l.Text})
		} else {
			n++
		}
	}
	return out
}

func writeJSONL(path string, recs []Record) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	for i := range recs {
		if err := enc.Encode(&recs[i]); err != nil {
			f.Close()
			return err
		}
	}
	if err := w.Flush(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
