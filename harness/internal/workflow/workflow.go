// Package workflow generates .github/workflows/weekly.yml from adapters/
// (DESIGN.md 5.2): one job per adapter, not a matrix, so that each job's
// outputs can later belong to it alone.
package workflow

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ericsssan/ts-conformance/harness/internal/adapter"
)

// sample is N of `harness run --sample` on pull requests.
const sample = 20

const header = `# Generated from adapters/ by harness/internal/workflow. Do not edit; run
#   go test ./harness/internal/workflow -update
#
# Weekly, every adapter is run over the pinned corpus. A pull request that
# touches the harness or an adapter runs a fixed sample instead. No results
# are kept or published before the launch rule is met (DESIGN.md 5.2, 9).
name: weekly

on:
  schedule:
    - cron: "0 4 * * 1"
  workflow_dispatch:
  pull_request:
    paths:
      - .github/workflows/weekly.yml
      - adapters/**
      - corpus.lock
      - go.mod
      - go.sum
      - harness.toml
      - harness/**
      - tools/span-dumper/**

# Checker code is third-party code: no secrets, a read-only token, and no
# cache shared between jobs (DESIGN.md 3.3).
permissions:
  contents: read

concurrency:
  group: weekly-${{ github.ref }}
  cancel-in-progress: ${{ github.event_name == 'pull_request' }}

jobs:
`

// job is one adapter's job; NAME is the adapter and SAMPLE the pull request
// sample. No results are kept: the summary stays on the runner, the printed
// numbers are dropped, and --no-test-log keeps test names and checker output
// out of the log. The build runs third-party code, so workflow commands are
// off while it prints.
const job = `  NAME:
    runs-on: ubuntu-latest
    timeout-minutes: 90
    permissions:
      contents: read
    steps:
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
        with:
          persist-credentials: false
      - uses: actions/setup-go@d8cbb8045d7f43706b9177cceb36c1f91a6644d5 # v7.1.0
        with:
          go-version-file: go.mod
          cache: false
      - name: build the adapter
        run: |
          token=$(openssl rand -hex 16)
          echo "::stop-commands::$token"
          trap 'printf "\n::%s::\n" "$token"' EXIT
          sh adapters/NAME/build.sh docker "$RUNNER_TEMP/build" 2>&1
      - name: build the harness
        run: go build -p 4 -o "$RUNNER_TEMP/harness" ./harness/cmd/harness
      - name: fetch the pin
        env:
          TS_CONFORMANCE_CACHE: ${{ runner.temp }}/ts-conformance
        run: |
          mkdir -m 700 "$TS_CONFORMANCE_CACHE"
          "$RUNNER_TEMP/harness" fetch
      - name: run
        env:
          TS_CONFORMANCE_CACHE: ${{ runner.temp }}/ts-conformance
          SAMPLE: ${{ github.event_name == 'pull_request' && 'SAMPLE' || '1' }}
        run: |
          set -- --adapter NAME --build "$RUNNER_TEMP/build/adapter" \
            --sandbox container --runtime docker --sample "$SAMPLE" --out "$RUNNER_TEMP/out" \
            --no-test-log
          # Written by build.sh where adapter.toml does not pin the checker.
          if [ -f "$RUNNER_TEMP/build/checker-version" ]; then
            set -- "$@" --checker-version "$(cat "$RUNNER_TEMP/build/checker-version")"
          fi
          docker pull -q "$(sed -n 's/^image *= *"\(.*\)"$/\1/p' adapters/NAME/adapter.toml)"
          "$RUNNER_TEMP/harness" run "$@" >/dev/null
      # A full run must be a complete run of the pinned inputs.
      - name: publish-check
        if: github.event_name != 'pull_request'
        run: '"$RUNNER_TEMP/harness" publish-check "$RUNNER_TEMP/out/summary.json"'
`

// Render returns the workflow for the adapters in dir, in name order. Every
// adapter needs a build.sh.
func Render(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var jobs []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		// Load checks the name, which is written into shell commands.
		ad, err := adapter.Load(dir, e.Name())
		if err != nil {
			return "", err
		}
		if _, err := os.Stat(filepath.Join(ad.Dir, "build.sh")); err != nil {
			return "", fmt.Errorf("adapter %s: %w", ad.Name, err)
		}
		jobs = append(jobs, strings.NewReplacer("NAME", ad.Name, "'SAMPLE'", fmt.Sprintf("'%d'", sample)).Replace(job))
	}
	return header + strings.Join(jobs, "\n"), nil
}
