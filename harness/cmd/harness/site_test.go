package main

import (
	"os"
	"path/filepath"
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
