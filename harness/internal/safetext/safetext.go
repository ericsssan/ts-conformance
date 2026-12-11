// Package safetext makes adapter output safe to print or log (issue #13).
// Adapter stderr, reasons and details are third-party bytes: they can hold
// ANSI escapes, invalid UTF-8 or GitHub workflow commands (`::set-output`,
// `::add-mask::`, `::stop-commands::`). Everything the harness prints from an
// adapter goes through Lines or Quote first, which turns each line into a Go
// quoted string: printable ASCII only, so no escape sequence or line that
// starts with `::` ever reaches a terminal or a CI log.
package safetext

import (
	"bytes"
	"strconv"
)

// Quote returns s as one quoted ASCII line.
func Quote(s string) string { return strconv.QuoteToASCII(s) }

// Lines splits b at '\n' and quotes each line. A trailing newline adds no
// empty line. At most max lines are returned (max <= 0: no limit); if lines
// were dropped the last element says how many.
func Lines(b []byte, max int) []string {
	b = bytes.TrimSuffix(b, []byte("\n"))
	if len(b) == 0 {
		return nil
	}
	parts := bytes.Split(b, []byte("\n"))
	var out []string
	for i, p := range parts {
		if max > 0 && i == max {
			out = append(out, "["+strconv.Itoa(len(parts)-max)+" more lines]")
			break
		}
		out = append(out, strconv.QuoteToASCII(string(p)))
	}
	return out
}
