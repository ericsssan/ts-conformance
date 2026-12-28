# tsgo adapter

The tsgo self-check of DESIGN.md 4.4: the pinned compiler (TypeScript 7.0.2)
answers the same protocol as every checker, so it exercises test extraction,
options, anchoring, the protocol and scoring. It is a reference row, not a
checker.

`adapters/tsgo/build.sh docker <work>` builds it in containers and writes `<work>/adapter` for `--build`.

It is the `TestProtocol` entry point of the
[span dumper binary](../../tools/span-dumper/README.md), which has the build
and run commands. For each request it compiles the files with the case options
as tsgo's test runner does, runs the type baseline walker, and answers each
query with the type of the walker entry that has exactly its UTF-8 span.
Entries with the same span answer in walker order. The baseline writer's
removal of test path prefixes (`/.src/` and others) is applied to types, as it
is in the baselines. The lib files are the ones built into the compiler.

`harness run --adapter tsgo` fails if any answer differs from the reference by
a byte, or if more queries are unanswered than `selfcheck_max_declined` in
`corpus.lock`. At this pin the allowance is 6: the entries of
`tripleSlashReferenceAbsoluteWindowsPath`, which the harness never sends
because one of its file names has a backslash. Unanchored entries (678) are
never sent either and count as no answer for every checker, so coverage of the
tsgo row is 99.88%, not 100%.
