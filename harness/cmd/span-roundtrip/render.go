package main

import (
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/ericsssan/ts-conformance/harness/internal/testcase"
)

const crlf = "\r\n"

// These are the pinned writer's formatting rules. The reference bytes are
// never passed through them.
var (
	codeLines = regexp.MustCompile("[\r\u2028\u2029]|\r?\n")
	ecmaLines = regexp.MustCompile("\r\n|[\r\n\u2028\u2029]")
	nodeLines = regexp.MustCompile("\r?\n")
	bracket   = regexp.MustCompile(`^\s*[{|}]\s*$`)
	prefixes  = strings.NewReplacer(
		"/.ts/", "", "/.lib/", "", "/.src/", "", "bundled:///libs/", "",
		"file:///./ts/", "file:///", "file:///./lib/", "file:///", "file:///./src/", "file:///",
	)
)

type fact struct {
	Test, File string
	Section    bool
	Start, End *int
	Line       int
	Kind, Text string
	Type       string
}

func render(header, test string, units []testcase.Unit, dump io.Reader, keep func(fact)) (string, error) {
	sources := make(map[string]string, len(units))
	for _, unit := range units {
		sources[unit.Path] = unit.Content
	}
	var result, section strings.Builder
	var file, source string
	var lines []string
	var lineBreaks [][]int
	last := -1
	blankBefore := func(index int) bool {
		return !bracket.MatchString(lines[index]) && strings.TrimSpace(lines[index]) != ""
	}
	finish := func() {
		if file == "" {
			return
		}
		if last+1 < len(lines) {
			if blankBefore(last + 1) {
				section.WriteString(crlf)
			}
			section.WriteString(strings.Join(lines[last+1:], crlf))
		}
		section.WriteString(crlf)
		result.WriteString(prefixes.Replace(section.String()))
		section.Reset()
	}
	dec := json.NewDecoder(dump)
	dec.DisallowUnknownFields()
	for {
		var f fact
		if err := dec.Decode(&f); err == io.EOF {
			break
		} else if err != nil {
			return "", err
		}
		if f.Test != test || f.File == "" {
			return "", fmt.Errorf("unexpected span identity %q %q", f.Test, f.File)
		}
		keep(f)
		if f.Section {
			finish()
			var ok bool
			file = f.File
			source, ok = sources[file]
			if !ok {
				return "", fmt.Errorf("unknown section %q", file)
			}
			delete(sources, file)
			lines = codeLines.Split(source, -1)
			lineBreaks = ecmaLines.FindAllStringIndex(source, -1)
			last = -1
			fmt.Fprintf(&section, "=== %s ===\r\n", file)
			continue
		}
		if f.File != file || f.Kind == "" {
			return "", fmt.Errorf("invalid entry in %q", f.File)
		}
		line := f.Line - 1
		if line < 0 || line >= len(lines) || line < last {
			return "", fmt.Errorf("invalid line %d in %s", f.Line, f.File)
		}
		// The baseline includes empty parser recovery entries. They carry
		// only a line and are never exposed as zero-length spans.
		if f.Start != nil || f.End != nil || f.Text != "" {
			if f.Start == nil || f.End == nil {
				return "", fmt.Errorf("missing span in %s:%d", f.File, f.Line)
			}
			start, end := *f.Start, *f.End
			if start < 0 || end <= start || end > len(source) ||
				!utf8.RuneStart(source[start]) || end < len(source) && !utf8.RuneStart(source[end]) ||
				source[start:end] != f.Text {
				return "", fmt.Errorf("invalid span %s:%d..%d", f.File, start, end)
			}
			sourceLine := sort.Search(len(lineBreaks), func(i int) bool {
				return lineBreaks[i][1] > start
			})
			if line != sourceLine {
				return "", fmt.Errorf("invalid span line %d in %s", f.Line, f.File)
			}
		}
		if line != last {
			if last != -1 && blankBefore(last+1) {
				section.WriteString(crlf)
			}
			section.WriteString(strings.Join(lines[last+1:line+1], crlf))
			section.WriteString(crlf)
			last = line
		}
		fmt.Fprintf(&section, ">%s : %s\r\n", nodeLines.ReplaceAllString(f.Text, ""), f.Type)
	}
	finish()
	if result.Len() == 0 {
		return "", fmt.Errorf("empty span dump")
	}
	return "//// [" + header + "] ////\r\n\r\n" + result.String(), nil
}
