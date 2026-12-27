package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/ericsssan/ts-conformance/harness/internal/safetext"
)

// publishable refuses a run summary whose numbers must not be published. It
// fails closed: the summary has to say it ran in a container with an image
// pinned by digest and passed the harness self-check (checkSummary also
// refuses one that leaves out a flag whose zero value would pass).
func publishable(s *RunSummary) error {
	var why []string
	if s.DebugOnly {
		why = append(why, "marked debug_only")
	}
	if s.ImagePin != "digest" {
		why = append(why, "image_pin is not \"digest\"")
	}
	if s.Sandbox != "docker" && s.Sandbox != "podman" {
		why = append(why, "not run in a container")
	}
	if s.Partial {
		why = append(why, "partial")
	}
	if s.Aborted != "" {
		why = append(why, "aborted")
	}
	if !s.SelfCheckPassed {
		why = append(why, "the harness self-check did not pass")
	}
	if why != nil {
		return errors.New("not publishable: " + strings.Join(why, ", "))
	}
	return nil
}

// cmdPublishCheck fails unless every summary.json given may be published.
// Whatever publishes results runs it first.
func cmdPublishCheck(args []string) error {
	if len(args) == 0 {
		return errors.New("publish-check: give one or more summary.json files")
	}
	for _, p := range args {
		if err := checkSummary(p); err != nil {
			return fmt.Errorf("%s: %w", safetext.Quote(p), err)
		}
	}
	return nil
}

func checkSummary(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	// The top-level fields are checked strictly; the metrics, which carry
	// computed values RunSummary does not read back, are not looked at.
	var s struct {
		RunSummary
		Summary json.RawMessage `json:"summary"`
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return fmt.Errorf("not publishable: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("not publishable: data after the summary")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(b, &fields); err != nil {
		return fmt.Errorf("not publishable: %w", err)
	}
	for _, k := range []string{"debug_only", "partial", "aborted"} {
		if v, ok := fields[k]; !ok || string(v) == "null" {
			return fmt.Errorf("not publishable: no %s field", k)
		}
	}
	return publishable(&s.RunSummary)
}
