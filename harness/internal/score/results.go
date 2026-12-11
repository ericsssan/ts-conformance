package score

import "fmt"

// Test statuses (DESIGN.md 3.2). The first four come from adapters, the
// rest from the harness.
const (
	StatusOK                 = "ok"
	StatusCrash              = "crash"
	StatusParseError         = "parse-error"
	StatusUnsupportedOptions = "unsupported-options"
	StatusTimeout            = "timeout"
	StatusOOM                = "oom"
	StatusOutputLimit        = "output-limit"
	StatusDiskLimit          = "disk-limit"
	StatusProtocolError      = "protocol-error"
	StatusInvalidPath        = "invalid-path"
)

// ReasonMissing is the reason given to a queried id the reply left out.
const ReasonMissing = "missing"

// Result is one entry of an adapter's reply. Type nil means declined.
type Result struct {
	ID     string  `json:"id"`
	Type   *string `json:"type"`
	Reason string  `json:"reason,omitempty"`
}

// Answer is the scored answer to one query.
type Answer struct {
	Type   *string
	Reason string
}

// ApplyResults matches a reply's results to the ids queried for one test
// (DESIGN.md 3.2, result ids). An id queried but missing from the reply is
// declined with reason "missing". A reply that repeats an id, or has an id
// not queried for this test, is a protocol error: every query is then
// unanswered and the status is protocol-error, with err saying why.
func ApplyResults(queried []string, results []Result) (answers map[string]Answer, status string, err error) {
	answers = make(map[string]Answer, len(queried))
	for _, id := range queried {
		answers[id] = Answer{Reason: ReasonMissing}
	}
	seen := make(map[string]bool, len(results))
	for _, r := range results {
		if _, ok := answers[r.ID]; !ok {
			err = fmt.Errorf("result for id %q, which was not queried", r.ID)
		} else if seen[r.ID] {
			err = fmt.Errorf("id %q answered twice", r.ID)
		}
		if err != nil {
			for _, id := range queried {
				answers[id] = Answer{Reason: StatusProtocolError}
			}
			return answers, StatusProtocolError, err
		}
		seen[r.ID] = true
		answers[r.ID] = Answer{Type: r.Type, Reason: r.Reason}
	}
	return answers, StatusOK, nil
}

// ConstantAny is the built-in reference row that answers `any` to every
// query (DESIGN.md 4.4): the score a checker gets for free by never giving
// up.
func ConstantAny(string) *string {
	s := "any"
	return &s
}
