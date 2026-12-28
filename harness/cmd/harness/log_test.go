package main

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ericsssan/ts-conformance/harness/internal/adapter"
	"github.com/ericsssan/ts-conformance/harness/internal/normalise"
	"github.com/ericsssan/ts-conformance/harness/internal/reference"
	"github.com/ericsssan/ts-conformance/harness/internal/runner"
	"github.com/ericsssan/ts-conformance/harness/internal/score"
)

// captureLog returns what f writes to standard error, which logf writes to.
func captureLog(t *testing.T, f func()) string {
	t.Helper()
	out, err := os.CreateTemp(t.TempDir(), "log")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	old := os.Stderr
	os.Stderr = out
	defer func() { os.Stderr = old }()
	f()
	if _, err := out.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(out)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestProtocolErrorDetailLog(t *testing.T) {
	status := strings.Repeat("x", 600) + "omitted-tail"
	response := fmt.Sprintf(`{"test":"compiler/a","status":%q,"results":[]}`, status)
	r, err := runner.New([]string{"/bin/sh", "-c", `read -r request; printf '%s\n' "$1"`, "mock", response},
		nil, nil, runner.Limits{Timeout: 2 * time.Second, MemoryBytes: 1 << 30, StdoutBytes: 1024, LineBytes: 1024})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	sink := &runSink{
		ans: &protocolAnswerer{r: r}, input: &reference.TestInput{Test: "compiler/a"},
		sum: &RunSummary{Statuses: map[string]int{}},
	}
	log := captureLog(t, func() {
		if err := sink.run(nil); err != nil {
			t.Fatal(err)
		}
	})
	prefix := `"compiler/a": protocol-error `
	quoted, ok := strings.CutPrefix(strings.TrimSuffix(log, "\n"), prefix)
	detail, err := strconv.Unquote(quoted)
	if !ok || err != nil || !strings.HasPrefix(detail, `unknown status "xxx`) || !strings.HasSuffix(detail, "...") ||
		len(detail) != maxLoggedDetailBytes || strings.Contains(detail, "omitted-tail") {
		t.Errorf("expected a truncated and quoted protocol error, got %q", log)
	}
}

// TestBaselinesToolOutput: a baselines tool's output is not logged when the
// tool succeeds, and is when it fails unless --no-test-log is given.
func TestBaselinesToolOutput(t *testing.T) {
	for name, tc := range map[string]struct {
		exit   string
		failed bool
	}{
		"success":        {exit: "0"},
		"differences":    {exit: "1"},
		"tool error":     {exit: "2", failed: true},
		"no output file": {exit: "0", failed: true},
	} {
		for _, quiet := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s quiet %v", name, quiet), func(t *testing.T) {
				write := `: > "$out/compiler/a.types"; `
				if name == "no output file" {
					write = ""
				}
				dir := fakeRuntime(t, `out=$(printf '%s\n' "$@" | sed -n 's/^type=bind,src=\(.*\),dst=\/out$/\1/p')
case "$*" in
*"/usr/bin/find /out"*) exit 0 ;;
run*) `+write+`echo "TABLE passed 1/100"; exit `+tc.exit+` ;;
inspect*) echo false ;;
esac
`)
				var b *baselinesAnswerer
				var err error
				log := captureLog(t, func() { b, err = fakeBaselinesLogging(dir, quiet) })
				if (err != nil) != tc.failed {
					t.Fatalf("error %v", err)
				}
				if strings.Contains(log, "TABLE") != (tc.failed && !quiet) {
					t.Errorf("log:\n%s", log)
				}
				if err != nil {
					return
				}
				defer b.stop()
				defer b.close()
				// The output is kept for a run that fails later.
				log = captureLog(t, func() { logFailure("fake", b.output, &RunSummary{}, quiet) })
				if strings.Contains(log, `fake "TABLE passed 1/100"`) == quiet {
					t.Errorf("log of a failed run:\n%s", log)
				}
			})
		}
	}
}

// TestNoTestLog: with --no-test-log no test name is logged, and a failed run
// logs the number of tests with each status.
func TestNoTestLog(t *testing.T) {
	for _, quiet := range []bool{false, true} {
		sum := &RunSummary{Statuses: map[string]int{}}
		// No .types file exists, so every test is a crash.
		sink := &runSink{self: newSelfScorer(nil), ans: &baselinesAnswerer{dir: t.TempDir()}, ad: &adapter.Adapter{},
			sum: sum, noTestLog: quiet, sc: score.New(normalise.Normalise, normalise.Version)}
		log := captureLog(t, func() {
			if _, err := reference.BuildSuite("compiler", "testdata/fixture/baselines", "testdata/fixture", &reference.Outputs{Answers: sink, Inputs: sink}, ""); err != nil {
				t.Fatal(err)
			}
		})
		if strings.Contains(log, "compiler/simple") == quiet {
			t.Errorf("quiet %v, log:\n%s", quiet, log)
		}
		log = captureLog(t, func() { logFailure("fake", nil, sum, quiet) })
		if strings.Contains(log, "tests 3: crash 3") != quiet {
			t.Errorf("quiet %v, log of a failed run:\n%s", quiet, log)
		}
	}
}
