// Package testcase splits a TypeScript compiler test case into its files the
// way tsgo's test runner does (tsc/internal/testrunner/test_case_parser.go at
// the pin): `// @name: value` lines are directives and are removed, `//
// @filename:` starts a new file, lines are joined with "\n" and leading blank
// lines of each file are dropped.
//
// It also gives each baseline variant its compiler options: the test's
// `// @option` settings, with the options named in the variant
// (`foo(strict=true,target=es2015)`) set to the variant's values, which is
// how the runner's GetFileBasedTestConfigurations builds a configuration.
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
	// Symlinks maps each `// @symlink:` link to the file it follows.
	Symlinks map[string]string
	// CurrentDirectory is the absolute directory relative names are
	// rooted in (SrcFolder unless `// @currentDirectory` says otherwise).
	CurrentDirectory string
	// InvalidPath is set when a file, symlink or directory name has a
	// `..` segment, a NUL byte or a backslash (DESIGN.md 3.2); the test is
	// then not sent to any adapter.
	InvalidPath string
}

// Split parses the text of a test case file named fileName.
func Split(code, fileName string) Test {
	var units []Unit
	opts := map[string]string{}
	links := map[string]string{}
	invalid := ""
	check := func(name string) {
		if invalid == "" && BadPath(name) {
			invalid = name
		}
	}
	var cur strings.Builder
	curName := ""
	cwd := ""
	for _, line := range lineDelimiter.Split(code, -1) {
		if m := linkRe.FindStringSubmatch(line); m != nil {
			// `// @link: target -> link`, as the runner's
			// parseSymlinkFromTest.
			target, link := strings.TrimSpace(m[1]), strings.TrimSpace(m[2])
			check(target)
			check(link)
			links[link] = target
			continue
		}
		if m := optionRe.FindStringSubmatch(line); m != nil {
			name := strings.ToLower(m[1])
			val := strings.TrimSpace(m[2])
			if name == "currentdirectory" {
				cwd = val
			}
			if name != "filename" {
				if name == "symlink" && curName != "" {
					for _, l := range strings.Split(val, ",") {
						if l = strings.TrimSpace(l); l != "" {
							check(l)
							links[l] = curName
						}
					}
				} else {
					opts[name] = val
				}
				continue
			}
			if curName != "" {
				units = append(units, Unit{Name: curName, Content: cur.String()})
			}
			cur.Reset()
			curName = val
			check(val)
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
		check(cwd)
		dir = absolute(cwd, SrcFolder)
	}
	for i := range units {
		units[i].Path = absolute(units[i].Name, dir)
		units[i].BaselineName = pathReplacer.Replace(units[i].Path)
	}
	abs := map[string]string{}
	for l, target := range links {
		abs[absolute(l, dir)] = absolute(target, dir)
	}
	return Test{Units: units, Options: opts, Symlinks: abs, CurrentDirectory: dir, InvalidPath: invalid}
}

// BadPath reports a name the harness refuses as a virtual path: one with a
// NUL byte, a backslash or a `..` segment.
func BadPath(name string) bool {
	if strings.ContainsAny(name, "\x00\\") {
		return true
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

var settingRe = regexp.MustCompile(`(?m)^\/{2}\s*@(\w+)\s*:\s*([^\r\n]*)`)

// Settings returns every `// @name: value` of a test case, as the runner's
// extractCompilerSettings does: names lower-cased, values trimmed and one
// trailing `;` dropped, later lines winning.
func Settings(code string) map[string]string {
	opts := map[string]string{}
	for _, m := range settingRe.FindAllStringSubmatch(code, -1) {
		opts[strings.ToLower(m[1])] = strings.TrimSuffix(strings.TrimSpace(m[2]), ";")
	}
	return opts
}

// notOptions are directives that describe files, not compiler or harness
// options; they are not sent in a request's options.
var notOptions = map[string]bool{"filename": true, "symlink": true, "link": true}

// VariantOptions returns the options of one variant. variant is the
// baseline name without extension (`foo` or `foo(strict=true)`). Each
// option named in the variant must be set in the test, and its value must
// be one the test lists (or the test must use `*`); otherwise ok is false.
func VariantOptions(settings map[string]string, variant string) (opts map[string]string, ok bool) {
	opts = map[string]string{}
	for k, v := range settings {
		if !notOptions[k] {
			opts[k] = v
		}
	}
	desc := variantDescription(variant, settings)
	if desc == nil {
		return opts, true
	}
	for _, kv := range desc {
		k, v := kv[0], kv[1]
		listed := false
		for _, e := range strings.Split(settings[k], ",") {
			e = strings.ToLower(strings.TrimSpace(e))
			if e == v || e == "*" {
				listed = true
			}
		}
		if !listed {
			return opts, false
		}
		opts[k] = v
	}
	return opts, true
}

// variantDescription parses the `(k=v,...)` suffix of a variant name. It
// returns nil when the name has no suffix or the suffix names an option the
// test does not set (then the parentheses are part of the test's name).
func variantDescription(variant string, settings map[string]string) [][2]string {
	if !strings.HasSuffix(variant, ")") {
		return nil
	}
	i := strings.LastIndex(variant, "(")
	if i < 0 {
		return nil
	}
	var out [][2]string
	for _, part := range strings.Split(variant[i+1:len(variant)-1], ",") {
		k, v, ok := strings.Cut(part, "=")
		if _, set := settings[k]; !ok || !set {
			return nil
		}
		out = append(out, [2]string{k, v})
	}
	return out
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
