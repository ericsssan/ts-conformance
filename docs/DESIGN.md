# ts-conformance design

Status: design. Nothing described here is built yet. The research behind it, including how each checker can be reached, is in [CHECKERS.md](CHECKERS.md).

## 1. Goal

Several projects reimplement the TypeScript type checker. None of them publishes, on a common footing, how often it agrees with TypeScript. ts-conformance is a neutral harness that asks every checker the same question about the same corpus, and a static site that shows the answers, refreshed weekly.

The question is narrow on purpose: **for each expression in TypeScript's own test corpus, does the checker give it the same type that TypeScript 7 displays?**

Non-goals:

- Diagnostics (errors and their positions). Several projects already track these, and they are a different question. They may be added later as a separate track.
- Performance. Speed and memory comparisons need controlled hardware and are out of scope.
- A single score that ranks projects. The site reports several metrics side by side, with context on what each checker is built to do.

## 2. Reference data

### 2.1 Source

The reference is TypeScript 7 (the Go compiler, "tsgo"), which now lives in `microsoft/TypeScript` under `tsc/`. Its compiler test runner writes a `.types` baseline for each test case: every expression, identifier and declaration name, with the type printed by the checker. The baselines are committed to the repository, so the reference can be read without running anything. CHECKERS.md describes exactly which nodes the walker visits and how it prints types.

### 2.2 Two tiers

**Tier 1, parsed baselines (M1).** The harness reads the committed `.types` files at the pinned tag and turns each entry into a record. This needs no Go toolchain and no corpus run, and uses exactly the data the TypeScript team reviews.

Parsing has two known weak points, both measured and reported rather than hidden:

- *Splitting.* tsgo baselines have no underline line, and both the expression and the type can contain ` : `. The harness tries each ` : ` split point and keeps the one whose left side equals the source text starting at some column of the entry's line (line breaks removed, as the walker does). If more than one split fits, the entry is marked ambiguous.
- *Anchoring.* An entry has a line but no column. The harness, not the adapter, turns every entry into an exact span before any adapter sees it, by this rule:
  1. Take the source of the entry's file from the start of the entry's line, with line breaks removed (as the walker does), keeping a map back to byte offsets in the original file.
  2. List every column on that line where this text starts with the entry's expression text and the match starts and ends on a token boundary: the character before the start and the character after the end must not continue an identifier or number that the match begins or ends with (so `a` does not match inside `ab` or `ba`). Each candidate gives a span `start..end` in the original file. Without this check, about 3.3% of anchors in a sample landed inside identifiers.
  3. Entries on the same line with the same text are matched to candidates in order: the walker visits nodes in source order (pre-order), so the nth such entry takes the nth candidate.
  4. If the number of candidates equals the number of such entries, the entries are anchored. If it differs, the entries are still anchored by rule 3 as far as candidates go and flagged `ambiguous_anchor`; any left without a candidate are flagged `unanchored`.

Unanchored entries are not sent to any adapter and count as no answer for every checker alike. Ambiguous and unanchored entries stay in the denominator, are counted in the report, and are left out of the unambiguous-only metrics (4.1) so readers can see how large the effect is.

At the 7.0.2 pin, reference records use verified dumper offsets for 25 entries where text matching lost trailing JSX line breaks or picked a repeated word from a comment, and for 1,706 ambiguous entries where the text anchor differs from the dumper. The ambiguous entries keep their flag, so they stay out of the unambiguous-only metrics. The offset comparison provides no independent check for any of these entries because their reference offsets come from the dumper. Baselines adapters match them by their original text anchors. Ambiguous entries in cases the dumper audit skips or reports as mismatched keep their text anchor. A full reference build fails if a listed span matches no record.

**Tier 2, span dump (required for M2).** The [span dumper](../tools/span-dumper/README.md) builds inside a checkout of the pinned compiler. Its `walker.patch` adds byte offsets and node kind to the existing baseline walker. The dump uses full virtual paths and begins each file with a section record:

```json
{"test":"compiler/foo(strict=true)","file":"/.src/foo.ts","section":true}
{"test":"compiler/foo(strict=true)","file":"/.src/foo.ts","start":120,"end":132,"line":7,"kind":"CallExpression","text":"foo([{a:0}])","type":"string"}
```

The dump uses one-based lines. Reference records in section 2.3 use zero-based lines. Empty parser recovery entries carry a line without a span.

The verifier renders the dump back into `.types` text and compares it byte for byte with the committed baselines at the same commit. This checks the rendered source, expression and type text, order, and formatting. Baseline bytes cannot establish node kinds or distinguish which occurrence of identical text on the same line a span points to. The delimiter ` : ` can also occur within an expression or type, so different splits can render to the same bytes. The verifier checks span nesting and compares offsets wherever the reference yields an unambiguous span. A dump that fails rendering, byte comparison, or the span audit is rejected for that case and counted as a mismatch.

The Go file uses `internal/` packages, so it can break when TypeScript refactors. That is the cost of exact spans; keeping tier 1 working means a broken dumper never blocks a run.

### 2.3 Record format

The reference for one pin is a set of JSON Lines files, one per test variant, plus the test inputs:

```
reference/<pin>/
  manifest.json         # pin, commit, counts, sha256 of every file, parser/dumper version
  tests/<suite>/<name>.json      # inputs: files, compiler options, lib set (see 3.2)
  types/<suite>/<name>.jsonl     # one record per entry
```

Each record:

| Field | Meaning |
| --- | --- |
| `id` | Stable within a pin: `<suite>/<variant>#<file>#<ordinal>` |
| `file` | File name within the test (multi-file tests have several) |
| `line` | Zero-based line of the node start |
| `start`, `end` | UTF-8 byte offsets into the file text (tier 2; tier 1 fills them when anchoring succeeds) |
| `kind` | Node kind (tier 2 only) |
| `text` | Expression text as in the baseline |
| `type` | Type string as printed by tsgo |
| `flags` | `ambiguous_split`, `ambiguous_anchor`, `unanchored`, `in_error_test` |

The reference is published as a release asset of this repository, one archive per pin, in two parts: an *inputs* archive (`tests/` plus the query list: ids, files, spans, expression text, no types) and an *answers* archive (`types/`). Only the trusted aggregate job ever handles the answers archive (5.2).

The trusted values are `inputs_sha256` and `answers_sha256` in `corpus.lock` (2.5), which only change through a reviewed pull request. Consumers hash each downloaded archive and compare it with its value; the `manifest.json` inside each archive is then checked against the archive, never the other way round. A manifest cannot vouch for the archive it ships in.

### 2.4 Sharing with ez-checker

ez-checker issue #50 moves ez-checker's own oracle from tsc 6 to tsgo baselines. Both projects need the same thing: a parsed, pinned set of tsgo types. The plan is that ts-conformance produces it and ez-checker consumes it:

- ez-checker's oracle reads `reference/<pin>/types/**.jsonl` instead of parsing `.types` files, and records the pin and the same `answers_sha256` (and `inputs_sha256`, if it reads the inputs) as ts-conformance's `corpus.lock` in its `oracle/baseline.lock`, so both projects trust one committed hash.
- The split and anchoring rules live in one place (this repository), so a parser fix benefits both and the two projects cannot drift apart on what "the reference" is.
- ez-checker keeps its own ratchet and floors. ts-conformance publishes numbers; it does not gate anyone's CI.
- During the transition ez-checker can report tsc 6 and tsgo numbers side by side, as issue #50 asks. The list of tsc 6 vs tsgo differences comes from TypeScript's own `submoduleAccepted.txt` and from the tsc 6 reference row (section 4.4).

The reference format must not encode anything ez-checker-specific. Any checker's own CI can use it the same way.

### 2.5 Corpus pinning

`corpus.lock` at the repository root records:

```toml
typescript_tag    = "v7.1.x"   # a release tag, never a branch
typescript_commit = "<40-hex>"
layout            = "promoted"  # or "submodule" for v7.0.x, see CHECKERS.md
suites            = ["compiler", "conformance"]
inputs_sha256     = "<sha256 of the inputs archive>"   # tests and queries, no types
answers_sha256    = "<sha256 of the answers archive>"  # types; trusted job only
```

Rules:

- The pin moves only by pull request, and only to a TypeScript release tag (beta and RC tags allowed, stable preferred).
- A pin change PR includes a report of what changed: tests added and removed, and entries whose type string changed between the two pins.
- Every published result names the pin it was scored against. History charts mark pin changes, so a jump caused by the reference is not read as a checker improving or regressing.

## 3. Adapters

### 3.1 Shape

Each checker is driven by an adapter: an executable that speaks a small JSON protocol over stdin and stdout. Any language works. Adapters live in `adapters/<checker>/` in this repository, with:

```
adapters/<checker>/
  adapter.toml   # repo, ref policy, toolchain, build command, run command, limits, maintainers, scope
  README.md      # what the adapter does, what the checker cannot do, known caveats
  ...            # adapter source if the checker has no suitable entry point of its own
```

`adapter.toml` example:

```toml
name        = "example-checker"
repository  = "https://github.com/owner/example-checker"
toolchain   = { name = "rust", version = "1.89.0", url = "https://...", sha256 = "<64-hex>" }
build       = "cargo build --release -j 4"
run         = "target/release/example-checker-adapter"
lib         = "typescript"         # or "own" if it ships its own lib definitions
scope       = "..."                # the checker's own stated scope, one line
maintainers = ["@handle"]          # people who reviewed the adapter
# exceptions = { ... }             # only at the checker maintainers' request, with a link to it
```

Limits and the ref policy are harness-wide, in `harness.toml`, and the same for every checker:

- per-test timeout 30 s, memory 4 GB, adapter disk 1 GB, stdout 64 MB per test and 16 MB per JSON line (a reply is one line with every result of a test; the largest tsgo reply is about 6 MB), stderr 1 MB per test (the rest is dropped);
- ref policy: the checker's latest tagged release; a checker with no releases is tracked at its default-branch HEAD at run time. The resolved commit is always recorded.

An adapter may override a limit or the ref policy only when that checker's own maintainers ask for it. The exception, with a link to the request, is listed on the checker's page.

### 3.2 Protocol

The harness starts the adapter once and sends one request per test variant, as one JSON line:

```json
{
  "test": "compiler/foo(strict=true)",
  "options": {"strict": true, "target": "es2015", "jsx": null, "module": null, "noLib": false, "lib": ["es5"]},
  "files": [{"name": "/foo.ts", "text": "..."}, {"name": "/lib/lib.es5.d.ts", "lib": true}],
  "queries": [{"id": "...", "file": "/foo.ts", "start": 120, "end": 131, "line": 7, "text": "foo([{a:0}])"}]
}
```

- `files` are the test's own files as written in the test case after directive extraction, not text reconstructed from the baseline. Lib files are marked `lib`; the pinned commit's lib files are mounted read-only at `/pinned-lib`.
- File names are virtual POSIX paths rooted at `/` of the test's own project. Test cases may name files absolutely (209 tests use `// @filename: /node_modules/...`); relative names are made absolute under `/`. (tsgo's own runner appears to root relative names under `/.src/`; this is not yet verified against the pinned source and is checked in M1. If it holds, the harness uses the same root so that file names in types and module paths match.) The harness rejects any name with a `..` segment, a NUL byte or a backslash, and skips that test as `invalid-path` (counted). An adapter that needs real files maps `/` to its empty working directory and never writes outside it.
- `options` are the compiler options from the test's `// @option` comments for this variant.
- `queries` are the reference entries for the test, each with an exact span computed by the harness (2.2). The adapter does not need its own walker or any matching rule; it finds the node with exactly that span and reports its type. Queries never contain the reference type.

The adapter replies with one JSON line:

```json
{"test": "compiler/foo(strict=true)", "status": "ok",
 "results": [{"id": "...", "type": "string"}, {"id": "...", "type": null, "reason": "unsupported"}]}
```

- `type: null` means the checker declined: it has no answer for that node. `reason` is free text (`unsupported`, `no-node`, `unknown`) and is shown in drill-downs.
- The harness rejects a repeated `results` field or an array with more results than sent queries during decoding. An id that was queried but is missing from the reply counts as declined with reason `missing`. A reply that repeats an id or contains an id that was not queried for this test is a protocol error. The whole test is scored as no answers with status `protocol-error`.
- An adapter declares in `adapter.toml` any placeholder strings its checker prints when it does not know a type (for example `unknown` used as "gave up"). The harness treats those as `null` for coverage. A placeholder that is also a real answer for some expressions must not be declared; the checker's results then count as given.
- `status` other than `ok` (`crash`, `parse-error`, `unsupported-options`) means no results for that test. The harness adds its own statuses: `timeout`, `oom`, `output-limit`, `protocol-error`, `invalid-path`.
- When the runner detects a timeout, OOM kill or stdout limit, it kills the adapter, scores the test as no answers with the corresponding status, and restarts the adapter for the next test if the run continues.

Limits are enforced from outside the adapter; an adapter's own settings are never trusted for this. On the Linux CI runners the adapter runs in a container started by the harness, which gives each limit a named mechanism:

- **What it can see.** The container's filesystem is read-only. Mounted are the adapter and checker build (read-only), the pinned lib files (read-only), and an empty working directory. The reference answers are never mounted, and the answers archive is not on the checker runner at all (5.2). The adapter learns about a test only from its request.
- **Network.** `docker run --network none`: no network interfaces except loopback. (Running without Docker, the equivalent is `unshare --net` around the adapter.)
- **Kill.** The container is its own cgroup v2 group. On timeout the harness kills the whole cgroup (`docker kill`, which uses the cgroup; `cgroup.kill` when run without Docker), so processes that `setsid` or double-fork out of the process group die too. `--pids-limit 512` caps process count.
- **Memory.** `--memory 4g --memory-swap 4g` (cgroup `memory.max`). An OOM kill is scored as `oom`.
- **Disk.** The working directory is a size-limited tmpfs (`--tmpfs /work:size=1g`). A full tmpfs causes writes to fail inside the adapter. If the adapter exits before sending a complete reply and the runner sees the resulting I/O error, the harness counts one test as `crash`, records no answers with reason `crash` for each query, and cleans up the adapter. If the reply deadline fires first, the status is `timeout`. In either case a runtime `OOMKilled` report or a rise in the cgroup's `oom_kill` counter during the request takes precedence and the status is `oom`. A complete reply is scored by the usual protocol rules. The runner does not emit a separate `disk-limit` status.
- **Output.** The harness reads stdout itself and stops at the byte and line-length caps (`output-limit`): it then kills the container (or the local process group) rather than draining further output; stderr is kept up to its cap for the log and otherwise discarded.
- **Privileges.** Non-root user, `--cap-drop ALL`, `--security-opt no-new-privileges`.

**Build.** The build is sandboxed too, in two steps. A fetch step clones the checker at the resolved commit, downloads the pinned toolchain, and fetches dependencies from the checker's lockfile (`cargo fetch`, `go mod download`, `npm ci --ignore-scripts`, `zig fetch`). The fetch step is meant to run no checker code, but it is not a full code-execution boundary: it has the network on, and repo-level tool config can still name commands to run (a `.cargo/config.toml` `credential-provider`, or a project `.npmrc` `git=<path>` that npm runs for git dependencies even with `--ignore-scripts`). So the fetch step runs in its own container that holds nothing worth stealing (no secrets, no token, no harness checkout, no docker socket), and the harness overrides repo-level tool config. Cargo: the checkout goes under a harness-created path with no `.cargo/` in any parent directory, the harness deletes every `.cargo/` directory at any depth in the source tree outside the vendor directory before fetching (vendored crates keep theirs, because their `.cargo-checksum.json` lists their files; the checkout root and its parents must still have none), cargo runs from the checkout root, and the harness's registry and credential settings are passed as `cargo --config` arguments (a project `.cargo/config.toml` takes precedence over `$CARGO_HOME/config.toml`, so a harness-owned `CARGO_HOME` alone would not override it). Go: the harness sets `GOTOOLCHAIN=local` and `GOWORK=off` for both steps; the fetch step runs `go mod download` with `GOSUMDB` on, `GONOSUMDB`, `GOPRIVATE` and `GOINSECURE` unset and `GOFLAGS` empty, and checks every module against the committed `go.sum` and the checksum database (`go mod download` ignores `-mod`, so `GOFLAGS=-mod=readonly` would protect nothing there), and the build step with `-mod=readonly` (or `-mod=vendor` if the adapter vendors) plus `GOPROXY=off`. With `GOTOOLCHAIN=local`, a `go.mod` that needs a newer Go than the pinned toolchain fails the build; the pin in `adapter.toml` must then be bumped. npm: runs with `--registry` passed explicitly, `--userconfig` pointing at a harness-owned file, and `npm_config_git` set in the environment, so a project `.npmrc` cannot choose the registry or the git binary. Other tools get the same treatment as adapters add them. The build step then runs with `--network none`, so build scripts cannot download anything, including the answers. A checker whose build needs the network after the fetch step is not supported until its adapter vendors what it needs. The build container mounts only the checker source, the fetched dependencies and toolchain, and a fresh, empty, harness-owned output directory (bind-mounted, and the only writable path apart from scratch tmpfs); never the harness checkout, the runner workspace or the docker socket. It gets the same flags as the run sandbox: non-root user, `--cap-drop ALL`, `--security-opt no-new-privileges`, `--pids-limit`, the memory cap and a size-limited tmpfs for scratch space (a tmpfs is discarded when the container exits, so nothing in it survives). After the build container exits, the harness runs `docker rm -f` on it, so no process of it can still be writing, then opens the output directory itself, a harness-created path under a parent only the harness can write, with `open(O_DIRECTORY|O_NOFOLLOW)`, and reads each file with `openat(dirfd, name, O_NOFOLLOW|O_NONBLOCK)`, then calls `fstat` on that same fd and accepts the file only if it is a regular file (`S_ISREG`) with a link count of 1; anything else (symlinks, hardlinks, devices, FIFOs, directories) is rejected. Only those files are passed into the run container (5.2, Job 1). Fetched dependencies are third-party code too and can carry stashed answers; that is covered by review, not by the sandbox (3.3).

"No runner environment" for the fetch, build and run containers holds only because the harness passes no `-e` or `--env-file` through from the runner and mounts no part of the runner workspace; each container gets only the variables the harness names.

Local runs on machines without Docker apply the timeout and output caps only, and the result says so; they are for debugging, not publication.

Offsets in the protocol are UTF-8 byte offsets into the file text as sent. tsgo itself appears to use UTF-8 byte offsets internally (UTF-16 is what tsc 6 and LSP use); to verify against the pinned source in M1. Either way the harness converts, so adapters only ever see UTF-8 byte offsets.

### 3.3 Trust boundary

Adapters and the checkers they build are third-party code. ts-conformance runs them, but does not trust them or anything they produce:

- they run only in checker jobs, which have no secrets and `permissions: contents: read`, and the harness never gives these jobs the answers archive (5.2). This does not keep the answers from them: the answers archive is a public release asset and tsgo's `.types` baselines are public upstream, so a build step can download them or a checker can embed them. Withholding the archive only stops accidental use;
- the offline build (3.2) only stops a checker from fetching the answers at build time. Embedding them, in the checker repository, in any dependency, in prebuilt binaries or in the pinned toolchain, is caught only by review of adapters before merge and on every change (3.4, 7) and by the flag on suspiciously high exact scores (4.1);
- at run time they are sandboxed as in 3.2: no network, no view of anything but their request, the lib files and an empty working directory;
- their output is data that the publish job validates and the site escapes (5.2, 6);
- they share no caches with the harness or the publish job.

This applies equally to ez-checker's adapter.

### 3.4 Fairness rules for adapters

- Every adapter is scored on the same pinned tests under the same reference and scoring rules (exceptions only at a checker's own maintainers' request, 3.1). Protocol adapters receive the files and options per test, with per-test limits. Baselines adapters receive the test tree and run under corpus-wide harness limits, with per-test limits set by the runner's flags.
- Adapters may only translate. They may not rewrite a checker's type output toward tsgo's beyond what the shared normaliser (4.2) does for everyone. A printer that maps a checker's internal representation to TypeScript syntax is allowed when the checker has no printer of its own; its rules are listed in the adapter README.
- Third-party checkers are included without inviting their maintainers first. Maintainers are welcome to review or write their adapter at any time, and are listed in `adapter.toml` when they do. Maintainers and users can criticise, correct or ask for changes through an issue or pull request, and maintainers can ask for their checker to be removed.
- A checker that follows a different TypeScript version than ts-conformance is still scored against ts-conformance's pin. The site shows the corpus pin and the checker version measured.
- Publication requires the measured checker's release tag or commit in the run summary's `checker_version`. The harness uses `version` in `adapter.toml` for a pinned checker, `corpus.lock` for the tsgo reference row, or the version supplied by the build for an unpinned checker. The site shows the measured version with the result.

## 4. Metrics

### 4.1 Definitions

For a checker and a pin, let **N** be the number of reference entries in scope. The denominator is always N: entries are never dropped because the checker crashed, timed out, did not parse a file, or could not find the node.

| Metric | Numerator | Says |
| --- | --- | --- |
| **Coverage** | entries with a non-null type | how much of the corpus the checker answers at all |
| **Exact match** | entries where the type string is byte-equal to tsgo's | agreement on what TypeScript displays |
| **Normalised match** | entries equal after the shared normaliser (4.2) is applied to both sides | agreement on the type, ignoring printing differences that do not change meaning |

Also reported, but not headline metrics:

- **Wrong**: covered minus normalised match. A confident, different answer.
- **Precision**: normalised match / covered. How often an answer is right when one is given. Shown so a checker that answers few expressions correctly is not hidden by low coverage, and one that answers everything is not flattered by high coverage. Undefined (shown as "n/a") when coverage is 0. Always shown next to the count of declined entries (`null` answers, including `missing`).
- Counts of tests by status: `ok`, `crash`, `parse-error`, `unsupported-options`, `timeout`, `oom`, `output-limit`, `protocol-error`, `invalid-path`.
- Counts of ambiguous and unanchored reference entries (tier 1 only).
- **Matches on `any`, `unknown` and `never` reference types**, as a separate count. A checker that falls back to `any` when it gives up would otherwise collect matches wherever tsgo also prints `any` (common in tests with errors).
- **Error tests.** Entries from tests that have an error baseline (`in_error_test`) are scored like any other, and every metric is also shown with them left out. In those tests tsgo's types reflect error recovery, and `any` is printed differently (CHECKERS.md).
- **Unambiguous-only metrics.** Next to every headline number, the same metric with ambiguous entries removed from numerator and denominator. The tier 1 parser picks the split and the text anchor of ambiguous entries by fixed rules (2.2), written by the ez-checker maintainer, and some of these entries take the dumper's span instead; showing both numbers lets readers check that these choices favour no checker. Those entries keep their ambiguous flag, so the two numbers stay different.
- **High-score flag.** Because the answers are public (3.3, 8), a checker could embed them. A row is flagged for review when its exact match on the unambiguous entries exceeds the tsc 6 reference row, or when it rises by more than 10 points in one week without a pin change. A flag is shown on the site next to the row until a reviewer has looked at the checker's change and recorded the outcome; it is a prompt to look, not a finding. Checkers that embed typescript-go itself (tsgolint) are expected to score above tsc 6; they are exempt from the tsc 6 comparison only when listed in a reviewed exemptions file (`exemptions.toml`), each entry tied to the checker's pin or major version. An exemption lapses and is re-reviewed when the checker's ref policy or major version changes, and at least yearly. The weekly-jump rule always applies.

### 4.2 The normaliser

One normaliser, versioned (`normaliser_version` in every result), applied identically to tsgo's string and the checker's string. Runs with `--normaliser-impact` record the number of entries each rule turns from mismatch into match for the checker. The checker page displays these counts.

The normaliser works on tokens, not characters. It first tokenises the type string: string literals (`'...'`, `"..."`, with escapes), template literal types (`` `...${...}...` ``, with nested types inside `${}` tokenised recursively), numeric literals, identifiers and keywords, and punctuation. Text inside string literals and the literal parts of template literals is never changed by any rule.

Initial rules:

1. Collapse runs of whitespace between tokens to one space; trim. Whitespace inside string and template literals is kept.
2. Sort the members of a union or intersection, recursively, using the grammar below. Rationale: member order depends on type creation order, which differs between implementations without changing the type.
3. Treat `;` and `,` as the same separator between members of an object type literal (tokens, not literal text), and drop a trailing one.

Impact attribution checks only the entries that match under the full normaliser
and differ as exact strings. It compares the two forms after each cumulative
stage and gives one count to the first stage where they agree.

1. `whitespace` applies the existing spacing rules, including the whitespace
   fallback outside the grammar, while preserving member order and separators.
2. `member_order` also sorts union and intersection members where the grammar
   permits it and drops leading `|` and `&` in type positions.
3. `separators` uses the full normal form. This includes canonicalising object
   and mapped type separators and dropping optional trailing commas in tuples
   and parameter lists.

For example, `B|A` and `A | B` first agree at `member_order`. When the same type
appears in an object member and the object separators also differ, the match is
credited to `separators`. The counts depend on this stage order. They describe
incremental impact, with one count per entry even when rules overlap.

Union and intersection grammar for rule 2. A *type position* is one of: the whole string; each comma-separated element inside `<...>` (type arguments), `[...]` (tuple elements) and `(...)` (a parenthesised type is one position; a parameter list has one position per parameter); a `{...}` member's type; a function or constructor type's return type after `=>`; each of the four parts of a conditional type `C extends E ? T : F`; the constraint and the default of a type parameter; each `${...}` inside a template literal type; a mapped type's key constraint, `as` clause and value type.

- **Commas.** At bracket depth 0 of a `<...>`, `[...]` or parameter list, `,` ends one type position and starts the next. Union members never span a comma, so `Map<B | A, C>` is `Map` applied to the two positions `B | A` and `C`.
- **Names are not types.** In a parameter (`x: T`, `x?: T`, `...x: T`), a named tuple member (`x: T`) and an object member (`x: T`, `x(): T`, `[k: K]: T`), the name and its `?` or `...` are kept as they are and only the part after `:` is a type position.
- **Type parameters.** In a type parameter list (`<T extends A | B = C | D>`), the name, `extends` and `=` are kept as they are; only the constraint after `extends` and the default after `=` are type positions, each ending at the next `=`, `,` or `>` at depth 0. So `<T extends A | B = C | D>` sorts `A | B` and `C | D` separately and never moves `T`.
- **Parameter lists.** A `(...)` immediately followed by `=>` (or preceded by `new` and followed by `=>`) is a parameter list, not a parenthesised type: each parameter is its own position and their order is kept.
- **Template literal types.** A template literal type is one token like a string literal; its literal parts are never changed and each `${...}` is a type position, normalised recursively.
- **Type predicates.** `x is` and `asserts x is` are a prefix of the return type position: they are kept as they are and the type after `is` is the position. `asserts x` alone has no type position.
- **Mapped types.** In `{ [K in A | B]: T }` and `{ [K in A | B as N]: T }`, `K` and `in` are kept; the constraint after `in`, the `as` clause and the value type `T` are separate type positions. Modifiers (`readonly`, `+`, `-`, `?`) are kept as they are.
- **Conditional types.** `extends`, `?` and `:` of a conditional type bind looser than `|` and `&`: a `|` in the check, extends, true or false part belongs to that part. The parts are found at bracket depth 0 by matching each `?` with its `:`, nesting to the right.
- **Prefix operators.** `keyof`, `typeof`, `readonly`, `unique` and `infer` apply only to their operand: the next primary type with its postfix `[]` or `[K]`, not the rest of the union. So `keyof A | B` is the union of `keyof A` and `B`, while `keyof (A | B)` has the union as its operand. `typeof` takes an entity name (`a.b.c`), not a type.

Within a type position, `|` at bracket depth 0 splits union members and `&` splits intersection members inside each union member (`&` binds tighter). A return type after `=>` extends to the end of the enclosing type position, so `|` after `=>` belongs to the return type, as in TypeScript's grammar. A leading `|` or `&` is dropped. Members are sorted by their own normalised text, bytewise, with one exception: an intersection with any member that is a function or constructor type (or a parenthesised one), or an object type literal with a call or construct signature (`{ (x: string): 1 }`, `{ new (): A }`), or two object type literals that share a member name (`{ f(x: string): 1 } & { f(x: number): 2 }`, or the property form `{ f: (x: string) => 1 }`; names compare as TypeScript keys: quoted names compare by their decoded values, a numeric name compares by its JavaScript number string, and a computed name compares after whitespace normalisation (`[k]` is `[ k ]`), so `"f"` and `f`, or `1` and `"1"`, are one name; a parenthesised object literal, intersection or union keeps its names), is not sorted, because overload order matters (`((x: string) => 1) & ((x: number) => 2)` resolves calls differently from the reverse). Its members are still normalised one by one. The call signatures inside one object type literal are members of that literal and are never sorted either. A member that is an alias name for a function type (`F & G`) cannot be recognised from the string, so such intersections are sorted; this is an accepted limit. The shared-name rule also applies when the shared member is not a function (`{ a: string } & { a: number }` and its swap no longer match), which loses some swap credit; this is accepted as the safe side. A named type intersected with an object literal (`Foo & { f(x: number): 2 }`, where `Foo` has a method `f`) cannot be recognised from the string either, so it is sorted; this is an accepted limit too.

For the shared-name check, an unquoted numeric member name can have a leading `-` before the digit or decimal point. Decimal, hexadecimal, octal and binary names compare by their JavaScript number strings. For example, `0x10` compares as `"16"` and `1e21` as `"1e+21"`. A leading zero followed only by octal digits uses the non-strict JavaScript legacy octal rule, so `010` compares as `"8"`. Overflow compares as `"Infinity"` or `"-Infinity"` according to sign, and `-0` compares as `"0"`. The normalised output retains the original spelling of numeric member names.

In the shared-name check, quoted member names compare by their UTF-16 code units when all escapes decode successfully or the name contains no escapes. The check decodes Unicode escapes (`\uXXXX` and `\u{...}`), hexadecimal escapes (`\xHH`), escaped quotes, backslashes and slashes, and single-character escapes such as `\n` and `\t`. It decodes `\0` to NUL when the next character is absent or is not a decimal digit. A lone surrogate escape keeps its own code unit, distinct from U+FFFD, and a valid surrogate pair compares equal to the corresponding supplementary character. If decoding fails, the shared-name comparison uses the original text inside the outer quotes. The normalised output retains the original quoted spelling.

Test cases that ship with the normaliser (left and right must normalise to the same string):

| Left | Right | Why |
| --- | --- | --- |
| `A \| B` | `B \| A` | top-level union |
| `() => A \| B` | `() => B \| A` | union inside the return type |
| `(() => A) \| B` | `B \| (() => A)` | union of a function type and `B` |
| `(A \| B)[]` | `(B \| A)[]` | union inside parentheses |
| `Promise<A \| B>` | `Promise<B \| A>` | union in a type argument |
| `T extends U ? A \| B : C` | `T extends U ? B \| A : C` | union in a conditional branch |
| `A & B \| C` | `C \| B & A` | intersection inside a union member |
| `"a \| b" \| C` | `C \| "a \| b"` | `\|` inside a string literal is not a separator |
| `{ a: string; b: number; }` | `{ a: string, b: number }` | rule 3 |
| `Map<A \| B, C>` | `Map<B \| A, C>` | union in one type argument |
| `<T extends A \| B = C \| D>() => T` | `<T extends B \| A = D \| C>() => T` | constraint and default are type positions |
| `(x: A \| B) => C` | `(x: B \| A) => C` | union in a parameter's type |
| `` `a${B \| A}` `` | `` `a${A \| B}` `` | `${...}` is a type position |
| `A & B` | `B & A` | intersection of non-function members |
| `{ a: A; } & { b: B; }` | `{ b: B; } & { a: A; }` | object literals with no shared member name |
| `{ [K in A \| B]: C }` | `{ [K in B \| A]: C }` | mapped type key constraint |
| `T extends (infer U extends A \| B) ? U : C` | `T extends (infer U extends B \| A) ? U : C` | `infer` constraint inside a conditional is a type position |
| `(x: unknown) => x is A \| B` | `(x: unknown) => x is B \| A` | type after `is` is a type position |

and must stay different:

| Left | Right | Why |
| --- | --- | --- |
| `() => A \| B` | `(() => A) \| B` | different types |
| `"a  b"` | `"a b"` | whitespace inside a string literal |
| `{ a: "x;" }` | `{ a: "x," }` | separators inside a string literal |
| `Map<B \| A, C>` | `Map<A, C \| B>` | `,` separates type arguments |
| `[A \| B, C]` | `[A, B \| C]` | `,` separates tuple elements |
| `(x: A \| B, y: C) => D` | `(x: A, y: B \| C) => D` | `,` separates parameters |
| `(a: B, b: A) => C` | `(b: A, a: B) => C` | parameter names are not types and order is kept |
| `T extends U ? A : B \| C` | `T extends U ? A \| C : B` | `? :` binds looser than `\|` |
| `keyof A \| B` | `keyof B \| A` | `keyof` applies only to its operand |
| `keyof (A \| B)` | `keyof A \| B` | parenthesised operand vs union |
| `readonly A[] \| B` | `readonly B[] \| A` | `readonly` applies only to its operand |
| `<T extends A = B>() => T` | `<T extends B = A>() => T` | constraint and default are different positions |
| `(a: A, b: B) => C` | `(b: B, a: A) => C` | parameter list order is kept |
| `` `a${B}c` `` | `` `c${B}a` `` | template literal text is kept |
| `((x: string) => 1) & ((x: number) => 2)` | `((x: number) => 2) & ((x: string) => 1)` | overload order in an intersection matters |
| `{ (x: string): 1 } & { (x: number): 2 }` | `{ (x: number): 2 } & { (x: string): 1 }` | call signatures in object literals are overloads too |
| `{ (x: number): 2 } & { (x: string): 1 }` | `{ (x: string): 1 } & { (x: number): 2 }` | same, swapped |
| `{ f(x: string): 1; } & { f(x: number): 2; }` | `{ f(x: number): 2; } & { f(x: string): 1; }` | methods of the same name in an intersection are overloads |
| `{ f: (x: string) => 1; } & { f: (x: number) => 2; }` | `{ f: (x: number) => 2; } & { f: (x: string) => 1; }` | function-typed properties of the same name intersect in order |

Rules the normaliser deliberately does **not** apply: literal widening (`1` vs `number`), `Array<T>` vs `T[]`, alias expansion vs alias name, `readonly`, optional property `?` vs `| undefined`. These are real differences in what the checker computed or chose to display, and belong in the mismatch breakdowns, not in a rewrite.

Adding a rule needs a pull request with examples and the change it makes to every checker's numbers.

### 4.3 What the metrics do not say

- A type string is how TypeScript chooses to display a type. Two checkers can compute the same type and display it differently (alias names, union order, `typeof` forms). Exact match measures agreement with tsgo's display, not correctness.
- Agreement with TypeScript is not soundness. A checker that is deliberately stricter or more precise than TypeScript (Ezno's stated goal) will show mismatches where it is arguably right.
- The corpus is TypeScript's regression suite: many edge cases, many tests that exist because of bugs, many tests with intentional errors. It is not a sample of real-world code, and percentages should not be read as "works on N% of projects".

### 4.4 Reference rows

Three rows are scored like checkers but shown apart from them:

- **tsgo self-check**: tsgo run through the same protocol as every checker. The adapter is the tier 2 dumper: it receives the files and options the harness sends, compiles them with the pinned tsgo, and answers the queries. Every answer must be byte-equal to the reference. For a full run, `selfcheck_max_declined` in `corpus.lock` caps the number of unanswered reference entries after subtracting unanchored entries. This includes entries that were never sent, such as entries in tests skipped for an invalid path. Anything less fails the whole run as a harness bug: nothing is published that week, and the previous week's results stay up. This checks the whole path (test extraction, options, anchoring, protocol, scoring). Until tier 2 exists, the tier 1 self-check only compares parsed baselines with themselves, so it checks the parser and the scorer and nothing else; the site says so.
- **tsc 6**: TypeScript 6.0's harness run on the same corpus. Shows how much TypeScript itself changed between 6 and 7, which is a useful floor for reading every other row.
- **Constant `any`**: a built-in adapter that answers `any` to every query. Its scores are the floor any checker gets for free by never giving up, and the line every other row should be read against.

### 4.5 Breakdowns (M4)

- By suite and by language (`ts`, `tsx`, `d.ts`, `js`, `jsx`, `mts`, `cts`).
- By node kind (tier 2): identifiers, calls, property accesses, literals, and so on.
- By type category of the reference type: primitive or literal, object literal, function, union, generic instantiation, conditional or mapped, `any`/`unknown`/`never`.
- By test directory under `conformance/` (it is organised by language feature: `types/union`, `controlFlow`, `jsdoc`, ...).
- Mismatch tables grouped by `(reference category, checker category)` with an example per row, so systematic differences are visible.

In `summary.json`, `summary.by_language` partitions `summary.all` by the
filename in each reference baseline section. A mixed-file test contributes
each scored entry to the bucket for its own file, including declined and
unanchored entries. Suffixes are case-insensitive. `.d.ts` takes precedence
over `.ts`, while `.d.mts` and `.d.cts` use `mts` and `cts` respectively.
Entries with any other suffix or no suffix go in `other`.

`summary.by_suite` partitions `summary.all` by pinned reference suite
(`compiler` and `conformance` on the current pin), including declined entries.
Checker pages show the same metrics by suite as by language. Coverage and
match rates use all entries in that suite, including declines. Precision uses
covered entries. For historical summaries without `summary.by_suite`, the
page says the reference suite breakdown was not recorded.

## 5. Producing results

### 5.1 Repository layout

```
corpus.lock
harness/            # reference parser, runner, scorer, normaliser, span verifier
tools/span-dumper/  # pinned Tier 2 dumper source and build script
adapters/<name>/
docs/
.github/workflows/
```

The harness language is chosen in M1. Requirements: no runtime beyond what GitHub Actions images provide, deterministic output, streaming (the corpus does not fit comfortably in memory as one object on a small runner).

### 5.2 Weekly run (GitHub Actions)

- Trigger: cron, Mondays 04:00 UTC, plus manual dispatch. Pull requests that touch the harness run a reduced corpus (a fixed sample of tests) for every adapter, so breakage shows up before the weekly run.
- Job 1, one generated non-matrix job per checker in the same workflow run (or one `workflow_call` reusable-workflow job per checker, called without `secrets: inherit` and with `permissions: contents: read`; not a matrix, because the legs of a matrix job share one set of outputs and any leg could write another's), each with its own job outputs: download the *inputs* archive only and verify it against `inputs_sha256` in `corpus.lock`; resolve the checker ref by the harness-wide policy (3.1) and record the commit; fetch sources, the toolchain (checked against the pinned sha256 in `adapter.toml` before use; a mismatch fails the job) and dependencies, then build offline (3.2, **Build**); run the adapter over the corpus in the sandbox of 3.2. The run container writes nothing that is kept: its working directory is a tmpfs that is discarded when it exits. The harness, running as a step on the runner, writes `answers.jsonl.gz` (id, type or null, reason, per-test status) itself from the adapter's stdout, as 3.2 says, and `build.json` (resolved commit, toolchain versions and installer hashes) from its own records; no file is copied out of the run container. Build output follows the rule in 3.2 (**Build**): a fresh harness-owned bind-mounted directory, read back with `openat(..., O_NOFOLLOW|O_NONBLOCK)` and `fstat` on the same fd. The harness then writes the zip itself as `answers-<checker>.zip`, computes the sha256 of that file, sets it as a job output, and uploads that one file with `actions/upload-artifact` and `archive: false`. `archive: false` needs a recent major of the action, pinned by commit SHA; it takes exactly one file and names the artifact after the file name, so the artifact is `answers-<checker>.zip` and the publish job matches that name. The uploaded bytes are exactly the bytes hashed (without `archive: false` the action would zip it again and the hash would be of the inner file). Checker code never runs outside docker: it never sees the runner environment, the `GITHUB_*` files (`GITHUB_OUTPUT`, `GITHUB_ENV`, ...) or the docker socket, so it cannot set outputs or upload artifacts itself.
- The per-checker jobs are generated from `adapters/` into a committed workflow file. That file is reviewed like an adapter change, and CI fails if the committed file differs from the generator's output. `.github/CODEOWNERS` names the maintainer as owner of every path (`*`), which covers the trusted paths (`adapters/`, `corpus.lock`, `exemptions.toml`, the generated workflow, `harness.toml`, `harness/`, `go.mod` and `go.sum`), so GitHub requests the maintainer's review on every pull request, including one that touches an exemption or adapter through an otherwise unrelated change. CODEOWNERS does not block merges: branch protection on `main` does not require code-owner review (a repository setting, not in the tree, left off by decision), so the review request is a notification, not a gate.
- Job 2, aggregate and publish: download the *answers* archive and verify it against `answers_sha256` in `corpus.lock`; validate every checker artifact; score; compare with the previous week; write `summary.json` and `entries.tsv.gz`; publish. Building the reference archives is a separate, manual workflow run only when the pin changes.

Scoring happens only in the aggregate job, so the checker runner never holds the answers.

As built so far, `weekly.yml` differs from the above. `harness run` scores in the same pass, so each checker job builds the whole reference from the pin and holds the answers on the runner (the sandbox of 3.2 still mounts none of them), and uploads `summary.json` in place of the answers. The aggregate job only checks each summary against the sha256 its job reported, runs the checks of `publish-check`, builds the site and uploads it as an artifact: it does not score, compare with an earlier week or deploy. Each adapter's `build.sh` pins the checker's release and hashes, so a new release is taken by pull request, not resolved at run time (3.1). Results are not kept or published until the launch rule (9) is met: nothing is uploaded, and the aggregate job is skipped, unless the repository variable `PUBLISH_SITE` is `true`.

Trust boundary in CI (see 3.3):

- **Checker jobs** run third-party code. They get no secrets, the workflow sets `permissions: contents: read` for them, they never receive the answers archive, and their only output is one uploaded artifact.
- **Only the publish job writes**: to the `data` branch, to GitHub Pages and to releases. It never runs adapter or checker code.
- **Publication eligibility.** The publish job runs `harness publish-check` on every run summary before writing results. It accepts only a complete run of the pinned inputs: a container run with the adapter's digest-pinned image, neither partial nor aborted, self-check passed, with a checker version, and bound to the checkout by sha256: of `corpus.lock`, `harness.toml`, the adapter's directory, and of the two reference archives rebuilt from what the run scored, which must equal `inputs_sha256` and `answers_sha256`. A signal to the harness before it writes means no summary. The values are the run's own record, so they catch a wrong run, not a forged file; the artifact hashes below are what bind files to jobs.
- **Results are untrusted data.** The publish job treats every checker artifact (`answers.jsonl.gz`, `build.json`) as hostile input: it checks them against a schema, caps their size (compressed and uncompressed) and line count, rejects unknown fields, and never executes, imports or evaluates anything from them. Artifact names alone prove nothing: every job in a workflow run can upload an artifact with any name, so a checker job could upload `answers-B.zip` before checker B's job does. Because each checker has its own non-matrix job, its outputs belong to it alone; the publish job declares every checker job in `needs` and accepts checker B's artifact only if the sha256 of the file exactly as downloaded (not unzipped) matches `needs.<checker-B-job>.outputs`. Job outputs cannot be read across workflow runs, so this binding needs everything in one run. If separate per-checker runs are ever used as a fallback, the publish job binds by run id and exactly one artifact in that run, accepts only `schedule` or `workflow_dispatch` runs on `main`, checks that the run's workflow path and `head_sha` match the publishing commit, and never picks runs by workflow name alone. The expected hash then comes from that run: either a hash in that run's job outputs or the artifact digest reported by the API, and in both cases it is checked against a fresh sha256 of the downloaded file. A missing artifact, a hash mismatch, a second artifact, or a name that matches no checker is rejected. If a shared artifact namespace is ever used, name squatting (one checker uploading `answers-B.zip` first) can no longer forge results, since the hash check fails, but it remains a denial of service that leaves B stale. A rejected artifact leaves that checker stale. `summary.json` and `entries.tsv.gz` are then produced by the publish job itself.
- **No shared caches.** Checker jobs use no `actions/cache` at all. The cache action does not enforce key prefixes: any job in the repository can write any key it likes, so a "prefixed with its name" rule could not be enforced and one checker job could poison another's build cache. The publish job restores no cache either. Builds are slower; this is accepted.
- **Pull requests** run with `pull_request`, never `pull_request_target`, so code from a pull request never runs with the base repository's token or secrets.
- **Third-party Actions** are pinned by full commit SHA, not by tag.

A checker whose build fails keeps last week's numbers on the site, marked stale with the failure log linked. One checker failing never blocks the others.

Archived checkers (stc) are run once at their final commit through manual dispatch and kept as historical rows.

If the tsgo self-check fails, the whole run fails and nothing is published (4.4).

### 5.3 Outputs

Per run, per checker:

- `results/<date>/<checker>/summary.json` (written by the publish job): metrics, counts, pin, checker version and commit, adapter commit, harness and normaliser versions, the exact toolchain versions used for the third-party build (for example `rustc`, `zig`, `go`, `node`) with the URL and sha256 of each installer or archive, and the run URL.
- `results/<date>/<checker>/entries.tsv.gz`: one line per entry: id, outcome (`exact`, `normalised`, `wrong`, `null`), checker type. Attached to the run as an artifact and to a weekly release; not committed (size).

Summaries are committed to a `data` branch, which is the history. Nothing in the history is rewritten; a correction is a new commit with a note.

### 5.4 Reproducing locally

Every result page shows the command that reproduces it:

```
harness run --adapter <name> --build <dir> [--checker-version <tag or commit>] [--filter <test pattern>] --normaliser-impact --out <dir>
```

The pin comes from the checkout, so the page gives the commit to check out and the adapter's build command too.

The same limits apply locally where the machine supports them (3.2), with at most 4 worker threads.

## 6. Results site

A static site on GitHub Pages, built from the `data` branch by `harness site` (`harness/internal/site`). So far it builds the overview, checker and methodology pages from run summaries, with normaliser impact and source language and reference suite breakdowns on checker pages. History, the other breakdowns, test pages, release dates and publishing are outside the current site scope. No client framework, no tracking, no external requests. Works with JavaScript disabled; tables are plain HTML.

Everything that comes from a checker or an adapter is escaped before it reaches HTML: type strings, `reason` text, test status text, and adapter README content. Type strings routinely contain `<`, `>`, `&` and quotes, and an unescaped one would be stored XSS on the Pages domain. Adapter READMEs are rendered as Markdown with raw HTML disabled. Links taken from results (run URLs, repository and commit links, links inside adapter READMEs) are emitted only if they parse as `https:` URLs; anything else is shown as text.

Every page sets a Content Security Policy in a `<meta>` tag:

```
default-src 'none'; script-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'; style-src 'self'; img-src 'self'
```

`style-src` and `img-src` allow only the site's own stylesheet and images; charts are inline SVG generated at build time. (`frame-ancestors` cannot be set from a `<meta>` tag; GitHub Pages does not allow custom headers.)

Every page, and the notes of every weekly release, starts with the [Disclaimer section of the README](../README.md#disclaimer), in full and above any result.

Pages:

- **Overview.** One row per checker, sorted alphabetically (not by score): coverage, exact, normalised, precision with declined count, the checker's own stated scope in one line, checker version and the release date of that version (or the commit date when tracked at HEAD), and a link to its adapter README. Reference rows (tsgo self-check, tsc 6, constant `any`) in a separate table above.
- **Checker page.** The page shows source language and reference suite breakdowns from run summaries. The full scope includes a history chart of the three metrics with pin changes marked, test status counts, breakdowns (M4), top mismatch groups with examples, and the normaliser rules and how many entries each one affected for this checker.
- **Test page.** For one test: the source, the tsgo type of each entry, and each checker's answer. Linked from every mismatch example.
- **Methodology.** This document's sections 2 to 4 in plain language, the limitations below, and the disclosure.

## 7. Adding a checker

Open an issue with the checker's repository and how to get a type per expression from it. The adapter is merged when it builds in CI, passes the reduced corpus without harness errors, and its README states what the checker does not aim to do.

A public checker is measured without inviting its maintainers first. Their review is welcome and recorded, not required, and they can always ask for corrections or removal.

## 8. Limitations

- **Display, not semantics.** See 4.3. A normalised match is still a string comparison.
- **Reference drift.** tsgo baselines change between releases, and the Go walker is still missing the TypeScript 6 underline output. Pins are explicit so numbers are comparable within a pin.
- **tsgo non-determinism.** tsgo checks with several checkers in parallel, and some of its output can depend on checker count and file order (tsrs documents diagnostic differences of this kind). The baselines come from the test runner's fixed configuration, and the normaliser's union sorting absorbs order differences in types. Any remaining instability makes the tsgo self-check give a differing answer, which fails the run (4.4) until the cause is fixed.
- **Tier 1 ambiguity.** Some entries are anchored by line and text only. Those entries are counted and reported. This limitation goes away once reference records use tier 2 spans.
- **The corpus and the answers are public.** The test corpus and tsgo's baselines are published by Microsoft, and ts-conformance's reference archives are public too. The sandbox (3.2) stops an adapter from reading the answers at run time, but nothing stops a checker from being tuned to this corpus, or in the extreme from embedding answers in its build. Checker and adapter source is public, so the extreme case is visible to anyone who looks. Hiding ts-conformance's answers archive from checker jobs cannot prevent this. What limits it is the offline build (3.2), reviewed adapters (3.4), and the high-score flag (4.1). Scores measure agreement on TypeScript's regression suite, not on held-out code, and checkers developed against this corpus will score higher on it than on code they have never seen. A held-out track (types for real-world code computed by tsgo inside the trusted job, with only aggregates published) is possible later; it is not planned in M1 to M4.
- **Options and libs.** Tests set many compiler options. A checker that ignores options or ships its own lib definitions will lose points for that alone. The site states each adapter's handling.
- **What is a "type of an expression".** The walker includes declaration names and identifiers that are not expressions, and uses special cases (heritage clauses, type alias names). Checkers that never type declaration names will show lower coverage for a reason unrelated to inference.
- **Corpus bias.** See 4.3.
- **Scope differences.** Biome's inference serves lint rules, Ezno's is deliberately different, stc is archived. The site states each checker's goal next to its numbers.
- **Licensing.** The corpus and baselines are Apache-2.0 (microsoft/TypeScript). The reference archives redistribute derived data and carries TypeScript's license and notice. ts-conformance's own code is MIT.
- **Conflict of interest.** The maintainer of ts-conformance also maintains ez-checker, and ez-checker is developed against this corpus: its CI ratchet (`oracle/baseline.lock`) is trained on the same reference, so its scores here are scores on code it was tuned to (see "The corpus and the answers are public"). Mitigations: the same adapter rules and scoring for all, alphabetical ordering, reference rows that validate the harness, unambiguous-only metrics next to every headline number (4.1), no publication until two checkers the maintainer does not maintain have rows (9), public per-entry results anyone can check, and an open welcome to criticism and corrections from maintainers and users, through an issue or pull request.

## 9. Milestones

- **M1**: harness skeleton, tier 1 reference for one pin, tier 1 self-check (parser and scorer), ez-checker adapter and a tsrs adapter. Tier 2 dumper if time allows.
- **M2**: a second checker not maintained by ts-conformance's maintainer (Ezno or stc), plus the tsgo self-check through the protocol (needs tier 2).
- **M3**: weekly CI and the GitHub Pages site, published under the launch rule below.
- **M4**: per-category breakdowns and history charts.

Launch rule: the site is not published, and no numbers are announced, until at least two checkers not maintained by ts-conformance's maintainer have rows. tsrs is the cheapest first one, since it already writes upstream-format baselines. Until then, results are not kept or published.

Tracking: [Roadmap, #5](https://github.com/ericsssan/ts-conformance/issues/5).
