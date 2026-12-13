# Changelog

## Unreleased

- Harness: `TestContainerKillBeforeStarted` polls up to 1 s for the killed client instead of one `WNOHANG` check; a test that a pipe-setup error kills the command; `startedPid` comment calls its unsynchronised read a documented data race, harmless on the signal path (#17).
- Normaliser shared-name check: hex, octal and binary numeric names, JavaScript number printing (`0.000001`, `1e+21`), ES `\u{...}` escapes, computed names compared after whitespace normalisation, and member names carried through a parenthesised union (#19).
- Normaliser version 2: an intersection of object type literals that share a member name (`{ f(x: string): 1 } & { f(x: number): 2 }`, or the `f: (x) => ...` property form) is no longer sorted, so swapped overloads stop matching (results scored with normaliser v1 and v2 are not directly comparable); `.github/CODEOWNERS` for every path (requests the maintainer's review, does not block merges); DESIGN wording for vendored `.cargo/`, `go mod download` checks, the build output directory open and `docker rm -f`, the stdout cap and `answers-B.zip` (#7).
- Harness: `internal/runner` passes `go test -race` (CI runs it); a signal between start and `Started` no longer leaks the adapter (`Kill(nil)` reads `cmd.Process` without synchronising with `Start`, a documented data race, harmless on the signal path); local mode removes a stale command's `HOME` and the `HOME` after a pipe-setup error; cleanup failure logs are quoted and capped; docs for OOM fallback limits, best-effort final `rm`, and containers from older builds (#15).
