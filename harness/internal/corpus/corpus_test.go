package corpus

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ericsssan/ts-conformance/harness/internal/lock"
)

const a, b = "1111111111111111111111111111111111111111", "2222222222222222222222222222222222222222"

func TestLayouts(t *testing.T) {
	sub := &lock.Lock{Tag: "v7.0.2", Commit: a, Layout: lock.LayoutSubmodule, SubmoduleCommit: b, Suites: []string{"compiler"}}
	pro := &lock.Lock{Tag: "v7.1-rc", Commit: a, Layout: lock.LayoutPromoted, Suites: []string{"compiler"}}

	if got, want := MainPatterns(sub), []string{
		"/tsc/testdata/baselines/reference/submodule/compiler/*.types",
		"/tsc/testdata/baselines/reference/submodule/compiler/*.errors.txt",
	}; !reflect.DeepEqual(got, want) {
		t.Errorf("submodule main patterns %v", got)
	}
	if got, want := TestPatterns(sub), []string{"/tests/cases/compiler/"}; !reflect.DeepEqual(got, want) {
		t.Errorf("submodule test patterns %v", got)
	}
	if got, want := MainPatterns(pro), []string{
		"/tsc/testdata/baselines/reference/compiler/*.types",
		"/tsc/testdata/baselines/reference/compiler/*.errors.txt",
		"/tsc/testdata/tests/cases/compiler/",
	}; !reflect.DeepEqual(got, want) {
		t.Errorf("promoted main patterns %v", got)
	}

	root := "/cache"
	m, ts := Dirs(sub, root)
	c := &Corpus{Lock: sub, MainDir: m, TestsDir: ts}
	if p := c.SuitePaths("compiler"); p.BaselineDir != filepath.Join(root, "typescript", a, "tsc/testdata/baselines/reference/submodule/compiler") ||
		p.TestsRoot != filepath.Join(root, "typescript", b) {
		t.Errorf("submodule paths %+v", p)
	}
	m, ts = Dirs(pro, root)
	c = &Corpus{Lock: pro, MainDir: m, TestsDir: ts}
	if p := c.SuitePaths("compiler"); p.BaselineDir != filepath.Join(root, "typescript", a, "tsc/testdata/baselines/reference/compiler") ||
		p.TestsRoot != filepath.Join(root, "typescript", a, "tsc/testdata") {
		t.Errorf("promoted paths %+v", p)
	}
}
