// Package site renders the results pages (DESIGN.md 6). Every value goes
// through html/template, so what comes from a checker or a summary is text in
// the page and never markup.
package site

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/ericsssan/ts-conformance/harness/internal/score"
)

// CSP is the policy every page sets (DESIGN.md 6).
const CSP = "default-src 'none'; script-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'; style-src 'self'; img-src 'self'"

// Project is this project's repository.
const Project = "https://github.com/ericsssan/ts-conformance"

// Checker is one row: a run that may be published, and what its adapter
// states about the checker.
type Checker struct {
	Name, Repository, Version, Scope string
	// Command is set for a baselines adapter: the run line of its
	// adapter.toml, which holds the tool's own per-test limits.
	Command string
	// Reference marks a row that is not a checker (DESIGN.md 4.4).
	Reference bool
	// NoResult marks a checker that has no run to show. Only Name and Scope
	// are set, and it has a row but no page.
	NoResult bool
	// Sandbox is the container runtime of the run.
	Sandbox              string
	Summary              score.Summary
	Tests, Placeholders  int
	Restarts             int
	Statuses             map[string]int
	Image, ParserVersion string
}

// Input is what the pages are built from.
type Input struct {
	// Commit is the ts-conformance commit the runs were made from.
	Commit string
	// Readme is README.md, whose Disclaimer section starts every page.
	Readme      string
	Tag         string
	TSCommit    string
	TimeoutSecs int64
	MemoryBytes int64
	// ToolMinutes bounds a baselines tool's one run.
	ToolMinutes int64
	Checkers    []Checker
}

//go:embed templates
var files embed.FS

var (
	commitRE = regexp.MustCompile(`^[0-9a-f]{40}$`)
	nameRE   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	linkRE   = regexp.MustCompile(`\[([^\[\]]*)\]\(([^()\s]*)\)`)
)

// httpsURL returns s if it parses as an https URL, else "" (DESIGN.md 6).
func httpsURL(s string) string {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return ""
	}
	return s
}

// part is a run of disclaimer text; URL is set for a link.
type part struct{ Text, URL string }

// disclaimer returns the paragraphs of the README's Disclaimer section. It
// knows plain text and https links only, and refuses other Markdown rather
// than show it wrongly.
func disclaimer(readme string) ([][]part, error) {
	_, s, ok := strings.Cut("\n"+strings.ReplaceAll(readme, "\r\n", "\n"), "\n## Disclaimer\n")
	if !ok {
		return nil, errors.New("site: the README has no Disclaimer section")
	}
	s, _, _ = strings.Cut(s, "\n## ")
	var out [][]part
	for _, p := range strings.Split(s, "\n\n") {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		var parts []part
		last := 0
		for _, m := range linkRE.FindAllStringSubmatchIndex(p, -1) {
			u := httpsURL(p[m[4]:m[5]])
			if u == "" {
				return nil, fmt.Errorf("site: disclaimer link %q is not https", p[m[4]:m[5]])
			}
			parts = append(parts, part{Text: p[last:m[0]]}, part{Text: p[m[2]:m[3]], URL: u})
			last = m[1]
		}
		parts = append(parts, part{Text: p[last:]})
		for _, x := range parts {
			if strings.ContainsAny(x.Text, "*`<[#|") || strings.Contains("\n"+x.Text, "\n- ") {
				return nil, errors.New("site: the disclaimer has Markdown the site cannot render")
			}
		}
		out = append(out, parts)
	}
	if out == nil {
		return nil, errors.New("site: the Disclaimer section is empty")
	}
	return out, nil
}

// shellQuote quotes s as one word of a POSIX shell.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// reproduce is the commands that repeat one run.
func reproduce(commit string, c *Checker) string {
	return fmt.Sprintf(`git clone %s
cd ts-conformance
git checkout %s
go build -o harness/harness ./harness/cmd/harness
harness/harness fetch
work=$(mktemp -d)
adapters/%s/build.sh %s "$work"
%s pull %s
harness/harness run --adapter %s --build "$work/adapter" \
  --sandbox container --runtime %s --checker-version %s \
  --normaliser-impact --out "$work/out"`,
		Project, commit, c.Name, c.Sandbox, c.Sandbox, shellQuote(c.Image), c.Name, c.Sandbox, shellQuote(c.Version))
}

func readmeURL(commit, name string) string {
	return Project + "/blob/" + commit + "/adapters/" + name + "/README.md"
}

// scope is one set of metrics of a row.
type scope struct {
	Label  string
	Counts score.Counts
}

type row struct {
	*Checker
	RepositoryURL, ReadmeURL, Reproduce string
	Scopes                              []scope
}

func (r row) Languages() []scope {
	by := r.Summary.ByLanguage
	if by == nil {
		return nil
	}
	return []scope{
		{"ts", by.TS}, {"tsx", by.TSX}, {"d.ts", by.DTS}, {"js", by.JS},
		{"jsx", by.JSX}, {"mts", by.MTS}, {"cts", by.CTS}, {"other", by.Other},
	}
}

func (r row) Suites() []scope {
	by := r.Summary.BySuite
	suites := make([]scope, 0, len(by))
	for _, name := range slices.Sorted(maps.Keys(by)) {
		suites = append(suites, scope{name, by[name]})
	}
	return suites
}

type page struct {
	*Input
	Title, CSP, Root, Project string
	Disclaimer                [][]part
	// Rows are the checkers, References the rows that are not; both sorted
	// by name. Row is the checker of a checker page.
	Rows, References []row
	Row              *row
}

func precision(c score.Counts) string { return score.Pct(c.Normalised, c.Covered) }

var funcs = template.FuncMap{"pct": score.Pct, "precision": precision}

// Build returns the site's files by slash-separated path.
func Build(in *Input) (map[string][]byte, error) {
	if !commitRE.MatchString(in.Commit) {
		return nil, errors.New("site: the commit must be 40 lower-case hex digits")
	}
	disc, err := disclaimer(in.Readme)
	if err != nil {
		return nil, err
	}
	checkers := slices.Clone(in.Checkers)
	slices.SortFunc(checkers, func(a, b Checker) int { return strings.Compare(a.Name, b.Name) })
	base := page{Input: in, CSP: CSP, Project: Project, Disclaimer: disc}
	var all []row
	for i := range checkers {
		c := &checkers[i]
		switch {
		case !nameRE.MatchString(c.Name):
			return nil, fmt.Errorf("site: bad checker name %q", c.Name)
		case i > 0 && c.Name == checkers[i-1].Name:
			return nil, fmt.Errorf("site: two summaries of %s", c.Name)
		case c.NoResult:
			base.Rows = append(base.Rows, row{Checker: c, ReadmeURL: readmeURL(in.Commit, c.Name)})
			continue
		case c.Version == "":
			return nil, fmt.Errorf("site: %s has no checker version", c.Name)
		case strings.TrimSpace(c.Scope) == "":
			return nil, fmt.Errorf("site: %s states no scope; set scope in its adapter.toml", c.Name)
		case c.Sandbox != "docker" && c.Sandbox != "podman":
			return nil, fmt.Errorf("site: %s was not run in a container", c.Name)
		}
		r := row{Checker: c, RepositoryURL: httpsURL(c.Repository),
			ReadmeURL: readmeURL(in.Commit, c.Name),
			Reproduce: reproduce(in.Commit, c),
			Scopes: []scope{{"All entries", c.Summary.All}, {"Unambiguous entries", c.Summary.Unambiguous},
				{"Without error tests", c.Summary.NoErrorTests}}}
		all = append(all, r)
		if c.Reference {
			base.References = append(base.References, r)
		} else {
			base.Rows = append(base.Rows, r)
		}
	}
	if len(all) == 0 {
		return nil, errors.New("site: no summaries")
	}
	t, err := template.New("").Funcs(funcs).ParseFS(files, "templates/*.html")
	if err != nil {
		return nil, err
	}
	css, err := files.ReadFile("templates/style.css")
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{"style.css": css}
	render := func(path, tmpl string, p page) error {
		var b bytes.Buffer
		if err := t.ExecuteTemplate(&b, tmpl, p); err != nil {
			return err
		}
		out[path] = b.Bytes()
		return nil
	}
	index, method := base, base
	index.Title, method.Title = "Results", "Methodology"
	if err := render("index.html", "index.html", index); err != nil {
		return nil, err
	}
	if err := render("methodology.html", "methodology.html", method); err != nil {
		return nil, err
	}
	for i := range all {
		p := base
		p.Title, p.Root, p.Row = all[i].Name, "../", &all[i]
		if err := render("checkers/"+all[i].Name+".html", "checker.html", p); err != nil {
			return nil, err
		}
	}
	return out, nil
}
