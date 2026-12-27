package reference

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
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
	// Variants refused as invalid-path (DESIGN.md 3.2).
	InvalidPath int `json:"invalid_path"`
	// Variants whose name sets an option value the test case does not list.
	VariantMismatch int `json:"variant_mismatch"`
	Stats
	// AppliedCorrections lists the records that took a listed span.
	AppliedCorrections []string `json:"-"`
}

// BuildSuite parses every `.types` file in baselineDir (sorted by name),
// anchors it against the test case under testsRoot, and writes the answers
// and inputs of each variant to out (nil writes nothing). filter, if set, is
// a glob on baseline file names.
func BuildSuite(suite, baselineDir, testsRoot string, out *Outputs, filter string) (*SuiteCounts, error) {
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
	if out == nil {
		out = &Outputs{}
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
		recs, in, err := buildOne(c, suite+"/"+variant, path, root, inErr)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", base, err)
		}
		c.AppliedCorrections = append(c.AppliedCorrections, ApplySpanCorrections(out.ReferenceCommit, recs)...)
		if out.Answers != nil {
			b, err := jsonl(recs)
			if err != nil {
				return nil, err
			}
			if err := out.Answers.Put("types/"+suite+"/"+variant+".jsonl", b); err != nil {
				return nil, err
			}
		}
		if out.Inputs != nil && in != nil {
			if err := putInputs(out.Inputs, suite, variant, in, recs); err != nil {
				return nil, err
			}
		}
	}
	return c, nil
}

// testInput is what buildOne knows about a variant's test case.
type testInput struct {
	TestInput
	paths map[string]string // baseline section name -> virtual path
}

func putInputs(sink Sink, suite, variant string, in *testInput, recs []Record) error {
	qs := make([]Query, len(recs))
	for i, r := range recs {
		f, ok := in.paths[r.File]
		if !ok {
			// A section with no file in the test: its entries are all
			// unanchored and never sent; keep the baseline name.
			f = r.File
		}
		qs[i] = Query{ID: r.ID, File: f, Line: r.Line, Start: r.Start, End: r.End, Text: r.Text, Flags: r.Flags}
	}
	b, err := jsonDoc(&in.TestInput)
	if err != nil {
		return err
	}
	if err := sink.Put("tests/"+suite+"/"+variant+".json", b); err != nil {
		return err
	}
	if b, err = jsonl(qs); err != nil {
		return err
	}
	return sink.Put("queries/"+suite+"/"+variant+".jsonl", b)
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

// buildOne returns the records of one baseline and, when its test case was
// found, the test's inputs for this variant.
func buildOne(c *SuiteCounts, prefix, path string, root *os.Root, inErr bool) ([]Record, *testInput, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	bl, err := ParseBaseline(string(b))
	if err != nil {
		return nil, nil, err
	}
	units := map[string]testcase.Unit{}
	named := map[string]int{} // files of the test by section name
	var in *testInput
	code, err := readTest(root, bl.Header)
	switch {
	case err == nil:
		text := testcase.Decode(code)
		tc := testcase.Split(text, bl.Header)
		opts, ok := testcase.VariantOptions(testcase.Settings(text), prefix[strings.Index(prefix, "/")+1:])
		if !ok {
			c.VariantMismatch++
		}
		in = &testInput{TestInput: TestInput{Test: prefix, Case: bl.Header, Status: "ok", Options: opts,
			CurrentDirectory: tc.CurrentDirectory, Symlinks: tc.Symlinks, Files: []InputFile{}}, paths: map[string]string{}}
		if tc.InvalidPath != "" {
			c.InvalidPath++
			in.Status, in.InvalidPath, in.Symlinks = "invalid-path", tc.InvalidPath, nil
		}
		for _, u := range tc.Units {
			if _, dup := units[u.BaselineName]; dup {
				c.DuplicateUnits++
			}
			units[u.BaselineName] = u
			named[u.BaselineName]++
			in.paths[u.BaselineName] = u.Path
			if tc.InvalidPath == "" {
				// The runner's file system is a map: a later file with
				// the same path replaces the earlier one.
				in.Files = slices.DeleteFunc(in.Files, func(f InputFile) bool { return f.Name == u.Path })
				in.Files = append(in.Files, InputFile{Name: u.Path, Text: u.Content})
			}
		}
	case errors.Is(err, fs.ErrNotExist):
		c.MissingTestFile++
	default:
		return nil, nil, err
	}
	// Each section of a file rebuilds that file's source, so a section may be
	// repeated only as often as the test names the file (three tests at
	// v7.0.2 name one twice). Without this the parse time of a checker's
	// output is bounded only by sections times source size.
	seen := map[string]int{}
	for _, sec := range bl.Sections {
		if seen[sec.Name]++; seen[sec.Name] > max(1, named[sec.Name]) {
			return nil, nil, fmt.Errorf("%s: section %q repeated", path, sec.Name)
		}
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
	return all, in, nil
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

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// Add adds o's counts (not its name) to c.
func (c *SuiteCounts) Add(o *SuiteCounts) {
	c.BaselineFiles += o.BaselineFiles
	c.Variants += o.Variants
	c.ErrorTests += o.ErrorTests
	c.Sections += o.Sections
	c.MissingTestFile += o.MissingTestFile
	c.UnmatchedSections += o.UnmatchedSections
	c.MisalignedSections += o.MisalignedSections
	c.DuplicateUnits += o.DuplicateUnits
	c.InvalidPath += o.InvalidPath
	c.VariantMismatch += o.VariantMismatch
	c.Stats.Add(o.Stats)
	c.AppliedCorrections = append(c.AppliedCorrections, o.AppliedCorrections...)
}
