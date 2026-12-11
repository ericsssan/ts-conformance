// Package score computes the metrics of DESIGN.md 4.1.
package score

import (
	"encoding/json"
	"fmt"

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
	NoErrorTests      Counts `json:"no_error_tests"`
	NormaliserVersion string `json:"normaliser_version"`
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

// Add scores one reference entry against the checker's answer (nil when the
// checker declined). Unanchored entries are never sent to a checker and count
// as declined whatever answer is passed.
func (s *Scorer) Add(ref *reference.Record, answer *string) {
	if ref.Has(reference.FlagUnanchored) {
		answer = nil
	}
	var cov, exact, norm, trivial bool
	if answer != nil {
		cov = true
		exact = *answer == ref.Type
		norm = exact || s.norm(*answer) == s.norm(ref.Type)
		trivial = norm && (ref.Type == "any" || ref.Type == "unknown" || ref.Type == "never")
	}
	add := func(c *Counts) {
		c.N++
		if cov {
			c.Covered++
		}
		if exact {
			c.Exact++
		}
		if norm {
			c.Normalised++
		}
		if trivial {
			c.TrivialMatches++
		}
	}
	add(&s.S.All)
	if !ref.Has(reference.FlagAmbiguousSplit) && !ref.Has(reference.FlagAmbiguousAnchor) && !ref.Has(reference.FlagUnanchored) {
		add(&s.S.Unambiguous)
	}
	if !ref.Has(reference.FlagInErrorTest) {
		add(&s.S.NoErrorTests)
	}
}

// Pct formats n/d as a percentage with two decimals, "n/a" when d is 0.
func Pct(n, d int) string {
	if d == 0 {
		return "n/a"
	}
	return fmt.Sprintf("%.2f%%", 100*float64(n)/float64(d))
}
