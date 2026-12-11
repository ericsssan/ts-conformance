package reference

import (
	"bytes"
	"strings"
	"unicode"
	"unicode/utf8"
)

const ls, ps = "\u2028", "\u2029"

// Source is one test file prepared for anchoring.
type Source struct {
	Text       string
	lineStarts []int // byte offset of each ECMAScript line
	// compact is Text with "\r\n" and "\n" removed, as the walker removes
	// them from node text. A lone "\r", U+2028 and U+2029 stay: removing
	// them too leaves 16 more entries unanchored at the pin.
	compact []byte
	orig    []int // orig[i] is the byte offset in Text of compact[i]
	cstart  []int // cstart[l] is the index in compact of the first byte at or after lineStarts[l]
}

// NewSource indexes text. Lines are split as the baseline writer splits them:
// at "\r\n", "\n", "\r", U+2028 and U+2029.
func NewSource(text string) *Source {
	s := &Source{Text: text, lineStarts: []int{0}}
	for i := 0; i < len(text); {
		switch {
		case text[i] == '\r' && i+1 < len(text) && text[i+1] == '\n':
			i += 2
			s.lineStarts = append(s.lineStarts, i)
		case text[i] == '\r' || text[i] == '\n':
			i++
			s.lineStarts = append(s.lineStarts, i)
		case strings.HasPrefix(text[i:], ls) || strings.HasPrefix(text[i:], ps):
			i += 3
			s.lineStarts = append(s.lineStarts, i)
		default:
			i++
		}
	}
	s.compact = make([]byte, 0, len(text))
	s.orig = make([]int, 0, len(text))
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' || (text[i] == '\r' && i+1 < len(text) && text[i+1] == '\n') {
			continue
		}
		s.compact = append(s.compact, text[i])
		s.orig = append(s.orig, i)
	}
	s.cstart = make([]int, len(s.lineStarts)+1)
	j := 0
	for l, off := range s.lineStarts {
		for j < len(s.orig) && s.orig[j] < off {
			j++
		}
		s.cstart[l] = j
	}
	s.cstart[len(s.lineStarts)] = len(s.compact)
	return s
}

// Lines returns the ECMAScript lines of the file without terminators.
func (s *Source) Lines() []string {
	out := make([]string, len(s.lineStarts))
	for l, start := range s.lineStarts {
		end := len(s.Text)
		if l+1 < len(s.lineStarts) {
			end = s.lineStarts[l+1]
		}
		line := s.Text[start:end]
		switch {
		case strings.HasSuffix(line, "\r\n"):
			line = line[:len(line)-2]
		case strings.HasSuffix(line, ls), strings.HasSuffix(line, ps):
			line = line[:len(line)-3]
		case strings.HasSuffix(line, "\n"), strings.HasSuffix(line, "\r"):
			line = line[:len(line)-1]
		}
		out[l] = line
	}
	return out
}

// Span is a byte range in Source.Text.
type Span struct{ Start, End int }

// Candidates lists every span whose text, with line breaks removed, equals
// text, that starts on the given line and begins and ends on a token
// boundary (DESIGN.md 2.2 steps 1 and 2). Spans are in source order.
func (s *Source) Candidates(line int, text string) []Span {
	if line < 0 || line >= len(s.lineStarts) || text == "" {
		return nil
	}
	lineEnd := len(s.Text)
	if line+1 < len(s.lineStarts) {
		lineEnd = s.lineStarts[line+1]
	}
	first, _ := utf8.DecodeRuneInString(text)
	last, _ := utf8.DecodeLastRuneInString(text)
	tb := []byte(text)
	var out []Span
	for i := s.cstart[line]; i < len(s.compact) && s.orig[i] < lineEnd; i++ {
		if !bytes.HasPrefix(s.compact[i:], tb) {
			continue
		}
		start := s.orig[i]
		end := s.orig[i+len(text)-1] + 1
		if isIdentPart(first) {
			if r, _ := utf8.DecodeLastRuneInString(s.Text[:start]); start > 0 && isIdentPart(r) {
				continue
			}
		}
		if isIdentPart(last) {
			if r, _ := utf8.DecodeRuneInString(s.Text[end:]); end < len(s.Text) && isIdentPart(r) {
				continue
			}
		}
		out = append(out, Span{start, end})
	}
	return out
}

// HasCandidate reports whether text matches at some column of line.
func (s *Source) HasCandidate(line int, text string) bool {
	return len(s.Candidates(line, text)) > 0
}

// isIdentPart reports whether r can continue an identifier or a number.
func isIdentPart(r rune) bool {
	return r == '_' || r == '$' || r == '‌' || r == '‍' ||
		('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z') || ('0' <= r && r <= '9') ||
		(r >= utf8.RuneSelf && r != utf8.RuneError && (unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Mc, r) || unicode.Is(unicode.Nl, r) || unicode.Is(unicode.Pc, r)))
}
