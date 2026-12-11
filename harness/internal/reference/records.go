package reference

import (
	"fmt"
	"strings"
)

// Record flags (DESIGN.md 2.3).
const (
	FlagAmbiguousSplit  = "ambiguous_split"
	FlagAmbiguousAnchor = "ambiguous_anchor"
	FlagUnanchored      = "unanchored"
	FlagInErrorTest     = "in_error_test"
)

// Record is one reference entry, one JSON line of types/<suite>/<variant>.jsonl.
type Record struct {
	ID    string   `json:"id"`
	File  string   `json:"file"`
	Line  int      `json:"line"`
	Start *int     `json:"start,omitempty"`
	End   *int     `json:"end,omitempty"`
	Text  string   `json:"text"`
	Type  string   `json:"type"`
	Flags []string `json:"flags,omitempty"`
}

func (r *Record) Has(flag string) bool {
	for _, f := range r.Flags {
		if f == flag {
			return true
		}
	}
	return false
}

// SplitEntry splits `text : type`. Every ` : ` is tried; a split fits when
// its left side matches the source on the entry's line (see Candidates). The
// longest fitting left side wins; more than one fit is ambiguous. With no fit
// the first ` : ` is used and the entry will not anchor. ok is false when
// raw has no ` : ` at all; text is then raw and typ is empty.
func SplitEntry(src *Source, line int, raw string) (text, typ string, ambiguous, ok bool) {
	fits := 0
	best := -1
	first := -1
	for i := 0; i+3 <= len(raw); i++ {
		if raw[i:i+3] != " : " {
			continue
		}
		if first < 0 {
			first = i
		}
		if src != nil && src.HasCandidate(line, raw[:i]) {
			fits++
			best = i
		}
	}
	if best < 0 {
		best = first
	}
	if best < 0 {
		return raw, "", false, false
	}
	return raw[:best], raw[best+3:], fits > 1, true
}

// FileInput is one section to turn into records.
type FileInput struct {
	Name    string     // section name, used in ids
	Entries []RawEntry // from Align; nil with Err set when alignment failed
	Source  *Source    // nil when the file could not be found
}

// Stats counts what happened to entries.
type Stats struct {
	Entries         int `json:"entries"`
	AmbiguousSplit  int `json:"ambiguous_split"`
	AmbiguousAnchor int `json:"ambiguous_anchor"`
	Unanchored      int `json:"unanchored"`
	InErrorTest     int `json:"in_error_test"`
	// Entries with empty expression text (missing nodes from error
	// recovery). They cannot be anchored and are always unanchored.
	EmptyText int `json:"empty_text"`
}

func (s *Stats) Add(o Stats) {
	s.Entries += o.Entries
	s.AmbiguousSplit += o.AmbiguousSplit
	s.AmbiguousAnchor += o.AmbiguousAnchor
	s.Unanchored += o.Unanchored
	s.InErrorTest += o.InErrorTest
	s.EmptyText += o.EmptyText
}

// BuildRecords anchors the entries of one section (DESIGN.md 2.2 steps 3, 4).
// prefix is `<suite>/<variant>`.
func BuildRecords(prefix string, in FileInput, inErrorTest bool) ([]Record, Stats) {
	recs := make([]Record, len(in.Entries))
	var st Stats
	type key struct {
		line int
		text string
	}
	groups := map[key][]int{}
	var order []key
	for i, e := range in.Entries {
		text, typ, amb, ok := SplitEntry(in.Source, e.Line, e.Raw)
		r := Record{
			ID:   fmt.Sprintf("%s#%s#%d", prefix, in.Name, i),
			File: in.Name,
			Line: e.Line,
			Text: text,
			Type: typ,
		}
		if amb {
			r.Flags = append(r.Flags, FlagAmbiguousSplit)
		}
		if inErrorTest {
			r.Flags = append(r.Flags, FlagInErrorTest)
		}
		if !ok {
			// No type to compare against: never sent, never anchored.
			r.Flags = append(r.Flags, FlagUnanchored)
			recs[i] = r
			continue
		}
		recs[i] = r
		k := key{e.Line, text}
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], i)
	}
	for _, k := range order {
		idx := groups[k]
		var cands []Span
		if in.Source != nil {
			cands = in.Source.Candidates(k.line, k.text)
		}
		for n, i := range idx {
			if n < len(cands) {
				s, e := cands[n].Start, cands[n].End
				recs[i].Start, recs[i].End = &s, &e
				if len(cands) != len(idx) {
					recs[i].Flags = append(recs[i].Flags, FlagAmbiguousAnchor)
				}
			} else {
				recs[i].Flags = append(recs[i].Flags, FlagUnanchored)
			}
		}
	}
	for i := range recs {
		st.Entries++
		if recs[i].Has(FlagAmbiguousSplit) {
			st.AmbiguousSplit++
		}
		if recs[i].Has(FlagAmbiguousAnchor) {
			st.AmbiguousAnchor++
		}
		if recs[i].Has(FlagUnanchored) {
			st.Unanchored++
		}
		if inErrorTest {
			st.InErrorTest++
		}
		if recs[i].Text == "" {
			st.EmptyText++
		}
	}
	return recs, st
}

// VariantName returns the variant part of a baseline file name
// (`foo(target=es2015).types` -> `foo(target=es2015)`).
func VariantName(baselineFile string) string {
	return strings.TrimSuffix(baselineFile, ".types")
}
