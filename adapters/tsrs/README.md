# tsrs adapter

[tsrs](https://github.com/oxc-project/tsrs) (a Rust port of the TypeScript 7 checker) ships a test runner, `tsrs-test`, that writes `.types` output in the upstream format (CHECKERS.md). This adapter has no code of its own: it is a `baselines` adapter (`adapter.toml`), so the harness runs `tsrs-test` once over the pinned tests in the container sandbox, checks its output tree, parses each `.types` file with the reference parser against the same test case, and answers each reference entry with tsrs's entry for the same file, line, text and text anchor.

```
# adapter.toml pins the version recorded
harness run --adapter tsrs --build <dir with bin/tsrs-test> --normaliser-impact --out <dir>
harness run --adapter tsrs --baselines <dir of <suite>/<variant>.types> --normaliser-impact --out <dir>
```

`tsrs-test run` compares with tsgo's baselines and writes `<variant>.types.actual` only for a test whose output differs. The container gets the corpus's `tests/` directory and no baselines, so it writes every test's output and cannot read the expected answers. It exits 1 for the same reason.

## Build

No release ships `tsrs-test`. `adapters/tsrs/build.sh docker <work>` builds it from the pinned release in containers and writes `<work>/adapter` for `--build` and `<work>/checker-version`. When building by hand, check out the exact tsrs commit pinned in `build.sh`. Without `--checker-version`, the harness records the version pinned in `adapter.toml`. The build needs the toolchain in the release's `rust-toolchain.toml` plus `cmake`, on Debian bookworm (the run image). `tsrs-test` also reads `testdata/known-differences.txt` under the directory it was compiled in; `build.sh` compiles under `/adapter/src` and puts an empty one there:

```
cargo fetch --locked                                                     # with network
cargo build --offline --locked --release -p tsrs_testrunner --bin tsrs-test   # without
```

The flags and environment variables in `adapter.toml` were checked against tag `v7.1.0` (commit `a65767fabed748f84e7293abfa4c853a02f560be`).

## Caveats

- Missing output counts as `crash`.
- tsrs `v7.1.0` follows a later TypeScript than the current pin, so some mismatches are version skew (DESIGN.md 3.4).
