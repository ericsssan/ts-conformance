# Tier 2 span dumper

This reference-side tool uses the compiler and type baseline walker from
TypeScript 7.0.2 at `1e4744d68260a7cb91b62b12edc3f6a2187faaf1`. The patch adds
start, end, and kind to the walker's result. The Go test entry point reuses
the runner's compilation helper, which requires a real `testing.T`. It
chooses root files the way the runner does for cases without an embedded
project config.

## Build and verify

Run these commands from the ts-conformance repository with a local Go 1.26+
toolchain. Use a fresh scratch directory for the build.
Keep the scratch checkout at its original path while running the binary.
CI runs the harness tests. It does not build the dumper or run the round trip.
Run those checks manually.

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
"$scratch/span-roundtrip" -dumper "$scratch/span-dumper"
GOMAXPROCS=4 go test -p 4 ./harness/cmd/span-roundtrip
failed=0
for suite in compiler conformance; do
    case "$suite" in
        compiler) count=6147 ;;
        conformance) count=6008 ;;
    esac
    offset=0
    while [ "$offset" -lt "$count" ]; do
        "$scratch/span-roundtrip" -dumper "$scratch/span-dumper" \
            -suite "$suite" -offset "$offset" -limit 100 || failed=1
        offset=$((offset + 100))
    done
done
exit "$failed"
)
```

The source fetch verifies the Git commit and objects. The compiler dependency
fetch uses the pinned `go.sum` and the Go checksum database. The build uses
`-mod=readonly` with dependency downloads disabled. The existing harness
fetch verifies the corpus commits and gitlink from `corpus.lock`. The two
fetches use separate checkouts. The compiler checkout contains no corpus or
committed baselines.

The first run uses a fixed seed covering target options, JSX with errors,
Unicode, JSDoc, comments, conditional types, and an `@link` skip.
Suite batches select at most 100 baselines at a time in filename order.
Each batch reports the number matched, mismatched, and skipped, with
the first differing byte for each mismatched baseline and a reason for
each skip. A failed dump or render also rejects its case and counts as a
mismatch. The command exits nonzero on a mismatch or a batch with no matches.
The current scope skips embedded project configs, external test library
fixtures, `@link`, and unusable case inputs. A variant option inconsistent
with its case directives counts as a mismatch. The seed requires its one
expected `@link` skip.

At this pin, a correct full run exits 1 and reports exactly the six
`MISMATCH` cases listed under [Known gaps at this pin](#known-gaps-at-this-pin).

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
against reference anchors for byte-matching cases. For the 23 corrected
entries, the reference offsets come from the dumper, so the offset comparison
for those entries provides no independent check. The audit reports compared,
ambiguous, and unanchored entries separately. An anchored ambiguous entry
whose span differs from the dumper also fails its case, and the message
carries the line that `harness/internal/reference/ambiguous_spans.jsonl`
needs. The byte comparison
alone cannot establish node kind or distinguish identical expressions on
the same line.

The dumper and verifier belong to the reference workflow. The protocol
self-check that uses the dumper to answer query IDs is the next piece of #2.

## Known gaps at this pin

The full audit ran both suites in 123 batches. An audit match requires
both the byte comparison and the span audit to pass. The byte-match column
adds the cases whose bytes matched but whose span audit failed to the
audit-match count.

| Suite | Cases | Byte matches | Audit matches | Mismatches | Skipped |
| --- | ---: | ---: | ---: | ---: | ---: |
| Compiler | 6,147 | 6,022 | 6,022 | 4 | 121 |
| Conformance | 6,008 | 5,884 | 5,884 | 2 | 122 |
| Total | 12,155 | 11,906 | 11,906 | 6 | 243 |

The audit compared 571,744 span entries with zero disagreements after
applying the verified span corrections. It counted 14,149 ambiguous and
666 unanchored entries separately. The 243 skipped cases required external library fixtures (170),
embedded project configs (58), or `@link` (14), or had an invalid virtual
path (1).

Six cases fail because the program's source text differs from the supplied
file text. `augmentExportEquals2`, `autoAccessorNoUseDefineForClassFields`,
and `moduleResolutionWithExtensions` repeat an `@filename` directive.
`duplicatePackage`, `duplicatePackage_globalMerge`, and
`duplicatePackage_withErrors` appear to involve package deduplication.

The dumper gave the correct spans in the eight cases that originally
reproduced the baseline bytes and failed the anchor audit.
`parseJsxElementInUnaryExpressionNoCrash3`,
`parseUnaryExpressionNoTypeAssertionInJsx1`,
`parseUnaryExpressionNoTypeAssertionInJsx2`,
`parseUnaryExpressionNoTypeAssertionInJsx4`,
`jsxInvalidEsprimaTestSuite`, `jsxParsingError2`, and
`jsxUnclosedParserRecovery` contain recovered JSX expressions ending at
line breaks, which the baseline writer removes from the expression text.
In `superAccess2`, two entries describe the same `super` token. The original
text anchor picked a word in a comment for the second entry.
The reference build uses the verified dumper spans for those records (#31).
It also uses them for the 1,696 ambiguous entries, in 613 cases, whose text
anchor differs, such as `[]` in `2dArrays`. These keep their ambiguous flag.
Ambiguous entries in skipped or mismatched cases keep their text anchors.
A full reference build, such as `harness archive --check` in CI, fails on a
listed span that matches no record.
The six source gaps remain for the protocol self-check in #2.
