# harness

The ts-conformance harness (DESIGN.md 5.1). Written in Go, standard library only.

**Why Go.** DESIGN.md 5.1 asks for no runtime beyond what GitHub Actions images provide, deterministic output and streaming. Go is preinstalled on the runner images (and pinned here through `go.mod` and `actions/setup-go`), builds one static binary, and has no dependency tree to fetch or review. It is also the language of tsgo itself: the tier 2 span dumper (DESIGN.md 2.2) has to be a Go file built inside a checkout of the pin, and the tier 1 parser ports tsgo's baseline writer and test-case splitter (Go `regexp` semantics included) line for line, which is easiest to keep faithful in the same language.

## Commands

```
harness fetch
harness reference --out DIR [--filter GLOB]
harness selfcheck [--out DIR] [--filter GLOB]
harness archive --out DIR
harness verify [--inputs FILE] [--answers FILE]
```

Every command first loads and validates `corpus.lock` and `harness.toml` (`--lock`, `--config` to point elsewhere).

- `fetch` checks out the pin from `corpus.lock` into `$TS_CONFORMANCE_CACHE`, else `$XDG_CACHE_HOME/ts-conformance`, else `~/.cache/ts-conformance`: one directory per commit, each a depth-1, blobless fetch of exactly that commit with a sparse checkout of only the `.types` and `.errors.txt` baselines and the test-case directories of the pinned suites. For the `submodule` layout (v7.0.x) the test cases come from the `tsc/_submodules/TypeScript` gitlink commit, which is checked against `submodule_commit` in the lock; for the `promoted` layout (v7.1 and later) they are in the same checkout. A finished checkout is stamped and reused.
- `reference` writes, per baseline variant, `DIR/types/<suite>/<variant>.jsonl` (one record per entry, DESIGN.md 2.3), `DIR/tests/<suite>/<variant>.json` (the test's files and the variant's options, what an adapter is sent) and `DIR/queries/<suite>/<variant>.jsonl` (the records without types), plus `DIR/counts.json`.
- `selfcheck` builds the reference, reads every JSONL file back, and scores each record against its own type; the constant `any` row (DESIGN.md 4.4) is scored in the same pass. Every entry that would be sent to a checker must match exactly and normalised, and the counts must stay within the `selfcheck_*` limits in `corpus.lock`, which are tied to `typescript_commit`: moving the pin without re-measuring them fails to load. This checks the parser and the scorer only (DESIGN.md 4.4). Nothing is written unless `--out` is given.
- `archive` builds `DIR/inputs.tar.gz` (`tests/` and `queries/`, no types) and `DIR/answers.tar.gz` (`types/`) in one pass and prints their sha256 for `corpus.lock`. Each is a gzip tar of regular files with fixed metadata in a fixed order, ending in `manifest.json` (pin, parser version, sha256 of every other file; the inputs manifest also lists the pin's lib files, the answers manifest the counts). The bytes are deterministic for one Go version.
- `verify` hashes each archive and compares it with `inputs_sha256` / `answers_sha256` in `corpus.lock` first; only then does it read the archive (regular files, clean unique names, size caps) and check the manifest against it. A manifest never vouches for its own archive.

`--filter` restricts to baseline files matching a glob, for debugging; counts are then partial, and a filtered self-check never passes (it exits non-zero with "partial run").

## Test inputs

- Options per variant follow the runner's `extractCompilerSettings` and `GetFileBasedTestConfigurations`: every `// @name: value` (names lower-cased, one trailing `;` dropped), with the options named in the variant (`foo(strict=true,target=es2015)`) set to the variant's values. A variant value the test does not list (or cover with `*`) is counted as `variant_mismatch` and fails the self-check. Values are sent as written; `filename`, `symlink` and `link` are file directives, not options.
- Files are sent by absolute virtual path, rooted at `/.src` or `// @currentDirectory`; a later file with the same path replaces the earlier one, as in the runner's map. `// @symlink` links are listed separately.
- A test whose file, symlink or directory name has a `..` segment, a NUL byte or a backslash is written with status `invalid-path` and no files (DESIGN.md 3.2).
- Lib files: the inputs manifest lists every `tsc/internal/bundled/libs/*.d.ts` at the pin with its git blob id, read from the pinned tree (no blob fetch). The runner mounts them from the pin.

## Configuration

`harness.toml` at the repository root holds the harness-wide limits and ref policy (DESIGN.md 3.1, 3.2): per-test timeout, memory, disk, stdout and per-line caps, stderr cap, process count, local worker cap, and the ref policy with its fallback. Every key is required and range-checked; unknown keys are refused.

## Cache hardening

Before any git call on a reused checkout the harness refuses a `.git/config` or `config.worktree` that sets filter or diff drivers, `include`/`includeIf`, command-valued `core.*` settings and similar keys, or an origin other than TypeScript's. `git status` runs with `--ignored`, so a file dropped under an ignored path is caught. git runs with no `GIT_*` variable from the caller's environment. A symlinked cache root is refused as such; group or other write on the root is refused, read is allowed (the corpus is public).

## Tier 1 parsing

- Test cases are decoded as tsgo's VFS does (UTF-16 by BOM, UTF-8 BOM dropped) and split into files as tsgo's runner does (`// @name: value` directives removed, `@filename` starts a file, lines joined with `\n`, leading blank lines dropped). Relative file names are rooted at `/.src`, which is what the runner uses at the pin.
- Each `=== file ===` section is aligned line by line with the file's ECMAScript lines (the writer may insert one blank line before a chunk of source), which gives each entry its zero-based line.
- Split and anchoring follow DESIGN.md 2.2: every ` : ` is tried, a split fits when its left side matches the source at a token boundary on the entry's line (line breaks removed), the longest fitting split wins and more than one fit is `ambiguous_split`; entries with the same line and text take candidates in order, with `ambiguous_anchor` and `unanchored` when the counts differ.
- Entries with empty text are zero-width nodes from error recovery and are always `unanchored` (`empty_text` in the counts).

## Packages

| Package | Does |
| --- | --- |
| `internal/minitoml` | the TOML subset `corpus.lock` and `harness.toml` use |
| `internal/lock` | reads and validates `corpus.lock` |
| `internal/config` | reads and validates `harness.toml` |
| `internal/archive` | deterministic reference archives, checked against `corpus.lock` |
| `internal/corpus` | fetches the pin, knows both layouts |
| `internal/testcase` | decodes and splits test cases |
| `internal/reference` | `.types` parsing, alignment, anchoring, JSONL |
| `internal/normalise` | the normaliser of DESIGN.md 4.2, with its test tables |
| `internal/score` | coverage, exact, normalised, unambiguous-only and no-error-test metrics; result-id rules; constant `any` row |
