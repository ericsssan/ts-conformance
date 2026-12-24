package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/ericsssan/ts-conformance/harness/internal/reference"
	"github.com/ericsssan/ts-conformance/harness/internal/testcase"
)

type spanCounts struct {
	compared, ambiguous, unanchored int
}

var tier1Paths = strings.NewReplacer("/.ts/", "", "/.lib/", "", "/.src/", "")

// auditSpans runs only after the bytes match. Sections and entries are then
// paired in baseline order, including repeated expression text.
func (c *spanCounts) auditSpans(test string, baseline []byte, units []testcase.Unit, facts []fact) error {
	parsed, err := reference.ParseBaseline(string(baseline))
	if err != nil {
		return err
	}
	sources := make(map[string]string, len(units))
	for _, unit := range units {
		sources[unit.Path] = unit.Content
	}
	var problems []error
	for _, section := range parsed.Sections {
		if len(facts) == 0 || !facts[0].Section || prefixes.Replace(facts[0].File) != section.Name {
			return fmt.Errorf("cannot pair span facts with section %q", section.Name)
		}
		source := reference.NewSource(sources[facts[0].File])
		facts = facts[1:]
		n := 0
		for n < len(facts) && !facts[n].Section {
			n++
		}
		entries := facts[:n]
		facts = facts[n:]
		if err := checkNesting(entries); err != nil {
			problems = append(problems, err)
		}
		lines := source.Lines()
		for i := range lines {
			lines[i] = tier1Paths.Replace(lines[i])
		}
		raw, err := reference.Align(section, lines)
		if err != nil {
			// Tier 1 cannot independently anchor a misaligned section.
			c.unanchored += len(entries)
			continue
		}
		records, _ := reference.BuildRecords(test, reference.FileInput{Name: section.Name, Source: source, Entries: raw}, false)
		anchored := slices.Clone(records)
		reference.ApplySpanCorrections(commit, records)
		if len(records) != len(entries) {
			problems = append(problems, fmt.Errorf("%s: Tier 1 has %d entries, dumper has %d", section.Name, len(records), len(entries)))
			continue
		}
		for i, r := range records {
			if r.Has(reference.FlagAmbiguousAnchor) || r.Has(reference.FlagAmbiguousSplit) {
				c.ambiguous++
				if err := checkAmbiguous(commit, anchored[i], entries[i]); err != nil {
					problems = append(problems, err)
				}
				continue
			}
			if r.Has(reference.FlagUnanchored) {
				c.unanchored++
				continue
			}
			c.compared++
			f := entries[i]
			if f.Start == nil || f.End == nil {
				problems = append(problems, fmt.Errorf("%s: Tier 1 has an anchor, dumper has no span", r.ID))
			} else if *f.Start != *r.Start || *f.End != *r.End || f.Line != r.Line+1 {
				problems = append(problems, fmt.Errorf("%s: Tier 1 span %d..%d on line %d, dumper span %d..%d on line %d",
					r.ID, *r.Start, *r.End, r.Line+1, *f.Start, *f.End, f.Line))
			}
		}
	}
	if len(facts) != 0 {
		problems = append(problems, fmt.Errorf("span dump has extra sections"))
	}
	return errors.Join(problems...)
}

// checkAmbiguous requires an anchored ambiguous entry to have the dumper's
// span once the listed correction is applied. r is the record before
// correction, so its span is the text anchor. An entry whose dumper span is
// the anchor must not be listed. Otherwise the message carries the line that
// ambiguous_spans.jsonl needs; dumper_text and dumper_line appear only when
// the dumper's entry differs in more than the span.
func checkAmbiguous(commit string, r reference.Record, f fact) error {
	if r.Start == nil || r.End == nil || f.Start == nil || f.End == nil {
		return nil
	}
	if *f.Start == *r.Start && *f.End == *r.End {
		if reference.HasSpanCorrection(commit, r.ID) {
			return fmt.Errorf("ambiguous span is listed but the dumper has the text anchor, remove it: %s", r.ID)
		}
		return nil
	}
	corrected := []reference.Record{r}
	reference.ApplySpanCorrections(commit, corrected)
	if c := corrected[0]; *f.Start == *c.Start && *f.End == *c.End {
		return nil
	}
	line := struct {
		ID         string `json:"id"`
		Text       string `json:"text"`
		Old        [2]int `json:"old"`
		New        [2]int `json:"new"`
		DumperText string `json:"dumper_text,omitempty"`
		DumperLine int    `json:"dumper_line,omitempty"`
	}{ID: r.ID, Text: r.Text, Old: [2]int{*r.Start, *r.End}, New: [2]int{*f.Start, *f.End}}
	if text := tier1Paths.Replace(nodeLines.ReplaceAllString(f.Text, "")); text != r.Text {
		line.DumperText = text
	}
	if f.Line != r.Line+1 {
		line.DumperLine = f.Line
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(line); err != nil {
		return err
	}
	return fmt.Errorf("ambiguous span differs: %s", strings.TrimSpace(b.String()))
}

func checkNesting(entries []fact) error {
	spans := make([]reference.Span, 0, len(entries))
	for _, f := range entries {
		if f.Start != nil {
			spans = append(spans, reference.Span{Start: *f.Start, End: *f.End})
		}
	}
	sort.Slice(spans, func(i, j int) bool {
		if spans[i].Start == spans[j].Start {
			return spans[i].End > spans[j].End
		}
		return spans[i].Start < spans[j].Start
	})
	var stack []reference.Span
	for _, s := range spans {
		for len(stack) > 0 && s.Start >= stack[len(stack)-1].End {
			stack = stack[:len(stack)-1]
		}
		if len(stack) > 0 && s.End > stack[len(stack)-1].End {
			return fmt.Errorf("%s: crossing spans %+v and %+v", entries[0].File, stack[len(stack)-1], s)
		}
		stack = append(stack, s)
	}
	return nil
}
