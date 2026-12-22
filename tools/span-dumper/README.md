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

```sh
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
            -suite "$suite" -offset "$offset" -limit 100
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
fixtures, `@link`, and unusable case inputs.

## Dump format

Pass one case as JSON on stdin to the test binary with
`-test.run=^TestDumpSpans$ -span-output=/path/to/spans.jsonl`. The input has
`test`, `currentDirectory`, `options` (the variant's raw string options),
optional `symlinks`, and ordered `files` with virtual paths in `name` and
exact source in `text`. The verifier sends only those inputs. The harness
reads the reference baseline separately and compares its bytes after rendering.

The dump writes a `section:true` record for each compiled input section,
then its facts in walker order. Each fact has `test`, `file`, `start`, `end`,
`line`, `kind`, `text`, and `type`. Offsets are zero-based, end-exclusive
UTF-8 byte offsets. `line` is one-based. `printedText` is present when tsgo's
scanner renders a node differently from its source slice. The renderer
replays the pinned baseline writer's CRLF, spacing, expression flattening,
and virtual path formatting on the generated text. It compares against the
committed bytes as read.

The dumper and verifier belong to the reference workflow. The protocol
self-check that uses the dumper to answer query IDs is the next piece of #2.
