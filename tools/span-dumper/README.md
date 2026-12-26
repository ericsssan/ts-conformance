# Tier 2 span dumper and tsgo reference row

This reference-side tool uses the compiler and type baseline walker from
TypeScript 7.0.2 at `1e4744d68260a7cb91b62b12edc3f6a2187faaf1`. The patches
add start, end, and kind to the walker's result (`walker.patch`) and build the
`tests/lib` declaration files into the binary, which then runs without its source
tree (`harnessutil.patch`). The Go
entry points reuse the runner's compilation helper, which requires a real
`testing.T`. They choose root files the way the runner does, from an embedded
`tsconfig.json` or `jsconfig.json` when the case has one.

One test binary has two entry points: `TestDumpSpans` dumps one case for the
round trip, and `TestProtocol` is the [tsgo adapter](../../adapters/tsgo/README.md).

## Build and verify

Run these commands from the ts-conformance repository with a local Go 1.26+
toolchain. Use a fresh scratch directory for the build. CI runs the same steps
in its `tsgo-selfcheck` job.

```sh
(
set -e
scratch=$(mktemp -d)
trap 'chmod -R u+w "$scratch"; rm -rf "$scratch"' EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
sh tools/span-dumper/build.sh fetch "$scratch"
sh tools/span-dumper/build.sh build "$scratch"
GOMAXPROCS=4 go run -p 4 ./harness/cmd/harness fetch
GOMAXPROCS=4 go build -p 4 -o "$scratch/span-roundtrip" ./harness/cmd/span-roundtrip
"$scratch/span-roundtrip" -dumper "$scratch/span-dumper"    # the seed cases
sh tools/span-dumper/audit.sh "$scratch"                    # every case
mkdir -p "$scratch/adapter/bin"
cp "$scratch/span-dumper" "$scratch/adapter/bin/tsgo-adapter"
GOMAXPROCS=4 go run -p 4 ./harness/cmd/harness run --adapter tsgo \
    --build "$scratch/adapter" --out "$scratch/out"         # needs docker or podman
)
```

The source fetch verifies the Git commits and objects, of the compiler and of
the submodule commit that holds `tests/lib`. The compiler dependency fetch uses
the pinned `go.sum` and the Go checksum database. The build uses
`-mod=readonly` with dependency downloads disabled. The existing harness fetch
verifies the corpus commits and gitlink from `corpus.lock`. The compiler
checkouts contain no test cases and no committed baselines.

The seed covers target options, JSX with errors, Unicode, JSDoc, comments,
conditional types, `@link`, an embedded project config and a `tests/lib` file.
Suite batches select at most 100 baselines at a time in filename order. Each
batch reports the number matched, mismatched, and skipped, with the first
differing byte for each mismatched baseline and a reason for each skip. A
failed dump or render also rejects its case and counts as a mismatch. A case is
skipped only if its input is unusable (not UTF-8, or an invalid virtual path).
A variant option inconsistent with its case directives counts as a mismatch.

`audit.sh` runs every batch and passes only if the mismatched cases are exactly
those in `known-mismatches.txt`, described under
[Known gaps at this pin](#known-gaps-at-this-pin).

## Dump format

Pass one case as JSON on stdin to the test binary with
`-test.run=^TestDumpSpans$ -span-output=/path/to/spans.jsonl`. The input has
`test`, `currentDirectory`, `options` (the variant's raw string options),
optional `symlinks`, and ordered `files` with virtual paths in `name` and
exact source in `text`. The verifier sends only those inputs. The harness
reads the reference baseline separately and compares its bytes after rendering.

The dump writes a `section:true` record for each compiled input section,
then its facts in walker order. Each fact has `test`, `file`, `line`, `kind`,
`text`, and `type`. The `file` field holds the full virtual path. The
`start` and `end` fields are zero-based, end-exclusive UTF-8 byte offsets.
Empty parser recovery entries omit both offsets. Dump lines are one-based
and reference record lines are zero-based. The walker supplies `text`
independently of the offsets. The renderer requires that text to equal the
source slice before replaying the baseline writer's CRLF, spacing, expression
flattening, and virtual path formatting.

The audit checks that spans are nested or disjoint and compares offsets
against reference anchors for byte-matching cases. For the 25 corrected
unambiguous entries, the reference offsets come from the dumper, so the offset comparison
for those entries provides no independent check. The audit reports compared,
ambiguous, and unanchored entries separately. An anchored ambiguous entry
whose span differs from the dumper also fails its case, and the message
carries the line that `harness/internal/reference/ambiguous_spans.jsonl`
needs. The byte comparison
alone cannot establish node kind or distinguish identical expressions on
the same line.

## Known gaps at this pin

An audit match requires both the byte comparison and the span audit to pass.

| Cases | Byte matches and audit matches | Mismatches | Skipped |
| ---: | ---: | ---: | ---: |
| 12,155 | 12,148 | 6 | 1 |

The audit compared 578,994 span entries with zero disagreements after applying
the span corrections. It counted 14,247 ambiguous and 667 unanchored entries
separately. The skipped case names a file with a Windows path
(`tripleSlashReferenceAbsoluteWindowsPath`).

The six mismatches fail because the program's source text for a file differs
from the supplied text. `augmentExportEquals2`,
`autoAccessorNoUseDefineForClassFields`, and `moduleResolutionWithExtensions`
repeat an `@filename` directive. `duplicatePackage`,
`duplicatePackage_globalMerge`, and `duplicatePackage_withErrors` appear to
involve package deduplication. Their baselines are not verified byte for byte.
The protocol entry point leaves only the differing file unanswered and answers
the rest of the test; at this pin that left no query unanswered.

The reference build uses the dumper spans for 25 unambiguous entries and for
1,706 ambiguous entries, in 620 cases, whose text anchor differs, such as `[]`
in `2dArrays`. The ambiguous ones keep their flag. The unambiguous ones are
recovered JSX expressions ending at line breaks, which the baseline writer
removes from the expression text, and in `superAccess2` a second `super` entry
whose text anchor picked a word in a comment. Ambiguous entries in the
mismatched and skipped cases keep their text anchors. A full reference build,
such as `harness archive --check` in CI, fails on a listed span that matches no
record.
