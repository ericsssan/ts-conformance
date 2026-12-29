// Package score computes the metrics of DESIGN.md 4.1.
package score

import (
	"encoding/json"
	"fmt"
	"path"
	"strings"

	"github.com/ericsssan/ts-conformance/harness/internal/normalise"
	"github.com/ericsssan/ts-conformance/harness/internal/reference"
)

// Counts is one set of numerators over one denominator.
type Counts struct {
	N          int `json:"n"`
	Covered    int `json:"covered"`
	Exact      int `json:"exact"`
	Normalised int `json:"normalised"`
	// Matches (normalised) where the reference type is any, unknown or never.
	TrivialMatches int `json:"trivial_matches"`
}

func (c Counts) Declined() int { return c.N - c.Covered }
func (c Counts) Wrong() int    { return c.Covered - c.Normalised }

// Precision is normalised / covered; ok is false ("n/a") when coverage is 0.
func (c Counts) Precision() (p float64, ok bool) {
	if c.Covered == 0 {
		return 0, false
	}
	return float64(c.Normalised) / float64(c.Covered), true
}

func (c Counts) MarshalJSON() ([]byte, error) {
	type plain Counts
	out := struct {
		plain
		Declined  int      `json:"declined"`
		Wrong     int      `json:"wrong"`
		Precision *float64 `json:"precision"`
	}{plain: plain(c), Declined: c.Declined(), Wrong: c.Wrong()}
	if p, ok := c.Precision(); ok {
		out.Precision = &p
	}
	return json.Marshal(out)
}

// Summary is a checker's score.
type Summary struct {
	All Counts `json:"all"`
	// Without ambiguous_split, ambiguous_anchor and unanchored entries.
	Unambiguous Counts `json:"unambiguous"`
	// Without entries from tests that have an error baseline.
	NoErrorTests Counts `json:"no_error_tests"`
	// ByLanguage partitions All. Older runs and the reference self-check omit it.
	ByLanguage *LanguageCounts `json:"by_language,omitempty"`
	// BySuite partitions All by the suite of each reference baseline.
	BySuite map[string]Counts `json:"by_suite,omitempty"`
	// NormaliserImpact partitions All.Normalised minus All.Exact.
	NormaliserImpact  *NormaliserImpact `json:"normaliser_impact,omitempty"`
	NormaliserVersion string            `json:"normaliser_version"`
}

// NormaliserImpact counts normalised-only matches by their first matching stage.
type NormaliserImpact struct {
	Whitespace  int `json:"whitespace"`
	MemberOrder int `json:"member_order"`
	Separators  int `json:"separators"`
}

// LanguageCounts groups entries by the suffix of their reference filename.
type LanguageCounts struct {
	TS    Counts `json:"ts"`
	TSX   Counts `json:"tsx"`
	DTS   Counts `json:"d.ts"`
	JS    Counts `json:"js"`
	JSX   Counts `json:"jsx"`
	MTS   Counts `json:"mts"`
	CTS   Counts `json:"cts"`
	Other Counts `json:"other"`
}

func (c *LanguageCounts) forFile(file string) *Counts {
	file = strings.ToLower(file)
	switch path.Ext(file) {
	case ".ts":
		if strings.HasSuffix(file, ".d.ts") {
			return &c.DTS
		}
		return &c.TS
	case ".tsx":
		return &c.TSX
	case ".js":
		return &c.JS
	case ".jsx":
		return &c.JSX
	case ".mts":
		return &c.MTS
	case ".cts":
		return &c.CTS
	default:
		return &c.Other
	}
}

// Normaliser maps a type string to its normal form.
type Normaliser func(string) string

// Scorer accumulates a Summary one entry at a time, so the corpus never has
// to be in memory at once.
type Scorer struct {
	norm Normaliser
	S    Summary
}

func New(norm Normaliser, version string) *Scorer {
	return &Scorer{norm: norm, S: Summary{NormaliserVersion: version}}
}

// NewWithNormaliserImpact scores with the shared normaliser and records its impact.
func NewWithNormaliserImpact() *Scorer {
	s := New(normalise.Normalise, normalise.Version)
	s.S.NormaliserImpact = &NormaliserImpact{}
	return s
}

// Add scores one reference entry against the checker's answer (nil when the
// checker declined). Unanchored entries are never sent to a checker and count
// as declined whatever answer is passed.
func (s *Scorer) Add(ref *reference.Record, answer *string) {
	s.AddInSuite(ref, answer, "")
}

// Outcome is the most specific scoring result for one entry.
type Outcome int

const (
	Declined Outcome = iota
	Wrong
	Normalised
	Exact
)

func (o Outcome) String() string {
	return [...]string{"null", "wrong", "normalised", "exact"}[o]
}

// AddInSuite scores an entry from a named reference suite and updates its
// bucket when the summary tracks suites.
func (s *Scorer) AddInSuite(ref *reference.Record, answer *string, suite string) Outcome {
	outcome := Declined
	if answer != nil && !ref.Has(reference.FlagUnanchored) {
		switch {
		case *answer == ref.Type:
			outcome = Exact
		case s.norm(*answer) == s.norm(ref.Type):
			outcome = Normalised
			if impact := s.S.NormaliserImpact; impact != nil {
				switch normalise.MatchRule(ref.Type, *answer) {
				case normalise.Whitespace:
					impact.Whitespace++
				case normalise.MemberOrder:
					impact.MemberOrder++
				case normalise.Separators:
					impact.Separators++
				}
			}
		default:
			outcome = Wrong
		}
	}
	trivial := outcome >= Normalised && (ref.Type == "any" || ref.Type == "unknown" || ref.Type == "never")
	add := func(c *Counts) {
		c.N++
		if outcome > Declined {
			c.Covered++
		}
		if outcome == Exact {
			c.Exact++
		}
		if outcome >= Normalised {
			c.Normalised++
		}
		if trivial {
			c.TrivialMatches++
		}
	}
	add(&s.S.All)
	if s.S.ByLanguage != nil {
		add(s.S.ByLanguage.forFile(ref.File))
	}
	if suite != "" && s.S.BySuite != nil {
		bucket := s.S.BySuite[suite]
		add(&bucket)
		s.S.BySuite[suite] = bucket
	}
	if !ref.Has(reference.FlagAmbiguousSplit) && !ref.Has(reference.FlagAmbiguousAnchor) && !ref.Has(reference.FlagUnanchored) {
		add(&s.S.Unambiguous)
	}
	if !ref.Has(reference.FlagInErrorTest) {
		add(&s.S.NoErrorTests)
	}
	return outcome
}

// Pct formats n/d as a percentage with two decimals, "n/a" when d is 0.
func Pct(n, d int) string {
	if d == 0 {
		return "n/a"
	}
	s := fmt.Sprintf("%.2f%%", 100*float64(n)/float64(d))
	// Rounding must not claim what only all of them earns.
	if n < d && s == "100.00%" {
		return "99.99%"
	}
	return s
}

// SelfCheckFailures lists why a self-check summary (the reference scored
// against itself) fails; it is empty on a pass. unanchored is the number of
// unanchored entries, which are never sent and so never covered. Every query
// that is sent must be answered and match, exact and normalised, and there
// must be something to check: a summary of only unanchored entries fails.
func SelfCheckFailures(s Summary, unanchored int) []string {
	var f []string
	a := s.All
	anchored := a.N - unanchored
	if unanchored < 0 || anchored <= 0 {
		f = append(f, fmt.Sprintf("no anchored entries (N=%d, unanchored=%d)", a.N, unanchored))
	}
	if s.Unambiguous.N <= 0 {
		f = append(f, "no unambiguous entries")
	}
	if a.Covered != anchored {
		f = append(f, fmt.Sprintf("covered %d != anchored %d", a.Covered, anchored))
	}
	if a.Exact != a.Covered || a.Normalised != a.Covered {
		f = append(f, fmt.Sprintf("exact %d, normalised %d of covered %d", a.Exact, a.Normalised, a.Covered))
	}
	if s.Unambiguous.Exact != s.Unambiguous.N {
		f = append(f, fmt.Sprintf("unambiguous exact %d of %d", s.Unambiguous.Exact, s.Unambiguous.N))
	}
	return f
}
