// Package adapter reads adapters/<name>/adapter.toml (DESIGN.md 3.1).
package adapter

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/ericsssan/ts-conformance/harness/internal/minitoml"
)

// Kinds of adapter.
const (
	// KindProtocol speaks the JSON protocol of DESIGN.md 3.2.
	KindProtocol = "protocol"
	// KindBaselines writes `.types` baselines for the whole corpus in one
	// run (tsrs-test); the harness parses them with the reference parser.
	KindBaselines = "baselines"
)

// Adapter is one adapter.toml.
type Adapter struct {
	Name       string
	Repository string
	Kind       string
	// Run is the command, an argv list. `{build}` is the adapter's build
	// directory (mounted read-only at /adapter in a container); for the
	// baselines kind `{tests}` is the tests root and `{out}` the directory
	// to write `<suite>/<variant>.types` into.
	Run         []string
	Image       string
	Lib         string
	Maintainers []string
	// Placeholders are type strings the checker prints when it does not
	// know a type; they count as declined (DESIGN.md 3.2).
	Placeholders []string
	// Env is "NAME=value" pairs a baselines tool gets on top of the
	// harness's environment; values may use the variables of Run.
	Env []string
	// OutputSuffix is what a baselines tool appends to <variant> in the
	// files it writes; empty means ".types".
	OutputSuffix string
	// Version is the checker's release tag or commit, for an adapter whose
	// own source pins the checker; else `harness run --checker-version`.
	Version string
	// CargoPin is "<crate> <version>", the checker's exact pin in
	// Cargo.toml and Cargo.lock that Version was written for. Required
	// when an adapter with a Cargo.toml sets Version.
	CargoPin string
	// Scope is what the checker says it aims to do, in one line. The site
	// shows it next to the checker's numbers.
	Scope string
	Dir   string
}

var (
	envRE    = regexp.MustCompile(`^[A-Z][A-Z0-9_]*=.*$`)
	suffixRE = regexp.MustCompile(`^\.[A-Za-z0-9.]{1,32}$`)
)

var versionRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+/() -]{0,127}$`)

// ValidVersion reports whether s can be recorded as a checker's version.
func ValidVersion(s string) bool { return versionRE.MatchString(s) }

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// Load reads <adaptersDir>/<name>/adapter.toml.
func Load(adaptersDir, name string) (*Adapter, error) {
	if !nameRE.MatchString(name) {
		return nil, fmt.Errorf("adapter: bad name %q", name)
	}
	dir := filepath.Join(adaptersDir, name)
	b, err := os.ReadFile(filepath.Join(dir, "adapter.toml"))
	if err != nil {
		return nil, err
	}
	a, err := Parse(string(b))
	if err != nil {
		return nil, err
	}
	if a.Name != name {
		return nil, fmt.Errorf("adapter.toml: name %q in directory %q", a.Name, name)
	}
	a.Dir = dir
	if err := a.checkCargoPin(); err != nil {
		return nil, err
	}
	return a, nil
}

var cargoPinRE = regexp.MustCompile(`^([A-Za-z0-9_-]+) ([0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.]+)?)$`)

// overrideRE finds a patch or replace table or key in Cargo.toml.
var overrideRE = regexp.MustCompile(`(?m)^[ \t]*(\[[ \t]*)*["']?(patch|replace)\b`)

const cratesIO = "source = \"registry+https://github.com/rust-lang/crates.io-index\"\n"

// checkCargoPin holds Version to the Cargo pin of the checker: Cargo.toml
// must require exactly the version cargo_pin names and Cargo.lock must lock
// it, so the pin cannot move while adapter.toml keeps the old version.
func (a *Adapter) checkCargoPin() error {
	toml, err := os.ReadFile(filepath.Join(a.Dir, "Cargo.toml"))
	if errors.Is(err, fs.ErrNotExist) {
		if a.CargoPin != "" {
			return fmt.Errorf("adapter.toml: cargo_pin without a Cargo.toml")
		}
		return nil
	}
	if err != nil {
		return err
	}
	if a.Version == "" && a.CargoPin == "" {
		return nil
	}
	m := cargoPinRE.FindStringSubmatch(a.CargoPin)
	if m == nil {
		return fmt.Errorf("adapter.toml: version needs cargo_pin = \"<crate> <version>\", not %q", a.CargoPin)
	}
	lock, err := os.ReadFile(filepath.Join(a.Dir, "Cargo.lock"))
	if err != nil {
		return err
	}
	// Only the form `crate = "=version"` under [dependencies] counts.
	_, deps, _ := strings.Cut("\n"+string(toml), "\n[dependencies]\n")
	deps, _, _ = strings.Cut(deps, "\n[")
	if !slices.Contains(strings.Split(deps, "\n"), m[1]+` = "=`+m[2]+`"`) {
		return fmt.Errorf("adapter.toml: cargo_pin %q is not what Cargo.toml requires", a.CargoPin)
	}
	// A patch or replace section builds other source under the same pin.
	if overrideRE.Match(toml) {
		return fmt.Errorf("adapter.toml: cargo_pin does not hold with [patch] or [replace] in Cargo.toml")
	}
	// One locked crate of that name, from crates.io.
	name := "\nname = \"" + m[1] + "\"\n"
	if strings.Count(string(lock), name) != 1 || !strings.Contains(string(lock), name+"version = \""+m[2]+"\"\n"+cratesIO) {
		return fmt.Errorf("adapter.toml: cargo_pin %q is not what Cargo.lock locks", a.CargoPin)
	}
	return nil
}

// Parse reads adapter.toml. Unknown keys are refused, as in harness.toml.
func Parse(src string) (*Adapter, error) {
	kv, err := minitoml.Parse("adapter.toml", src)
	if err != nil {
		return nil, err
	}
	a := &Adapter{}
	strs := map[string]*string{"name": &a.Name, "repository": &a.Repository, "kind": &a.Kind, "image": &a.Image, "lib": &a.Lib,
		"output_suffix": &a.OutputSuffix, "version": &a.Version, "cargo_pin": &a.CargoPin,
		"scope": &a.Scope}
	arrs := map[string]*[]string{"run": &a.Run, "maintainers": &a.Maintainers, "placeholders": &a.Placeholders, "env": &a.Env}
	for k, v := range kv {
		if p, ok := strs[k]; ok && v.Kind == minitoml.String {
			*p = v.Str
		} else if p, ok := arrs[k]; ok && v.Kind == minitoml.Array {
			*p = v.Arr
		} else {
			return nil, fmt.Errorf("adapter.toml:%d: unknown key or wrong type: %s", v.Line, k)
		}
	}
	switch {
	case !nameRE.MatchString(a.Name):
		return nil, fmt.Errorf("adapter.toml: bad name %q", a.Name)
	case !strings.HasPrefix(a.Repository, "https://github.com/"):
		return nil, fmt.Errorf("adapter.toml: repository must be a https://github.com/ URL")
	case a.Kind != KindProtocol && a.Kind != KindBaselines:
		return nil, fmt.Errorf("adapter.toml: kind must be %q or %q", KindProtocol, KindBaselines)
	case len(a.Run) == 0:
		return nil, fmt.Errorf("adapter.toml: run is required")
	case a.Lib != "typescript" && a.Lib != "own":
		return nil, fmt.Errorf("adapter.toml: lib must be \"typescript\" or \"own\"")
	}
	if a.Image != "" && !PinnedImage(a.Image) {
		// A tag can move; the run must be reproducible (DESIGN.md 3.2).
		return nil, fmt.Errorf("adapter.toml: image must be pinned by digest (name@sha256:...)")
	}
	if a.Version != "" && !ValidVersion(a.Version) {
		return nil, fmt.Errorf("adapter.toml: bad version %q", a.Version)
	}
	for _, e := range a.Env {
		if !envRE.MatchString(e) {
			return nil, fmt.Errorf("adapter.toml: env entry %q is not NAME=value", e)
		}
	}
	if a.OutputSuffix != "" && !suffixRE.MatchString(a.OutputSuffix) {
		return nil, fmt.Errorf("adapter.toml: bad output_suffix %q", a.OutputSuffix)
	}
	if a.Kind != KindBaselines && (len(a.Env) > 0 || a.OutputSuffix != "") {
		return nil, fmt.Errorf("adapter.toml: env and output_suffix are for baselines adapters")
	}
	cmdAndEnv := append(append([]string{}, a.Run...), a.Env...)
	if a.Kind == KindBaselines && (!contains(cmdAndEnv, "{tests}") || !contains(cmdAndEnv, "{out}")) {
		return nil, fmt.Errorf("adapter.toml: a baselines adapter's run or env needs {tests} and {out}")
	}
	return a, nil
}

func contains(a []string, s string) bool {
	for _, x := range a {
		if strings.Contains(x, s) {
			return true
		}
	}
	return false
}

// Argv expands the run command. vars maps "{build}", "{tests}", "{out}" to
// paths; a `{build}` path must stay inside the build directory.
func (a *Adapter) Argv(vars map[string]string) ([]string, error) {
	out := make([]string, len(a.Run))
	for i, s := range a.Run {
		if rest, ok := strings.CutPrefix(s, "{build}/"); ok {
			if !path.IsAbs("/"+rest) || strings.Contains("/"+path.Clean("/"+rest)+"/", "/../") || path.Clean("/"+rest) != "/"+rest {
				return nil, fmt.Errorf("adapter.toml: run path %q leaves the build directory", s)
			}
		}
		for k, v := range vars {
			s = strings.ReplaceAll(s, k, v)
		}
		if strings.Contains(s, "{") && strings.Contains(s, "}") {
			for _, k := range []string{"{build}", "{tests}", "{out}"} {
				if strings.Contains(s, k) {
					return nil, fmt.Errorf("adapter.toml: %s is not available here", k)
				}
			}
		}
		out[i] = s
	}
	return out, nil
}

// Environ expands Env as Argv expands Run.
func (a *Adapter) Environ(vars map[string]string) []string {
	var out []string
	for _, e := range a.Env {
		for k, v := range vars {
			e = strings.ReplaceAll(e, k, v)
		}
		out = append(out, e)
	}
	return out
}

// IsPlaceholder reports whether t is a declared placeholder.
func (a *Adapter) IsPlaceholder(t string) bool {
	for _, p := range a.Placeholders {
		if p == t {
			return true
		}
	}
	return false
}

var pinnedRE = regexp.MustCompile(`^[^@\s]+@sha256:[0-9a-f]{64}$`)

// PinnedImage reports whether image is pinned by digest: name@sha256:
// followed by 64 lowercase hex digits.
func PinnedImage(image string) bool { return pinnedRE.MatchString(image) }
