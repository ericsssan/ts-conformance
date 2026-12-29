package score

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ericsssan/ts-conformance/harness/internal/normalise"
	"github.com/ericsssan/ts-conformance/harness/internal/reference"
)

func str(s string) *string { return &s }

func TestScorer(t *testing.T) {
	s := New(func(x string) string { return strings.ReplaceAll(x, " ", "") }, "test")
	recs := []reference.Record{
		{Type: "A | B"},
		{Type: "A|B"},
		{Type: "any", Flags: []string{reference.FlagInErrorTest}},
		{Type: "C", Flags: []string{reference.FlagAmbiguousAnchor}},
		{Type: "D", Flags: []string{reference.FlagUnanchored}},
		{Type: "E"},
	}
	answers := []*string{str("A | B"), str("A | B"), str("any"), str("X"), str("D"), nil}
	for i := range recs {
		s.Add(&recs[i], answers[i])
	}
	a := s.S.All
	if a.N != 6 || a.Covered != 4 || a.Exact != 2 || a.Normalised != 3 || a.TrivialMatches != 1 || a.Wrong() != 1 || a.Declined() != 2 {
		t.Errorf("all %+v", a)
	}
	if u := s.S.Unambiguous; u.N != 4 || u.Covered != 3 || u.Normalised != 3 {
		t.Errorf("unambiguous %+v", u)
	}
	if e := s.S.NoErrorTests; e.N != 5 || e.Exact != 1 {
		t.Errorf("no error tests %+v", e)
	}
}

func TestNormaliserImpact(t *testing.T) {
	for _, tc := range []struct {
		name, ref string
		answer    *string
		flags     []string
		outcome   Outcome
		want      NormaliserImpact
	}{
		{name: "whitespace", ref: "A | B", answer: str(" A|B "), outcome: Normalised, want: NormaliserImpact{Whitespace: 1}},
		{name: "fallback whitespace", ref: "A @ B", answer: str("A  @ B"), outcome: Normalised, want: NormaliserImpact{Whitespace: 1}},
		{name: "union and whitespace", ref: "A | B", answer: str(" B|A "), outcome: Normalised, want: NormaliserImpact{MemberOrder: 1}},
		{name: "intersection", ref: "A & B", answer: str("B & A"), outcome: Normalised, want: NormaliserImpact{MemberOrder: 1}},
		{name: "leading operator", ref: "A", answer: str("| A"), outcome: Normalised, want: NormaliserImpact{MemberOrder: 1}},
		{name: "object separators", ref: "{ a: A; b: B; }", answer: str("{ a: A, b: B; }"), outcome: Normalised, want: NormaliserImpact{Separators: 1}},
		{name: "trailing mapped separator", ref: "{ [K in A]: B; }", answer: str("{ [K in A]: B }"), outcome: Normalised, want: NormaliserImpact{Separators: 1}},
		{name: "trailing tuple comma", ref: "[A]", answer: str("[A,]"), outcome: Normalised, want: NormaliserImpact{Separators: 1}},
		{name: "trailing parameter comma", ref: "(x: A) => B", answer: str("(x: A,) => B"), outcome: Normalised, want: NormaliserImpact{Separators: 1}},
		{name: "combined in template", ref: "`x${{ a: A | B; }}`", answer: str("`x${{a:B|A}}`"), outcome: Normalised, want: NormaliserImpact{Separators: 1}},
		{name: "exact", ref: "A | B", answer: str("A | B"), outcome: Exact},
		{name: "wrong literal", ref: `"a  b"`, answer: str(`"a b"`), outcome: Wrong},
		{name: "overload order", ref: "(() => A) & (() => B)", answer: str("(() => B) & (() => A)"), outcome: Wrong},
		{name: "declined", ref: "A", outcome: Declined},
		{name: "unanchored", ref: "A", answer: str(" A"), flags: []string{reference.FlagUnanchored}, outcome: Declined},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ref := &reference.Record{Type: tc.ref, File: "test.ts", Flags: tc.flags}
			plain := New(normalise.Normalise, normalise.Version)
			tracked := NewWithNormaliserImpact()
			for _, s := range []*Scorer{plain, tracked} {
				s.S.ByLanguage = &LanguageCounts{}
				s.S.BySuite = map[string]Counts{"compiler": {}}
				if got := s.AddInSuite(ref, tc.answer, "compiler"); got != tc.outcome {
					t.Errorf("outcome = %s, want %s", got, tc.outcome)
				}
			}
			if got := *tracked.S.NormaliserImpact; got != tc.want {
				t.Errorf("impact = %+v, want %+v", got, tc.want)
			}
			tracked.S.NormaliserImpact = nil
			without, _ := json.Marshal(plain.S)
			with, _ := json.Marshal(tracked.S)
			if string(without) != string(with) {
				t.Errorf("tracking changed the score\n%s\n%s", without, with)
			}
		})
	}
}

func TestPrecisionNA(t *testing.T) {
	var c Counts
	c.N = 3
	if _, ok := c.Precision(); ok {
		t.Error("precision defined at zero coverage")
	}
	b, _ := json.Marshal(c)
	if !strings.Contains(string(b), `"precision":null`) || !strings.Contains(string(b), `"declined":3`) {
		t.Errorf("json %s", b)
	}
	if Pct(1, 0) != "n/a" || Pct(1, 4) != "25.00%" {
		t.Error("Pct")
	}
	if Pct(999999, 1000000) != "99.99%" || Pct(1000000, 1000000) != "100.00%" {
		t.Error("Pct rounds to 100% without every entry")
	}
}

func selfScore(recs []reference.Record) Summary {
	s := New(func(x string) string { return x }, "test")
	for i := range recs {
		a := recs[i].Type
		s.Add(&recs[i], &a)
	}
	return s.S
}

func TestSelfCheckNothingChecked(t *testing.T) {
	var recs []reference.Record
	for i := 0; i < 5; i++ {
		recs = append(recs, reference.Record{Type: "T", Flags: []string{reference.FlagUnanchored}})
	}
	if f := SelfCheckFailures(selfScore(recs), 5); len(f) == 0 {
		t.Error("5 unanchored records passed")
	}
	if f := SelfCheckFailures(selfScore(nil), 0); len(f) == 0 {
		t.Error("empty summary passed")
	}
}

func TestSelfCheckPass(t *testing.T) {
	recs := []reference.Record{{Type: "A"}, {Type: "B", Flags: []string{reference.FlagUnanchored}}}
	if f := SelfCheckFailures(selfScore(recs), 1); len(f) != 0 {
		t.Errorf("failures %v", f)
	}
	// A wrong unanchored count is caught.
	if f := SelfCheckFailures(selfScore(recs), 0); len(f) == 0 {
		t.Error("miscounted unanchored passed")
	}
	// A wrong answer is caught.
	s := New(func(x string) string { return x }, "test")
	x := "X"
	s.Add(&recs[0], &x)
	if f := SelfCheckFailures(s.S, 0); len(f) == 0 {
		t.Error("wrong answer passed")
	}
}
