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
- *Anchoring.* An entry has a line but no column. The harness locates it by `(file, line, expression text, nth occurrence)`. Entries whose text occurs more than once on the line with different types are marked ambiguous.

Ambiguous entries stay in the denominator. They are scored by the harness's best guess and counted in the report so readers can see how large the effect is.

**Tier 2, span dump (M1 stretch, required for M2).** A small Go file, kept in this repository and copied into a checkout of the pinned commit before building, runs the same walker (`DoTypeAndSymbolBaseline`'s node selection and printing) but writes JSON lines with exact spans:

```json
{"test":"compiler/foo(strict=true)","file":"foo.ts","start":120,"end":131,"line":7,"kind":"CallExpression","text":"foo([{a:0}])","type":"string"}
```

Before a tier 2 dump is accepted, the harness renders it back into `.types` text and compares it byte for byte with the committed baselines at the same commit. A dump that does not reproduce the baselines exactly is rejected. This proves the dumper is faithful and removes both ambiguities.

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
| `flags` | `ambiguous_split`, `ambiguous_anchor`, `in_error_test` |

The reference is published as a release asset of this repository, one archive per pin.

The trusted value is `reference_sha256` in `corpus.lock` (2.5), which only changes through a reviewed pull request. Consumers hash the downloaded archive and compare it with that value; `manifest.json` inside the archive is then checked against the archive, never the other way round. A manifest cannot vouch for the archive it ships in.

### 2.4 Sharing with ez-checker

ez-checker issue #50 moves ez-checker's own oracle from tsc 6 to tsgo baselines. Both projects need the same thing: a parsed, pinned set of tsgo types. The plan is that ts-conformance produces it and ez-checker consumes it:

- ez-checker's oracle reads `reference/<pin>/types/**.jsonl` instead of parsing `.types` files, and records the pin and the same `reference_sha256` value as ts-conformance's `corpus.lock` in its `oracle/baseline.lock`, so both projects trust one committed hash.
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
reference_sha256  = "<sha256 of the reference archive>"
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
  adapter.toml   # repo, ref policy, toolchain, build command, run command, limits, maintainers
  README.md      # what the adapter does, what the checker cannot do, known caveats
  ...            # adapter source if the checker has no suitable entry point of its own
```

`adapter.toml` example:

```toml
name        = "example-checker"
repository  = "https://github.com/owner/example-checker"
track       = "release"            # or "default-branch"
toolchain   = "rust 1.89"          # informational; CI image installs it
build       = "cargo build --release -j 4"
run         = "target/release/example-checker-adapter"
lib         = "typescript"         # or "own" if it ships its own lib definitions
per_test_timeout_s = 30
memory_limit_gb    = 4
maintainers = ["@handle"]          # people who reviewed the adapter
```

### 3.2 Protocol

The harness starts the adapter once and sends one request per test variant, as one JSON line:

```json
{
  "test": "compiler/foo(strict=true)",
  "options": {"strict": true, "target": "es2015", "jsx": null, "module": null, "noLib": false, "lib": ["es5"]},
  "files": [{"name": "foo.ts", "text": "..."}, {"name": "lib.es5.d.ts", "path": "lib/lib.es5.d.ts"}],
  "queries": [{"id": "...", "file": "foo.ts", "start": 120, "end": 131, "line": 7, "text": "foo([{a:0}])"}]
}
```

- `files` are the test's own files as written in the test case after directive extraction, not text reconstructed from the baseline. Lib files are given by path to the copies at the pinned commit.
- `options` are the compiler options from the test's `// @option` comments for this variant.
- `queries` are the reference entries for the test. The adapter does not need its own walker; it finds the node with exactly that span (or, if spans are absent, that line and text) and reports its type.

The adapter replies with one JSON line:

```json
{"test": "compiler/foo(strict=true)", "status": "ok",
 "results": [{"id": "...", "type": "string"}, {"id": "...", "type": null, "reason": "unsupported"}]}
```

- `type: null` means the checker has no answer for that node. `reason` is free text (`unsupported`, `no-node`, `unknown`) and is shown in drill-downs.
- An adapter declares in `adapter.toml` any placeholder strings its checker prints when it does not know a type (for example `unknown` used as "gave up"). The harness treats those as `null` for coverage. A placeholder that is also a real answer for some expressions must not be declared; the checker's results then count as given.
- `status` other than `ok` (`crash`, `parse-error`, `unsupported-options`) means no results for that test.
- If the adapter exceeds a limit, the harness kills it, scores the test as no answers, records the reason (`timeout`, `oom`, `output-limit`, `disk-limit`), and restarts the adapter for the next test.

Limits are enforced from outside the adapter; an adapter's own settings are never trusted for this:

- the adapter runs in its own process group, and a timeout kills the whole group, not only the direct child;
- memory is capped at the OS level (cgroup on Linux runners), not by the adapter;
- stdout is capped in total bytes per test and in length per JSON line; anything over the cap is discarded and scored as `output-limit`;
- the adapter's working directory has a disk quota, and it gets no network access during the run.

Offsets are UTF-8 byte offsets into the file text as sent. TypeScript uses UTF-16 internally; the harness converts, so adapters never see UTF-16.

### 3.3 Trust boundary

Adapters and the checkers they build are third-party code. ts-conformance runs them, but does not trust them or anything they produce:

- they run only in checker jobs, which have no secrets and `permissions: contents: read` (5.2);
- their output is data that the publish job validates and the site escapes (5.2, 6);
- they share no caches with the harness or the publish job.

This applies equally to ez-checker's adapter.

### 3.4 Fairness rules for adapters

- Every adapter gets the same inputs, the same options, the same limits, and the same scoring.
- Adapters may only translate. They may not rewrite a checker's type output toward tsgo's beyond what the shared normaliser (4.2) does for everyone. A printer that maps a checker's internal representation to TypeScript syntax is allowed when the checker has no printer of its own; its rules are listed in the adapter README.
- Checker maintainers are invited to review or write their adapter, and listed in `adapter.toml` when they do. Maintainers can ask for their checker to be removed.
- A checker that pins a different TypeScript version than ts-conformance is still scored against ts-conformance's pin; the site shows both versions next to the result.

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
- **Precision**: normalised match / covered. How often an answer is right when one is given. Shown so a checker that answers few expressions correctly is not hidden by low coverage, and one that answers everything is not flattered by high coverage.
- Counts of tests by status: `ok`, `crash`, `parse-error`, `unsupported-options`, `timeout`, `oom`.
- Counts of ambiguous reference entries (tier 1 only).
- **Unambiguous-only metrics.** Next to every headline number, the same metric with ambiguous entries removed from numerator and denominator. The tier 1 best-guess parser is written by the ez-checker maintainer; showing both numbers lets readers check that its guesses favour no checker. When tier 2 lands the two numbers become identical.

### 4.2 The normaliser

One normaliser, versioned (`normaliser_version` in every result), applied identically to tsgo's string and the checker's string. Each rule is listed on the site with the number of entries it turned from mismatch into match, per checker, so readers can see what it forgives.

Initial rules:

1. Collapse runs of whitespace to one space; trim.
2. Sort the members of a union or intersection, recursively, with bracket-aware splitting so `(A | B)[]` and `Promise<A | B>` are handled. Rationale: member order depends on type creation order, which differs between implementations without changing the type.
3. Treat `;` and `,` as the same separator inside object type literals, and drop a trailing one.

Rules the normaliser deliberately does **not** apply: literal widening (`1` vs `number`), `Array<T>` vs `T[]`, alias expansion vs alias name, `readonly`, optional property `?` vs `| undefined`. These are real differences in what the checker computed or chose to display, and belong in the mismatch breakdowns, not in a rewrite.

Adding a rule needs a pull request with examples and the change it makes to every checker's numbers.

### 4.3 What the metrics do not say

- A type string is how TypeScript chooses to display a type. Two checkers can compute the same type and display it differently (alias names, union order, `typeof` forms). Exact match measures agreement with tsgo's display, not correctness.
- Agreement with TypeScript is not soundness. A checker that is deliberately stricter or more precise than TypeScript (Ezno's stated goal) will show mismatches where it is arguably right.
- The corpus is TypeScript's regression suite: many edge cases, many tests that exist because of bugs, many tests with intentional errors. It is not a sample of real-world code, and percentages should not be read as "works on N% of projects".

### 4.4 Reference rows

Two rows are scored like checkers but shown apart from them:

- **tsgo self-check**: tsgo run through the same protocol as every checker. The adapter is the tier 2 dumper: it receives the files and options the harness sends, compiles them with the pinned tsgo, and answers the queries. Must be 100% on every metric; anything less fails the run as a harness bug. This checks the whole path (test extraction, options, anchoring, protocol, scoring). Until tier 2 exists, the tier 1 self-check only compares parsed baselines with themselves, so it checks the parser and the scorer and nothing else; the site says so.
- **tsc 6**: TypeScript 6.0's harness run on the same corpus. Shows how much TypeScript itself changed between 6 and 7, which is a useful floor for reading every other row.

### 4.5 Breakdowns (M4)

- By suite and by language (`ts`, `tsx`, `d.ts`, `js`, `jsx`, `mts`, `cts`).
- By node kind (tier 2): identifiers, calls, property accesses, literals, and so on.
- By type category of the reference type: primitive or literal, object literal, function, union, generic instantiation, conditional or mapped, `any`/`unknown`/`never`.
- By test directory under `conformance/` (it is organised by language feature: `types/union`, `controlFlow`, `jsdoc`, ...).
- Mismatch tables grouped by `(reference category, checker category)` with an example per row, so systematic differences are visible.

## 5. Producing results

### 5.1 Repository layout

```
corpus.lock
harness/            # reference parser, tier 2 dumper source, runner, scorer, normaliser
adapters/<name>/
site/               # static site generator and templates
docs/
.github/workflows/
```

The harness language is chosen in M1. Requirements: no runtime beyond what GitHub Actions images provide, deterministic output, streaming (the corpus does not fit comfortably in memory as one object on a small runner).

### 5.2 Weekly run (GitHub Actions)

- Trigger: cron, Mondays 04:00 UTC, plus manual dispatch. Pull requests that touch the harness run a reduced corpus (a fixed sample of tests) for every adapter, so breakage shows up before the weekly run.
- Job 1, reference: download the reference archive for the pinned corpus from this repository's releases and verify it against `reference_sha256` in `corpus.lock`. Building the reference is a separate, manual workflow run only when the pin changes.
- Job 2, one job per checker (matrix, `fail-fast: false`): resolve the checker ref (latest release or default-branch HEAD, per `adapter.toml`), record the commit, install the toolchain, build, run the adapter over the corpus with the limits in 3.2, write results as a job artifact.
- Job 3, aggregate and publish: score every checker's results, compare with the previous week, publish.

Trust boundary in CI (see 3.3):

- **Checker jobs** run third-party code. They get no secrets, the workflow sets `permissions: contents: read` for them, and their only output is an uploaded artifact.
- **Only the publish job writes**: to the `data` branch, to GitHub Pages and to releases. It never runs adapter or checker code.
- **Results are untrusted data.** The publish job treats every `summary.json` and `entries.tsv.gz` as hostile input: it checks them against a schema, caps their size (compressed and uncompressed) and line count, rejects unknown fields, and never executes, imports or evaluates anything from them. An artifact that fails validation is dropped and the checker is marked stale.
- **No shared caches.** Checker jobs and the harness or publish job never share `actions/cache` keys. A checker job may cache its own build under a key prefixed with its name; the publish job restores no cache that any checker job can write.
- **Pull requests** run with `pull_request`, never `pull_request_target`, so code from a pull request never runs with the base repository's token or secrets.

A checker whose build fails keeps last week's numbers on the site, marked stale with the failure log linked. One checker failing never blocks the others.

Archived checkers (stc) are run once at their final commit through manual dispatch and kept as historical rows.

### 5.3 Outputs

Per run, per checker:

- `results/<date>/<checker>/summary.json`: metrics, counts, pin, checker commit, adapter commit, harness and normaliser versions, the exact toolchain versions used for the third-party build (for example `rustc`, `zig`, `go`, `node`) with the URL and sha256 of each installer or archive, and the run URL.
- `results/<date>/<checker>/entries.tsv.gz`: one line per entry: id, outcome (`exact`, `normalised`, `wrong`, `null`), checker type. Attached to the run as an artifact and to a weekly release; not committed (size).

Summaries are committed to a `data` branch, which is the history. Nothing in the history is rewritten; a correction is a new commit with a note.

### 5.4 Reproducing locally

Every result page shows the command that reproduces it:

```
harness run --pin <pin> --adapter <name> --checker-ref <commit> [--filter <test pattern>]
```

The same limits apply locally: per-test timeout and memory cap, at most 4 worker threads.

## 6. Results site

A static site on GitHub Pages, built from the `data` branch by a script in `site/`. No client framework, no tracking, no external requests. Works with JavaScript disabled; tables are plain HTML.

Everything that comes from a checker or an adapter is escaped before it reaches HTML: type strings, `reason` text, test status text, and adapter README content. Type strings routinely contain `<`, `>`, `&` and quotes, and an unescaped one would be stored XSS on the Pages domain. Adapter READMEs are rendered as Markdown with raw HTML disabled. The site also sets a Content Security Policy through a `<meta>` tag that allows no inline scripts.

Pages:

- **Overview.** One row per checker, sorted alphabetically (not by score): coverage, exact, normalised, precision, the checker's own stated scope in one line, checker version and date, and a link to its adapter README. Reference rows (tsgo self-check, tsc 6) in a separate table above.
- **Checker page.** History chart of the three metrics with pin changes marked; test status counts; breakdowns (M4); top mismatch groups with examples; the normaliser rules and how many entries each one affected for this checker.
- **Test page.** For one test: the source, the tsgo type of each entry, and each checker's answer. Linked from every mismatch example.
- **Methodology.** This document's sections 2 to 4 in plain language, the limitations below, and the disclosure.

## 7. Adding a checker

Open an issue with the checker's repository, how to get a type per expression from it, and whether its maintainers agree. The adapter is merged when it builds in CI, passes the reduced corpus without harness errors, and its README states what the checker does not aim to do.

Maintainer review is asked for and recorded, not required: a public checker can be measured without its maintainers' involvement, but they can always ask for corrections or removal. The one exception is a checker whose types are not designed to be compared with TypeScript's across the corpus, such as an inference engine built only to serve lint rules (Biome, see CHECKERS.md). It is published only with its maintainers' agreement, because without their framing its numbers would mislead.

## 8. Limitations

- **Display, not semantics.** See 4.3. A normalised match is still a string comparison.
- **Reference drift.** tsgo baselines change between releases, and the Go walker is still missing the TypeScript 6 underline output. Pins are explicit so numbers are comparable within a pin.
- **tsgo non-determinism.** tsgo checks with several checkers in parallel, and some of its output can depend on checker count and file order (tsrs documents diagnostic differences of this kind). The baselines come from the test runner's fixed configuration, and the normaliser's union sorting absorbs order differences in types. Any remaining instability shows up in the tsgo self-check.
- **Tier 1 ambiguity.** Until the tier 2 dumper lands, some entries are anchored by line and text only. They are counted and reported.
- **Options and libs.** Tests set many compiler options. A checker that ignores options or ships its own lib definitions will lose points for that alone. The site states each adapter's handling.
- **What is a "type of an expression".** The walker includes declaration names and identifiers that are not expressions, and uses special cases (heritage clauses, type alias names). Checkers that never type declaration names will show lower coverage for a reason unrelated to inference.
- **Corpus bias.** See 4.3.
- **Scope differences.** Biome's inference serves lint rules, Ezno's is deliberately different, stc is archived. The site states each checker's goal next to its numbers.
- **Licensing.** The corpus and baselines are Apache-2.0 (microsoft/TypeScript). The reference archive redistributes derived data and carries TypeScript's license and notice. ts-conformance's own code is MIT.
- **Conflict of interest.** The maintainer of ts-conformance also maintains ez-checker. Mitigations: the same adapter rules and scoring for all, alphabetical ordering, reference rows that validate the harness, unambiguous-only metrics next to every headline number (4.1), no publication until two checkers the maintainer does not maintain have rows (9), public per-entry results anyone can check, and an open invitation for other checkers' maintainers to review their adapters and this design.

## 9. Milestones

- **M1**: harness skeleton, tier 1 reference for one pin, tier 1 self-check (parser and scorer), ez-checker adapter and a tsrs adapter. Tier 2 dumper if time allows.
- **M2**: a second checker not maintained by ts-conformance's maintainer (Ezno or stc), plus the tsgo self-check through the protocol (needs tier 2).
- **M3**: weekly CI and the GitHub Pages site, published under the launch rule below.
- **M4**: per-category breakdowns and history charts.

Launch rule: the site is not published, and no numbers are announced, until at least two checkers not maintained by ts-conformance's maintainer have rows. tsrs is the cheapest first one, since it already writes upstream-format baselines. Until then, results stay in CI artifacts.

Tracking: [Roadmap, #5](https://github.com/ericsssan/ts-conformance/issues/5).
