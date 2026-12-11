// Package testcase splits a TypeScript compiler test case into its files the
// way tsgo's test runner does (tsc/internal/testrunner/test_case_parser.go at
// the pin): `// @name: value` lines are directives and are removed, `//
// @filename:` starts a new file, lines are joined with "\n" and leading blank
// lines of each file are dropped.
//
// This slice uses it only to give the anchoring step the exact file text the
// walker saw. Option variants and lib files come in a later slice.
package testcase

import (
	"encoding/binary"
	"path"
	"regexp"
	"strings"
	"unicode/utf16"
)

var (
	lineDelimiter = regexp.MustCompile("\r?\n")
	optionRe      = regexp.MustCompile(`^\/{2}\s*@(\w+)\s*:\s*([^\r\n]*)`)
	linkRe        = regexp.MustCompile(`^\/{2}\s*@link\s*:\s*([^\r\n]*)\s*->\s*([^\r\n]*)`)
	pathReplacer  = strings.NewReplacer("/.ts/", "", "/.lib/", "", "/.src/", "")
)

// SrcFolder is the directory tsgo's runner roots relative test file names in.
const SrcFolder = "/.src"

type Unit struct {
	// Name as written in the test (or the test's base name).
	Name string
	// Path is the absolute virtual path the runner gives the file.
	Path string
	// BaselineName is how the file is named in `=== name ===` headers.
	BaselineName string
	Content      string
}

type Test struct {
	Units   []Unit
	Options map[string]string // lower-cased names, raw values
}

// Split parses the text of a test case file named fileName.
func Split(code, fileName string) Test {
	var units []Unit
	opts := map[string]string{}
	var cur strings.Builder
	curName := ""
	cwd := ""
	for _, line := range lineDelimiter.Split(code, -1) {
		if linkRe.MatchString(line) {
			continue
		}
		if m := optionRe.FindStringSubmatch(line); m != nil {
			name := strings.ToLower(m[1])
			val := strings.TrimSpace(m[2])
			if name == "currentdirectory" {
				cwd = val
			}
			if name != "filename" {
				if !(name == "symlink" && curName != "") {
					opts[name] = val
				}
				continue
			}
			if curName != "" {
				units = append(units, Unit{Name: curName, Content: cur.String()})
			}
			cur.Reset()
			curName = val
			continue
		}
		if cur.Len() != 0 {
			cur.WriteByte('\n')
		}
		cur.WriteString(line)
	}
	if len(units) == 0 && curName == "" {
		curName = path.Base(fileName)
	}
	units = append(units, Unit{Name: curName, Content: cur.String()})

	dir := SrcFolder
	if cwd != "" {
		dir = absolute(cwd, SrcFolder)
	}
	for i := range units {
		units[i].Path = absolute(units[i].Name, dir)
		units[i].BaselineName = pathReplacer.Replace(units[i].Path)
	}
	return Test{Units: units, Options: opts}
}

func absolute(name, dir string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	if !strings.HasPrefix(name, "/") {
		name = dir + "/" + name
	}
	return path.Clean(name)
}

// Decode turns the bytes of a test file into text as tsgo's VFS does
// (tsc/internal/vfs/internal/internal.go at the pin): a UTF-16 byte order
// mark selects UTF-16 decoding, and a UTF-8 byte order mark is dropped.
func Decode(b []byte) string {
	if len(b) >= 2 && (b[0] == 0xFF && b[1] == 0xFE || b[0] == 0xFE && b[1] == 0xFF) {
		var order binary.ByteOrder = binary.LittleEndian
		if b[0] == 0xFE {
			order = binary.BigEndian
		}
		b = b[2:]
		u := make([]uint16, len(b)/2)
		for i := range u {
			u[i] = order.Uint16(b[2*i:])
		}
		return string(utf16.Decode(u))
	}
	if len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF {
		b = b[3:]
	}
	return string(b)
}
