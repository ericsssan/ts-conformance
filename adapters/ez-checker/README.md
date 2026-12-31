# ez-checker adapter

Drives [ez-checker](https://github.com/ericsssan/ez-checker)'s CLI over the ts-conformance protocol (DESIGN.md 3.2). `main.go` is the adapter (Go, standard library only).

For each request it writes the test's files (virtual paths mapped under a fresh directory in its working directory, `/work` in the container) and runs:

```
ez-checker types --json --root <dir> [--no-strict] [--target <es>] -- <files>
```

- Only `.ts`, `.tsx`, `.mts`, `.cts`, `.js`, `.jsx`, `.mjs`, `.cjs` files are named; other files are on disk for imports. Lib files are not written: ez-checker has its own curated globals (`lib = "own"`).
- Options: `strict` maps to `--no-strict` unless it is `true` (ez-checker defaults to strict, tests do not); `target` is passed when ez-checker knows it (`es5` ... `es2023`, `esnext`). Every other option is ignored, which ez-checker cannot do anything with yet.
- ez-checker reports 1-based lines (split at `\n`) and columns counting code points; the adapter maps them to UTF-8 byte offsets exactly as ez-checker's own `LineIndex.offset` does. A query is answered by the outermost expression with exactly its span; with none it is declined with reason `no-node`.
- Types are passed through unchanged; no printing rules.
- No JSON output and exit 1: `parse-error`; any other failure: `crash`.

## Build

`adapters/ez-checker/build.sh docker <work>` builds the adapter and downloads the pinned ez-checker release, which CI's weekly workflow measures. It writes `<work>/adapter` for `--build` and `<work>/checker-version`. When building by hand, check out the exact ez-checker commit pinned in `build.sh`. Without `--checker-version`, the harness records the version pinned in `adapter.toml`. To measure another commit, update `version` there.

```
go build -o <build>/bin/ez-checker-adapter ./adapters/ez-checker      # GOOS=linux CGO_ENABLED=0 for the container
zig build cli -Doptimize=ReleaseFast --prefix <build>                 # in ez-checker; -Dtarget=<arch>-linux-musl for the container
harness run --adapter ez-checker --build <build> --normaliser-impact --out <dir>
```

A published release archive (`ez-checker-<tag>-linux-<arch>.tar.gz`, checked against the release's `SHA256SUMS`) also provides `<build>/bin/ez-checker`.

The container image (`alpine`) only supplies a root file system; both binaries are static.

## Caveats

- ez-checker prints `error` as the type of declared names (`const a = ...` gives `a : error`) in the version measured. That is not declared a placeholder, because tsgo itself can print `error`; it is scored as a wrong answer.
- One ez-checker process per test: a daemon or stdin mode in ez-checker would avoid the start-up cost per test.
