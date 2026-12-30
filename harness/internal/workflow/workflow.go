// Package workflow generates .github/workflows/weekly.yml from adapters/
// (DESIGN.md 5.2): one job per adapter, not a matrix, so that each job's
// outputs belong to it alone, and a job that builds the site from them.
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
# are kept or published before the launch rule is met (DESIGN.md 5.2, 9):
# nothing is uploaded unless the repository variable PUBLISH_SITE is "true".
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
// sample. The summary stays on the runner unless PUBLISH_SITE is set, the
// printed numbers are dropped, and --no-test-log keeps test names and checker output
// out of the log. The build runs third-party code, so workflow commands are
// off while it prints. The summary's sha256 is a job output, which only this
// job can set, so that the site job can tell its file from another's.
const job = `  NAME:
    runs-on: ubuntu-latest
    timeout-minutes: 90
    permissions:
      contents: read
    outputs:
      summary_sha256: ${{ steps.summary.outputs.sha256 }}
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
            --no-test-log --normaliser-impact
          # When build.sh reports the version it built, pass it to the harness.
          if [ -f "$RUNNER_TEMP/build/checker-version" ]; then
            set -- "$@" --checker-version "$(cat "$RUNNER_TEMP/build/checker-version")"
          fi
          docker pull -q "$(sed -n 's/^image *= *"\(.*\)"$/\1/p' adapters/NAME/adapter.toml)"
          "$RUNNER_TEMP/harness" run "$@" >/dev/null
      # A full run must be a complete run of the pinned inputs.
      - name: publish-check
        if: github.event_name != 'pull_request'
        run: '"$RUNNER_TEMP/harness" publish-check "$RUNNER_TEMP/out/summary.json"'
      - name: hash the summary
        id: summary
        if: github.event_name != 'pull_request' && vars.PUBLISH_SITE == 'true'
        run: echo "sha256=$(sha256sum < "$RUNNER_TEMP/out/summary.json" | cut -d ' ' -f 1)" >> "$GITHUB_OUTPUT"
      - name: upload the summary
        if: github.event_name != 'pull_request' && vars.PUBLISH_SITE == 'true'
        uses: actions/upload-artifact@cf430e030ddbb5b0abf93d22962f4752f3646cd9 # v7.0.2
        with:
          name: summary-NAME
          path: ${{ runner.temp }}/out/summary.json
          if-no-files-found: error
          overwrite: true
          retention-days: 7
`

// siteJob builds the results pages. It runs no checker code, and is skipped
// unless PUBLISH_SITE is set, as it then has no summaries. It runs when a
// checker job has failed, and that checker's row says it has no result.
const siteJob = `  site:
    needs: [NEEDS]
    if: ${{ !cancelled() && github.event_name != 'pull_request' && vars.PUBLISH_SITE == 'true' }}
    runs-on: ubuntu-latest
    timeout-minutes: 15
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
      - name: build the harness
        run: go build -p 4 -o "$RUNNER_TEMP/harness" ./harness/cmd/harness
DOWNLOADS      # publish-check is part of this: it refuses what may not be published.
      - name: build the site
        env:
ENV        run: |
          "$RUNNER_TEMP/harness" site --commit "$GITHUB_SHA" --results "$RUNNER_TEMP/results" \
FLAGS            --out "$RUNNER_TEMP/site"
      # Also when a row has no result, which fails the step above.
      - name: upload the site
        if: ${{ !cancelled() && vars.PUBLISH_SITE == 'true' }}
        uses: actions/upload-artifact@cf430e030ddbb5b0abf93d22962f4752f3646cd9 # v7.0.2
        with:
          name: site
          path: ${{ runner.temp }}/site
          if-no-files-found: error
          overwrite: true
`

// download fetches one checker's summary. A failure leaves the checker
// without a result, which the site command reports.
const download = `      - name: download the summary of NAME
        continue-on-error: true
        uses: actions/download-artifact@9000827ccba6bdab643e8b6fd33ac0654aef8333 # v8.0.2
        with:
          name: summary-NAME
          path: ${{ runner.temp }}/results/NAME
`

// Render returns the workflow for the adapters in dir, in name order. Every
// adapter needs a build.sh.
func Render(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var jobs, needs []string
	var downloads, env, flags strings.Builder
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		// Load checks the name, which is written into shell commands.
		ad, err := adapter.Load(dir, e.Name())
		if err != nil {
			return "", err
		}
		if ad.Name == "site" {
			return "", fmt.Errorf("adapter %s: the name of the site job", ad.Name)
		}
		if _, err := os.Stat(filepath.Join(ad.Dir, "build.sh")); err != nil {
			return "", fmt.Errorf("adapter %s: %w", ad.Name, err)
		}
		jobs = append(jobs, strings.NewReplacer("NAME", ad.Name, "'SAMPLE'", fmt.Sprintf("'%d'", sample)).Replace(job))
		v := "SHA256_" + strings.ToUpper(strings.ReplaceAll(ad.Name, "-", "_"))
		needs = append(needs, ad.Name)
		downloads.WriteString(strings.ReplaceAll(download, "NAME", ad.Name))
		fmt.Fprintf(&env, "          %s: ${{ needs.%s.outputs.summary_sha256 }}\n", v, ad.Name)
		fmt.Fprintf(&flags, "            --sha256 \"%s=$%s\" \\\n", ad.Name, v)
	}
	jobs = append(jobs, strings.NewReplacer("NEEDS", strings.Join(needs, ", "), "DOWNLOADS", downloads.String(),
		"ENV", env.String(), "FLAGS", flags.String()).Replace(siteJob))
	return header + strings.Join(jobs, "\n"), nil
}
