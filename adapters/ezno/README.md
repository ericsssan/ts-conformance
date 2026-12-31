# Ezno adapter

Runs the [Ezno](https://github.com/kaleidawave/ezno) checker over the ts-conformance protocol (DESIGN.md 3.2). `src/main.rs` links the checker library; there is no other code between the checker and the harness.

## Pin

Release [0.0.23](https://github.com/kaleidawave/ezno/releases/tag/release%2Fezno-0.0.23) (commit `f270633a`), as published on crates.io: `ezno-checker` 0.0.18 and `ezno-parser` 0.1.7. `Cargo.toml` names the versions exactly and `Cargo.lock` holds the sha256 of every crate. `adapter.toml` names the release as `version` and the checker crate as `cargo_pin`; the adapter is refused when `cargo_pin` is not what `Cargo.toml` and `Cargo.lock` pin, so change all of them together. The lockfile started from the release's own. `build.sh` pins the Rust 1.89.0 image by digest.

## What it does

Each request is checked in a fresh child process, as one run of Ezno's command line is. In it:

- every file that is not a lib file is readable by imports; the `.ts`, `.tsx`, `.mts`, `.cts`, `.js`, `.jsx`, `.mjs` and `.cjs` ones are the entry points, in request order. A symlink is a copy of its target;
- one of those files that Ezno's parser rejects is neither an entry point nor readable: an import of it does not resolve;
- `check_project` runs with Ezno's default options, as its command line does, plus `store_type_mappings`, and Ezno's own definition file (`lib = "own"`). Compiler options of the test are ignored: the library has no counterpart for them;
- a query is answered with the type recorded for an expression with exactly its UTF-8 span, printed by Ezno's printer. There are no placeholders and no printing rules.

A query is declined with:

- `no-node` when no expression is recorded at that span;
- `no-module` when Ezno produced no module for its file;
- `error-type` when the recorded type is Ezno's error type (`TypeId::ERROR_TYPE`), which its printer shows as `any`;
- `print-panic` when the printer panics on the recorded type.

A test is `parse-error` when no entry file gave a module, and `crash` when the checker panics or its process dies. A hang or the memory limit is scored by the harness.

The checker's goals are described in [CHECKERS.md](../../docs/CHECKERS.md#ezno-kaleidawaveezno).

## Build and run

```
adapters/ezno/build.sh docker <work>      # or podman
harness run --adapter ezno --build <work>/adapter --normaliser-impact --out <dir>
```

`build.sh` fetches the crates in one container and compiles, tests and links in another with no network (DESIGN.md 3.2, Build). Nothing it downloads runs on the host. CI runs `build.sh` (`.github/workflows/ci.yml`, job `ezno`); it does not run the adapter over the corpus.
