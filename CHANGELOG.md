# Changelog

## Unreleased

- Harness: `internal/runner` passes `go test -race` (CI runs it); a signal between start and `Started` no longer leaks the adapter (`Kill(nil)` reads `cmd.Process` without synchronising with `Start`, a documented benign race); local mode removes a stale command's `HOME` and the `HOME` after a pipe-setup error; cleanup failure logs are quoted and capped; docs for OOM fallback limits, best-effort final `rm`, and containers from older builds (#15).
