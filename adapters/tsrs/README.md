# tsrs adapter

[tsrs](https://github.com/oxc-project/tsrs) (a Rust port of the TypeScript 7 checker) ships a test runner, `tsrs-test`, that writes `.types` baselines in the upstream format (CHECKERS.md). This adapter has no code of its own: it is a `baselines` adapter (`adapter.toml`), so the harness runs `tsrs-test` once over the pinned tests, checks its output tree, parses each `.types` file with the reference parser against the same test case, and answers each reference entry with tsrs's entry for the same file, line, text and text anchor.

```
harness run --adapter tsrs --sandbox local --build <dir with bin/tsrs-test> --out <dir>
harness run --adapter tsrs --baselines <dir tsrs-test wrote> --out <dir>
```

Status: written and tested against fixtures only (`TestBaselinesAdapter`); tsrs was not installed where this was written, so the `tsrs-test` flags in `adapter.toml` are from its documentation and not yet confirmed, and running it in the container sandbox is not wired up yet (local mode or `--baselines`). Missing `.types` files count as `crash`, so a wrong flag shows up as zero coverage, not as wrong numbers.

When tsrs pins a different TypeScript commit than ts-conformance, some mismatches are version skew (DESIGN.md 3.4).
