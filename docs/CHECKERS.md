# Checker survey

> **Disclaimer.** ts-conformance is an independent project. Apart from ez-checker, which is maintained by the same person as this project, it is not affiliated with or endorsed by the authors of the checkers listed here. The adapters are written or configured by this project, some run the checker's own tools, and they may be wrong, or use a checker differently than its authors would. A score measures agreement with the official TypeScript tests of a pinned TypeScript release, through these adapters, and the checker version is shown with each result; it is not a judgment of a checker's overall quality. Maintainers and users are welcome to criticise, correct or ask for changes through an [issue](https://github.com/ericsssan/ts-conformance/issues) or pull request.

Research notes behind [DESIGN.md](DESIGN.md): how the reference (TypeScript 7) produces its type baselines, and which other checkers can report a type per expression. Gathered in December 2026 from each project's public repository. Projects are listed alphabetically. Corrections are welcome; those from maintainers take precedence over these notes.

Disclosure: the person who started ts-conformance also maintains ez-checker. That is the reason this document states, for every project, what it *cannot* be fairly compared on, and the reason ez-checker gets no special treatment in the harness.

## The reference: TypeScript 7 (tsgo)

### Where the code lives

`microsoft/typescript-go` was the staging repository for the native port. It is now archived. Its README points to `microsoft/TypeScript`, whose `main` branch now holds the Go compiler under `tsc/`. The JavaScript compiler (TypeScript 6.x) continues on the `release-6.0` and `strada` branches.

Release tags at the time of writing: `v7.0.2` (stable, 2026-08-20, commit `1e4744d6`), `v7.1-beta`, and `v7.1-rc` (2026-12-04, commit `75280642`). TypeScript 6's last tag is `v6.0.3`.

### How `.types` baselines are produced

The compiler test runner (`tsc/internal/testrunner`) compiles each test case and calls `DoTypeAndSymbolBaseline` in `tsc/internal/testutil/tsbaseline/type_symbol_baseline.go`. The walker:

- visits every node that is an expression, an identifier, or a declaration name. Nodes reparsed from JSDoc are skipped, except for `as` and `satisfies` expressions;
- skips nodes that are part of a type, omitted expressions, and identifiers with no value meaning (except the name in `type T = ...`);
- gets the type with `GetTypeAtLocation(node)`. For `class C extends B`, it uses the type of the heritage clause, so the baseline shows `B` and not `typeof B`;
- prints the type through the node builder with `NoTruncation | AllowUniqueESSymbolType | GenerateNamesForShadowedTypeParams` and the printer with comments removed. For a type alias name whose type would print as the alias itself, it prints again with `InTypeAlias` so the structure is shown;
- prints `any` as the bare intrinsic name in tests that have no error baseline.

Each entry is written as `>` + source text of the node + ` : ` + type. The source text has its line breaks removed, so a multi-line expression becomes one line. An entry is written after the source line on which its node starts (after leading trivia). Entries are not given column or end positions.

Two format differences from TypeScript 6 baselines matter to any tool that parses these files:

1. **No underline lines.** TypeScript 6 baselines follow each entry with a `>    : ^^^^` line that marks which parts of the type reused source nodes. The Go walker does not write them yet (`// !!! TODO: port underline printer`). ez-checker's oracle uses the first `^` column to split expression from type, so it cannot read tsgo baselines unchanged.
2. **The split is ambiguous.** Both sides can contain ` : `: conditional expressions on the left, conditional types on the right. Without the underline, the only reliable way to split is to match the left side against the source text.

Test cases can set compiler options in `// @option: value` comments. An option given several values produces one baseline per combination, named like `abstractPropertyBasics(target=es2015).types`. Multi-file tests (`// @filename:`) produce one `=== name ===` section per file.

### Layout by version

| Pin | Test sources | tsgo `.types` baselines | Differences from TS 6 |
| --- | --- | --- | --- |
| `v7.0.2` | git submodule `tsc/_submodules/TypeScript` (TS 6 corpus at `4d4f005c`) | `tsc/testdata/baselines/reference/submodule/{compiler,conformance}/` | `.diff` files under `reference/submoduleAccepted/` and `reference/submoduleTriaged/`, indexed by `tsc/testdata/submoduleAccepted.txt` and `submoduleTriaged.txt` |
| `v7.1-rc` and `main` | `tsc/testdata/tests/cases/{compiler,conformance}/` (promoted into the repo) | `tsc/testdata/baselines/reference/{compiler,conformance}/` | `submoduleAccepted.txt` remains as a record; 245 `.types.diff` entries are listed as accepted |

At `main` on 2026-12-10 (`146917f3`) there are 7,292 `.types` files under `compiler/` and 6,141 under `conformance/`, 13,433 in total. 2,388 of them are option variants (908 under `compiler/`, 1,480 under `conformance/`). The number of entries in them has not been counted yet; that is part of M1. ez-checker's figure of 657,474 expressions comes from TypeScript 6 baselines and will not carry over unchanged.

### Getting types without the test runner

tsgo has an API server (`tsc/internal/api`) with batched methods such as `getTypeAtLocations`, `getTypesAtPositions` and `typeToString`. It is useful for spot checks. It does not apply the baseline walker's printing flags or its special cases, so its output is not guaranteed to equal the baselines. The design therefore uses the baselines, or the walker itself, as the reference (see DESIGN.md, "Reference data").

Go's `internal/` rule means a program outside the `tsc` module cannot import the walker. A dumper has to be compiled inside a checkout of the pinned commit, for example by adding one file under `tsc/internal/testutil/` before building.

The [Tier 2 span dumper](../tools/span-dumper/README.md) builds inside the pinned module. The `harness/cmd/span-roundtrip` command compares its output against the committed `.types` files byte for byte and reports cases it skips.

## Checkers

### Biome

- **What it is.** Biome 2 has its own type inference in `biome_js_type_info` and `biome_module_graph`. It exists to support lint rules such as `noFloatingPromises`, not to check whole programs. Active.
- **Per-expression types.** Not exposed through a CLI or public API. The crate's snapshot tests print an internal form, for example `a => bool: true` for `const a = 0 !== 1`, which TypeScript prints as `boolean`.
- **Adapter route.** A small Rust program against the crate's internal API, plus a printer from Biome's representation to TypeScript syntax. Both would need to track Biome's internals.
- **Fair comparisons.** All metrics are shown, as for every checker, with a note that the inference was built for lint rules: an exact-string score across the whole corpus mostly reflects scope, not quality. A category view (M4) can show the narrow area it was built for (for example, whether an expression is a promise).

### ez-checker (ericsssan/ez-checker)

- **What it is.** A reimplementation of the type system in Zig: type inference, declarations, control-flow narrowing. No diagnostics, no emit, no `tsconfig.json`. Active.
- **Per-expression types.** Its oracle (`oracle.zig`) runs in-process against TypeScript 6 `.types` baselines from a vendored submodule (`7539c04d`, June 2026). It rebuilds each section's source from the baseline's non-`>` lines, so it never reads the original test files and ignores `// @option` comments. It matches nodes by `(line, source text)`.
- **How its published numbers are computed.** The README reports 85.4% of 657,474 expressions. The comparison sorts the members of simple unions and intersections before comparing (`normalizeType`), so it is closer to this project's *normalised* metric than to *exact*. The denominator is every baseline entry, which is the same rule this project uses.
- **Adapter route.** Needs a command-line entry point that takes the test files and the query spans and prints types; today the logic sits inside the oracle. Tracked as part of M1 and ez-checker issue #50.
- **Fair comparisons.** All three metrics. Results will differ from the README because of the different reference (tsgo, not tsc 6), the real test sources with their options, and the separate exact metric.

### Ezno (kaleidawave/ezno)

- **What it is.** A type checker and compiler in Rust that aims at soundness and deliberately tracks more than TypeScript does (side effects, values through function calls). Its README says it does not yet support enough features to check existing projects, and that it does not aim for 1:1 parity with tsc. Last release `0.0.23` (Nov 2024); last commit on `main` Oct 2025.
- **Per-expression types.** `CheckOutput::get_type_at_position(path, pos, debug)` and `get_type_at_position_with_span`, exposed in the WASM bindings. They need `TypeCheckOptions { store_type_mappings: true }`. Types print in TypeScript-like syntax.
- **Adapter.** [adapters/ezno](../adapters/ezno/README.md) links release 0.0.23 and looks up the recorded expression with exactly the query span.
- **Limits.** It uses its own definition file instead of TypeScript's `lib.*.d.ts`. Lookup is by position, so the adapter must find the recorded span that equals the query span. Where Ezno is intentionally more precise (for example, a literal where TypeScript widens), an exact match against tsgo counts it as a mismatch.
- **Existing comparison.** The project publishes its own comparison of diagnostics against tsc (linked from its README). ts-conformance compares displayed types, which is a different question.
- **Fair comparisons.** Coverage and normalised match, shown next to a note that divergence is partly by design. Exact match is still shown, as for every checker, with the same note. A category view (M4) shows where it agrees on the parts of the language it supports.

### Oxc

- **What it is.** Oxc has no type checker of its own. Oxlint's type-aware rules run on `tsgolint` (which embeds typescript-go) or on `tsrs-lint`: available since tsrs 0.21.0 as an opt-in through `OXLINT_TSGOLINT_PATH`, and reported (by the tsrs project; unchecked here) to be found automatically by Oxlint 1.92.0 and later when tsrs 0.23.0 or later is installed. "Oxc type-aware linting" therefore means tsgo or tsrs, both covered here.

### stc (dudykr/stc)

- **What it is.** A TypeScript checker in Rust built on swc. Archived in January 2024.
- **Per-expression types.** The `stc_ts_file_analyzer` test suite has a "visualize" mode: with a `Debugger` attached, the analyzer reports every expression's type as a diagnostic with its span, in TypeScript-like syntax (`(v: number) => number`). Its own conformance tracking counted diagnostics against tsc (`tsc-stats.rust-debug`: 7,174 matched, 2,861 missing, 1,084 extra), not types.
- **Limits.** Needs the Rust nightly toolchain from its last commit. Frozen against a 2023 TypeScript.
- **Fair comparisons.** Measured once at its final commit and shown as a historical row, not part of the weekly run.

### tsc 6 (TypeScript 6.0, JavaScript)

- **What it is.** The previous reference. Not a reimplementation, but the gap between TypeScript 6 and 7 tells readers how much of any checker's mismatch is "disagrees with 6 as well".
- **Route.** TypeScript 6's own harness writes `.types` baselines for any test file; run it on the pinned corpus. The accepted `.types.diff` list in `submoduleAccepted.txt` already documents many known differences.
- **Fair comparisons.** All metrics. Shown as a reference row, separate from third-party checkers.

### tsgo self-check

tsgo itself runs through the adapter protocol (as the tier 2 dumper, on the files and options the harness sends) and must give no answer that differs and leave no more queries unanswered than `corpus.lock` allows (DESIGN.md 4.4). Anything else is a harness bug, and the weekly run fails. Before tier 2 exists, the self-check only compares parsed baselines with themselves and so tests the parser and scorer, not the protocol.

### tsrs (oxc-project/tsrs)

- **What it is.** A function-by-function Rust port of the Go compiler, with a stated goal of 100% conformance. Created October 2026, active, Apache-2.0. Pins a TypeScript commit per release (`75280642`, `v7.1-rc`, at the time of writing).
- **Per-expression types.** Its own test runner (`tsrs-test run --baselines types,...`) writes `.types` baselines in the upstream format. Its compatibility page reports that its run matches all 12,998 `.types` baselines at its beta pin.
- **Adapter route.** Run `tsrs-test` on the pinned corpus and parse the output with the same parser used for the reference. A span-level adapter is possible later.
- **Fair comparisons.** All metrics. The site shows the ts-conformance corpus pin and the tsrs release measured. If that release follows a different TypeScript version, some mismatches can come from version skew.

### Not included

- `zackradisic/tyvm`: evaluates type-level TypeScript only; it does not type value expressions.
- Tools that run tsc or tsgo internally (Deno, `fork-ts-checker-webpack-plugin`, `tsgolint`) are the reference with packaging around it.
- Flow and Hermes check Flow, not TypeScript.

New checkers can be added by opening an issue (see DESIGN.md, "Adding a checker").
