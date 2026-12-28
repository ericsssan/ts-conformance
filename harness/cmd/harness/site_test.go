package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ericsssan/ts-conformance/harness/internal/adapter"
)

const siteCommit = "0123456789abcdef0123456789abcdef01234567"

// siteRepo is publishRepo with a scope for adapter "x", and the args of
// `harness site` for it. The summary's figures are made up.
func siteRepo(t *testing.T) (dir, out string, args []string, good *RunSummary) {
	t.Helper()
	dir, flags, good := publishRepo(t)
	writeFile(t, filepath.Join(dir, "adapters", "x", "adapter.toml"), "name = \"x\"\nrepository = \"https://github.com/o/r\"\nkind = \"protocol\"\n"+
		"run = [\"{build}/a\"]\nimage = \""+testImage+"\"\nlib = \"own\"\nscope = \"<b>made up</b>\"\n")
	sum, err := dirSHA256(filepath.Join(dir, "adapters", "x"))
	if err != nil {
		t.Fatal(err)
	}
	good.AdapterSHA256 = sum
	out = filepath.Join(dir, "out")
	args = append(flags, "--readme", "../../../README.md", "--commit", siteCommit, "--out", out)
	return dir, out, args, good
}

func TestSite(t *testing.T) {
	dir, out, args, good := siteRepo(t)
	p := filepath.Join(dir, "summary.json")
	writeFile(t, p, marshal(t, good))
	if err := cmdSite(append(args, p)); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"index.html", "methodology.html", "checkers/x.html", "style.css"} {
		b, err := os.ReadFile(filepath.Join(out, f))
		if err != nil {
			t.Fatal(err)
		}
		if f == "checkers/x.html" {
			for _, want := range []string{"&lt;b&gt;made up&lt;/b&gt;", "v1.2.3"} {
				if !strings.Contains(string(b), want) {
					t.Errorf("no %q", want)
				}
			}
		}
	}
	if err := cmdSite(append(args, p)); err == nil {
		t.Error("wrote into a directory that is not empty")
	}
}

// One summary publish-check refuses stops the whole site.
func TestSiteRefusesUnpublishable(t *testing.T) {
	dir, out, args, good := siteRepo(t)
	ok := filepath.Join(dir, "ok.json")
	writeFile(t, ok, marshal(t, good))
	bad := *good
	bad.DebugOnly = true
	p := filepath.Join(dir, "bad.json")
	writeFile(t, p, marshal(t, &bad))
	if err := cmdSite(append(args, ok, p)); err == nil || !strings.Contains(err.Error(), "debug_only") {
		t.Errorf("err = %v", err)
	}
	writeFile(t, p, strings.Repeat(" ", maxSummaryBytes)+marshal(t, good))
	if err := cmdSite(append(args, p)); err == nil || !strings.Contains(err.Error(), "bytes") {
		t.Errorf("err = %v", err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Errorf("out was written: %v", err)
	}
}

// Every adapter of this repository states a scope, or the site refuses it.
func TestAdaptersStateScope(t *testing.T) {
	ents, err := os.ReadDir("../../../adapters")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		ad, err := adapter.Load("../../../adapters", e.Name())
		if err != nil {
			t.Fatal(err)
		}
		if ad.Scope == "" || strings.Contains(ad.Scope, "\n") {
			t.Errorf("%s: scope = %q", ad.Name, ad.Scope)
		}
	}
}

// The pages print commands that build what build.sh pins, so adapter.toml
// states that version, and no other is accepted.
func TestAdapterVersionsMatchBuild(t *testing.T) {
	for _, name := range []string{"ez-checker", "tsrs"} {
		b, err := os.ReadFile("../../../adapters/" + name + "/build.sh")
		if err != nil {
			t.Fatal(err)
		}
		tag := regexp.MustCompile(`(?m)^tag=(\S+)$`).FindSubmatch(b)
		commit := regexp.MustCompile(`(?m)^commit=([0-9a-f]{8})[0-9a-f]*$`).FindSubmatch(b)
		if tag == nil || commit == nil {
			t.Fatalf("%s: no tag or commit in build.sh", name)
		}
		ad, err := adapter.Load("../../../adapters", name)
		if err != nil {
			t.Fatal(err)
		}
		if want := string(tag[1]) + " (" + string(commit[1]) + ")"; ad.Version != want {
			t.Errorf("%s: version = %q, build.sh pins %q", name, ad.Version, want)
		}
		// tsrs releases are numbered after the TypeScript they follow.
		if v := strings.Split(strings.TrimPrefix(string(tag[1]), "v"), "."); name == "tsrs" &&
			!strings.Contains(ad.Scope, "TypeScript "+v[0]+"."+v[1]) {
			t.Errorf("tsrs: scope does not name TypeScript %s.%s", v[0], v[1])
		}
	}
}

func TestEmptyDir(t *testing.T) {
	dir := t.TempDir()
	for _, ok := range []string{dir, filepath.Join(dir, "none")} {
		if err := emptyDir(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	file := filepath.Join(dir, "file")
	writeFile(t, file, "x")
	if emptyDir(file) == nil {
		t.Error("a file counts as an empty directory")
	}
	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	if os.Geteuid() != 0 && emptyDir(locked) == nil {
		t.Error("an unreadable directory counts as empty")
	}
}
