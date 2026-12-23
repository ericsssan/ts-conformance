package main

import (
	"errors"
	"fmt"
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
		reference.ApplySpanCorrections(commit, records)
		if len(records) != len(entries) {
			problems = append(problems, fmt.Errorf("%s: Tier 1 has %d entries, dumper has %d", section.Name, len(records), len(entries)))
			continue
		}
		for i, r := range records {
			if r.Has(reference.FlagAmbiguousAnchor) || r.Has(reference.FlagAmbiguousSplit) {
				c.ambiguous++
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
