package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"unicode/utf8"

	"github.com/ericsssan/ts-conformance/harness/internal/safetext"
	"github.com/ericsssan/ts-conformance/harness/internal/score"
)

const (
	entriesName     = "entries.jsonl"
	maxEntriesBytes = 128 << 20
	maxEntryLine    = 16 << 10
	maxDiffEntries  = 1_000_000
	outcomeCount    = int(score.Exact) + 1
)

type entryWriter struct {
	file        *os.File
	buf         *bufio.Writer
	hash        hash.Hash
	occurrences map[string]int
	bytes, rows int
}

func newEntryWriter(dir string) (*entryWriter, error) {
	f, err := os.OpenFile(filepath.Join(dir, entriesName), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, quoted(err)
	}
	h := sha256.New()
	return &entryWriter{file: f, buf: bufio.NewWriter(io.MultiWriter(f, h)), hash: h, occurrences: make(map[string]int)}, nil
}

func (w *entryWriter) add(id string, outcome score.Outcome) error {
	if id == "" || !utf8.ValidString(id) {
		return errors.New("invalid entry ID")
	}
	// Some baselines repeat a file section, reusing its reference IDs.
	// Reference IDs end in a numeric index, so this suffix cannot collide
	// with an original ID. The order comes from the hashed reference stream.
	w.occurrences[id]++
	if n := w.occurrences[id]; n > 1 {
		id += "#occurrence=" + strconv.Itoa(n)
	}
	line, err := json.Marshal([2]string{id, outcome.String()})
	if err != nil {
		return err
	}
	w.bytes += len(line) + 1
	w.rows++
	if len(line)+1 >= maxEntryLine || w.bytes > maxEntriesBytes || w.rows > maxDiffEntries {
		return errors.New("entries.jsonl exceeds the size limits for run-diff")
	}
	if _, err := w.buf.Write(append(line, '\n')); err != nil {
		return quoted(err)
	}
	return nil
}

func (w *entryWriter) finish() (string, error) {
	if err := w.buf.Flush(); err != nil {
		return "", quoted(err)
	}
	if err := w.file.Close(); err != nil {
		return "", quoted(err)
	}
	return hex.EncodeToString(w.hash.Sum(nil)), nil
}

func cmdRunDiff(args []string, out io.Writer) error {
	if len(args) != 2 {
		return errors.New("usage: harness run-diff OLD_DIR NEW_DIR")
	}
	old, err := readDiffSummary(args[0])
	if err != nil {
		return fmt.Errorf("old run: %w", err)
	}
	newer, err := readDiffSummary(args[1])
	if err != nil {
		return fmt.Errorf("new run: %w", err)
	}
	if err := comparableRuns(old, newer); err != nil {
		return err
	}
	before, err := readDiffEntries(args[0], old)
	if err != nil {
		return fmt.Errorf("old run: %w", err)
	}
	after, err := readDiffEntries(args[1], newer)
	if err != nil {
		return fmt.Errorf("new run: %w", err)
	}
	ids := make([]string, 0, len(before))
	for id := range before {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var counts [outcomeCount][outcomeCount]int
	var changed []string
	for _, id := range ids {
		to, ok := after[id]
		if !ok {
			return fmt.Errorf("entry %s is missing from the new run", safetext.Quote(id))
		}
		from := before[id]
		counts[from][to]++
		if from != to {
			changed = append(changed, id)
		}
	}
	if len(after) != len(before) {
		return errors.New("entries are missing from the old run (the new run has additional IDs)")
	}
	w := bufio.NewWriter(out)
	fmt.Fprintf(w, "Checker %s: %s -> %s\n", safetext.Quote(old.Checker), displayVersion(old.CheckerVersion), displayVersion(newer.CheckerVersion))
	fmt.Fprintf(w, "%d of %d entries changed\n", len(changed), len(ids))
	for from := score.Declined; from <= score.Exact; from++ {
		for to := score.Declined; to <= score.Exact; to++ {
			if n := counts[from][to]; n != 0 {
				fmt.Fprintf(w, "%s -> %s: %d\n", from, to, n)
			}
		}
	}
	for _, id := range changed {
		fmt.Fprintf(w, "%s: %s -> %s\n", safetext.Quote(id), before[id], after[id])
	}
	return w.Flush()
}

func displayVersion(version string) string {
	if version == "" {
		return "(unknown)"
	}
	return safetext.Quote(version)
}

func readDiffSummary(dir string) (*RunSummary, error) {
	f, err := openRegular(filepath.Join(dir, "summary.json"))
	if err != nil {
		return nil, errors.New(safetext.Quote(err.Error()))
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxSummaryBytes+1))
	if err != nil {
		return nil, errors.New(safetext.Quote(err.Error()))
	}
	if len(b) > maxSummaryBytes {
		return nil, fmt.Errorf("summary.json is over %d bytes", maxSummaryBytes)
	}
	if err := checkKeys(b); err != nil {
		return nil, fmt.Errorf("summary.json: %s", safetext.Quote(err.Error()))
	}
	var s RunSummary
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("summary.json: %s", safetext.Quote(err.Error()))
	}
	if s.EntriesSHA256 == "" {
		return nil, errors.New("summary.json has no entry outcomes; collect them with run --entries")
	}
	for _, field := range []struct{ name, value string }{
		{"entries_sha256", s.EntriesSHA256},
		{"inputs_sha256", s.InputsSHA256},
		{"answers_sha256", s.AnswersSHA256},
	} {
		if _, err := hex.DecodeString(field.value); len(field.value) != 64 || err != nil {
			return nil, fmt.Errorf("summary.json has invalid %s", field.name)
		}
	}
	if s.Aborted != "" {
		return nil, errors.New("summary.json describes an aborted run")
	}
	if !possible(s.Summary.All) || s.Summary.All.N > maxDiffEntries {
		return nil, errors.New("summary.json has invalid entry totals")
	}
	if s.Sample < 0 || (s.Sample > 1 && !s.Partial) {
		return nil, errors.New("summary.json has invalid sampling settings")
	}
	return &s, nil
}

func comparableRuns(a, b *RunSummary) error {
	for _, f := range []struct{ name, old, newer string }{
		{"checker", a.Checker, b.Checker},
		{"repository", a.Repository, b.Repository},
		{"kind", a.Kind, b.Kind},
		{"typescript_tag", a.Tag, b.Tag},
		{"typescript_commit", a.Commit, b.Commit},
		{"inputs_sha256", a.InputsSHA256, b.InputsSHA256},
		{"answers_sha256", a.AnswersSHA256, b.AnswersSHA256},
		{"parser_version", a.ParserVersion, b.ParserVersion},
		{"normaliser_version", a.Summary.NormaliserVersion, b.Summary.NormaliserVersion},
	} {
		if f.old == "" || f.old != f.newer {
			return fmt.Errorf("runs must have a matching %s", f.name)
		}
	}
	if a.Partial != b.Partial || max(1, a.Sample) != max(1, b.Sample) {
		return errors.New("runs must have matching sampling and partial-run settings")
	}
	return nil
}

func readDiffEntries(dir string, s *RunSummary) (map[string]score.Outcome, error) {
	f, err := openRegular(filepath.Join(dir, entriesName))
	if err != nil {
		return nil, errors.New(safetext.Quote(err.Error()))
	}
	defer f.Close()
	h := sha256.New()
	r := &io.LimitedReader{R: f, N: maxEntriesBytes + 1}
	scanner := bufio.NewScanner(io.TeeReader(r, h))
	scanner.Buffer(nil, maxEntryLine)
	all := s.Summary.All
	want := [outcomeCount]int{all.Declined(), all.Wrong(), all.Normalised - all.Exact, all.Exact}
	var totals [outcomeCount]int
	entries := make(map[string]score.Outcome)
	for scanner.Scan() {
		var row []string
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil || len(row) != 2 || row[0] == "" || !utf8.Valid(scanner.Bytes()) {
			return nil, fmt.Errorf("%s line %d: expected an ID and outcome", entriesName, len(entries)+1)
		}
		id := row[0]
		if _, ok := entries[id]; ok {
			return nil, fmt.Errorf("%s line %d: duplicate entry ID %s", entriesName, len(entries)+1, safetext.Quote(id))
		}
		outcome, ok := parseOutcome(row[1])
		if !ok {
			return nil, fmt.Errorf("%s line %d: invalid outcome", entriesName, len(entries)+1)
		}
		if len(entries) == all.N {
			return nil, fmt.Errorf("%s has more entries than summary.json", entriesName)
		}
		entries[id] = outcome
		totals[outcome]++
	}
	if r.N == 0 {
		return nil, fmt.Errorf("%s is over %d bytes", entriesName, maxEntriesBytes)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("%s: %s", entriesName, safetext.Quote(err.Error()))
	}
	if len(entries) != all.N {
		return nil, fmt.Errorf("%s is missing entries: read %d of %d from summary.json", entriesName, len(entries), all.N)
	}
	if totals != want {
		return nil, fmt.Errorf("%s outcome counts do not match summary.json", entriesName)
	}
	if hex.EncodeToString(h.Sum(nil)) != s.EntriesSHA256 {
		return nil, fmt.Errorf("%s hash does not match summary.json", entriesName)
	}
	return entries, nil
}

func parseOutcome(name string) (score.Outcome, bool) {
	for o := score.Declined; o <= score.Exact; o++ {
		if o.String() == name {
			return o, true
		}
	}
	return 0, false
}

// Open in nonblocking mode so an untrusted path to a FIFO cannot hang the read.
func openRegular(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err == nil && info.Mode().IsRegular() {
		return f, nil
	}
	f.Close()
	if err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("%s is not a regular file", path)
}
