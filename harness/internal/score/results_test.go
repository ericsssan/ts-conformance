package score

import (
	"testing"

	"github.com/ericsssan/ts-conformance/harness/internal/reference"
)

func TestApplyResults(t *testing.T) {
	q := []string{"a", "b", "c"}
	ans, st, err := ApplyResults(q, []Result{{ID: "a", Type: str("number")}, {ID: "b", Reason: "unsupported"}})
	if err != nil || st != StatusOK || *ans["a"].Type != "number" || ans["b"].Type != nil || ans["b"].Reason != "unsupported" ||
		ans["c"].Type != nil || ans["c"].Reason != ReasonMissing {
		t.Errorf("%v %v %+v", st, err, ans)
	}
	for name, r := range map[string][]Result{
		"repeat":      {{ID: "a", Type: str("x")}, {ID: "a", Type: str("x")}},
		"not queried": {{ID: "a", Type: str("x")}, {ID: "z", Type: str("x")}},
	} {
		ans, st, err := ApplyResults(q, r)
		if err == nil || st != StatusProtocolError || len(ans) != 3 || ans["a"].Type != nil {
			t.Errorf("%s: %v %v %+v", name, st, err, ans)
		}
	}
}

func TestConstantAny(t *testing.T) {
	s := New(func(s string) string { return s }, "t")
	for _, r := range []reference.Record{{Type: "any"}, {Type: "number"}, {Type: "any", Flags: []string{reference.FlagUnanchored}}} {
		s.Add(&r, ConstantAny(r.ID))
	}
	a := s.S.All
	if a.N != 3 || a.Covered != 2 || a.Exact != 1 || a.TrivialMatches != 1 {
		t.Errorf("%+v", a)
	}
	if p, ok := (Counts{}).Precision(); ok || p != 0 {
		t.Error("precision defined at zero coverage")
	}
}
