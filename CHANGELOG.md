# Changelog

## Unreleased

- A span list line without an id, text or two valid spans is refused at startup. A `reference` or `selfcheck --out` run without `--filter` that fails removes `types/`, `tests/`, `queries/` and `counts.json` from the output directory, and the directory only if the run created it and it is empty; `--filter` runs keep their files. A second run on the same output directory is refused while one holds it (#36).
- The pinned lib files are mounted read-only at `/pinned-lib` in the container sandbox; `fetch` now checks them out (#43).
- `publish-check` requires `summary.json` to hold exactly what `run` writes for its values, refuses unknown status names, negative counts, status counts that do not add up and metrics that contradict each other, and quotes the errors it gets from decoding a file (#43).
- `run` and `publish-check` require a `checker_version` to be a commit or a release tag with a version number. `adapter.toml` gains `cargo_pin`, which ties ezno's `version` to its Cargo pin (#43).
- `publish-check` accepts only a complete run of the pinned inputs: `summary.json` records `lock_sha256`, `config_sha256`, `adapter_sha256`, `inputs_sha256` and `answers_sha256` (the last two recomputed from what the run scored), which are checked against the checkout with the adapter's image, repository and kind. A field name in another letter case and repeated keys are refused. It takes `--lock`, `--config` and `--adapters`; CI runs it on the tsgo run (#15).
- `summary.json` records `checker_version` (`version` in `adapter.toml`, the pin for tsgo, else `run --checker-version`), it is printed with the numbers, and `publish-check` refuses a summary without it (#3).
- No `summary.json` is written once a SIGTERM or SIGINT has arrived, and a signal during a container's `kill` and `rm` waits for them (#15).
- A `.types` file with a section repeated more often than the test case names that file is a parse error (#15).
- Each suite output directory of a baselines tool is its own mount, so it cannot be moved (podman on macOS), and a tool that runs `chmod 000` on it no longer fails the run or leaves the temporary directory (#15).
- `harness run` runs a baselines adapter in the container sandbox, with only the corpus's `tests/` directory and a fresh output directory mounted. The tsrs adapter is corrected to the flags and environment of a real `tsrs-test` build; `adapter.toml` gains `env` and `output_suffix`. The fetch also checks out `tests/lib` (#15).
- `harness publish-check` refuses summaries marked `debug_only`, with an image not pinned by digest, not run in a container, partial or aborted (#15).
- `summary.json` records `selfcheck_passed` and always has `partial` and `aborted`; `publish-check` refuses a failed harness self-check and a missing `debug_only`, `partial` or `aborted` (#15).
- A `.types` file a baselines tool wrote is a parse error over 8 MiB or 200,000 lines, or with a section line over 256 bytes or not printable, which bounds the memory parsing takes (#15).
- A SIGTERM or SIGINT always exits after cleanup has finished, and a baselines tool that removed its own permissions on its output directories no longer leaves the temporary directory behind (#15).
- A `kill` of an already exited container is no longer logged as a cleanup failure (podman) (#15).
- Add the Ezno adapter (release 0.0.23, `harness run --adapter ezno`), built and tested in containers by `adapters/ezno/build.sh`, which CI runs (#2).
- Add the tsgo self-check through the protocol (`harness run --adapter tsgo`), run by CI. At the TypeScript 7.0.2 pin it gives no answer that differs from the reference and leaves unanswered only the 6 entries of the one test the harness does not send; 678 unanchored entries are never sent (#2).
- `// @link` directives are sent as symlinks. Reference parser version 5 uses dumper offsets for 12 more entries. Both reference archive hashes change (#2).
- `stdout_line_bytes` is 16 MiB (was 1 MiB): a reply is one line, and the reference replies of five tests are longer than 1 MiB (#2).
- The span audit covers cases with embedded project configs, `tests/lib` fixtures and `@link` (#2).
- A reference build without `--filter` at the commit the span list was verified at fails if a listed correction matches no record (#34).
- Reference parser version 4 uses verified dumper offsets for 1,696 ambiguous entries, which stay flagged ambiguous. Both reference archive hashes change (#31).
- Reference parser version 3 uses verified dumper offsets for 23 reference spans. Both reference archive hashes change (#31).
- Add a manual Tier 2 span audit for the pinned TypeScript 7.0.2 compiler. It compares rendered baselines byte for byte, checks span nesting, and compares unambiguous Tier 1 anchors (#2).

- Harness: `Sandbox.Start` replaces `cmd.Start` plus `Started`; `Local` and `Container` start the command under their lock, refuse after `Kill(nil)` and record the pid, so `Kill(nil)` never reads `cmd.Process` while `Start` writes it (`startedPid` and its data race are gone); `TestLocalStartKillRace` races `Start` against `Kill(nil)` under `-race`; the container kill test retries `Wait4` on `EINTR` and treats only `ECHILD` as already reaped (#23).
- Harness: `TestContainerKillBeforeStarted` polls up to 1 s for the killed client instead of one `WNOHANG` check; a test that a pipe-setup error kills the command; `startedPid` comment calls its unsynchronised read a documented data race, harmless on the signal path (#17).
- Normaliser shared-name check: hex, octal and binary numeric names, JavaScript number printing (`0.000001`, `1e+21`), ES `\u{...}` escapes, computed names compared after whitespace normalisation, and member names carried through a parenthesised union (#19).
- Normaliser version 2: an intersection of object type literals that share a member name (`{ f(x: string): 1 } & { f(x: number): 2 }`, or the `f: (x) => ...` property form) is no longer sorted, so swapped overloads stop matching (results scored with normaliser v1 and v2 are not directly comparable); `.github/CODEOWNERS` for every path (requests the maintainer's review, does not block merges); DESIGN wording for vendored `.cargo/`, `go mod download` checks, the build output directory open and `docker rm -f`, the stdout cap and `answers-B.zip` (#7).
- Harness: `internal/runner` passes `go test -race` (CI runs it); a signal between start and `Started` no longer leaks the adapter (`Kill(nil)` reads `cmd.Process` without synchronising with `Start`, a documented data race, harmless on the signal path); local mode removes a stale command's `HOME` and the `HOME` after a pipe-setup error; cleanup failure logs are quoted and capped; docs for OOM fallback limits, best-effort final `rm`, and containers from older builds (#15).
