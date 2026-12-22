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
set -e
scratch=$(mktemp -d)
trap 'chmod -R u+w "$scratch"; rm -rf "$scratch"' EXIT
sh tools/span-dumper/build.sh fetch "$scratch"
sh tools/span-dumper/build.sh build "$scratch"
GOMAXPROCS=4 go run -p 4 ./harness/cmd/harness fetch
GOMAXPROCS=4 go build -p 4 -o "$scratch/span-roundtrip" ./harness/cmd/span-roundtrip
"$scratch/span-roundtrip" -dumper "$scratch/span-dumper"
for suite in compiler conformance; do
    for offset in 0 100 200; do
        "$scratch/span-roundtrip" -dumper "$scratch/span-dumper" \
            -suite "$suite" -offset "$offset" -limit 100 || exit $?
    done
done
GOMAXPROCS=4 go test -p 4 ./harness/cmd/span-roundtrip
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
against Tier 1 anchors for byte-matching cases. It reports compared entries,
ambiguous entries, and unanchored entries separately. The byte comparison
alone cannot establish node kind or distinguish identical expressions on
the same line.

The dumper and verifier belong to the reference workflow. The protocol
self-check that uses the dumper to answer query IDs is the next piece of #2.

## Known gaps at this pin

The full audit ran both suites in 123 batches. An audit match requires
both the byte comparison and the span audit to pass.

| Suite | Cases | Byte matches | Audit matches | Mismatches | Skipped |
| --- | ---: | ---: | ---: | ---: | ---: |
| Compiler | 6,147 | 6,022 | 6,017 | 9 | 121 |
| Conformance | 6,008 | 5,884 | 5,881 | 5 | 122 |
| Total | 12,155 | 11,906 | 11,898 | 14 | 243 |

The audit compared 571,744 span entries. Of these, 23 differed from the
Tier 1 anchors. It counted 14,149 ambiguous and 666 unanchored entries
separately. The 243 skipped cases required external library fixtures (170),
embedded project configs (58), or `@link` (14), or had an invalid virtual
path (1).

Six cases fail because the program's source text differs from the supplied
file text. `augmentExportEquals2`, `autoAccessorNoUseDefineForClassFields`,
and `moduleResolutionWithExtensions` repeat an `@filename` directive.
`duplicatePackage`, `duplicatePackage_globalMerge`, and
`duplicatePackage_withErrors` appear to involve package deduplication.

Eight more cases reproduce the baseline bytes and fail the anchor audit.
`parseJsxElementInUnaryExpressionNoCrash3`,
`parseUnaryExpressionNoTypeAssertionInJsx1`,
`parseUnaryExpressionNoTypeAssertionInJsx2`,
`parseUnaryExpressionNoTypeAssertionInJsx4`,
`jsxInvalidEsprimaTestSuite`, `jsxParsingError2`, and
`jsxUnclosedParserRecovery` disagree on span ends at line breaks.
`superAccess2` disagrees on the occurrence of repeated text.
#2 needs to resolve these differences and the six source gaps before using
the full corpus for the protocol self-check.
