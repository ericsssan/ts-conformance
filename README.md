# ts-conformance

How closely do TypeScript type checkers match TypeScript? A neutral harness and public results.

## Disclaimer

ts-conformance is an independent project. Apart from ez-checker, which is maintained by the same person as this project, it is not affiliated with or endorsed by the authors of the checkers it measures.

The adapters are written or configured by this project, and some run the checker's own tools. They may be wrong, or use a checker differently than its authors would.

A score measures agreement with the official TypeScript tests of a pinned TypeScript release, through these adapters. The checker version is shown with each result. A score is not a judgment of a checker's overall quality.

Maintainers and users are welcome to criticise, correct or ask for changes through an [issue](https://github.com/ericsssan/ts-conformance/issues) or pull request.

## Goal

Several projects reimplement the TypeScript type checker, and TypeScript 7 (the Go compiler, tsgo) is now the reference. None of them publishes, on a common footing, how often it gives an expression the same type as TypeScript.

ts-conformance takes every expression in TypeScript's own test corpus, asks each checker for its type, and compares the answer with the type tsgo prints in its `.types` baselines. It reports three numbers per checker:

- **coverage**: how many expressions the checker gives any type;
- **exact match**: how many types are the same string as tsgo's;
- **normalised match**: how many are the same after a small, published normaliser (whitespace, union member order) is applied to both sides.

Results will be refreshed weekly by CI against a pinned TypeScript release and published as a static site on GitHub Pages, with history and per-category breakdowns.

## Status

**Building M1.** The harness can fetch the pinned corpus, parse tsgo's `.types` baselines into tier 1 reference records and run the tier 1 self-check. The pinned tsgo can also be run through the adapter protocol as a [reference row](adapters/tsgo/README.md), which CI does. CI also builds and tests the [Ezno adapter](adapters/ezno/README.md). A [weekly workflow](harness/README.md#weekly-workflow) runs every adapter. No results are kept or published until the [launch rule](docs/DESIGN.md#9-milestones) is met. `harness site` builds the [results pages](harness/README.md#results-pages) from local run summaries; nothing publishes them.

```sh
go build -o harness/harness ./harness/cmd/harness
harness/harness fetch                         # shallow, sparse checkout into ~/.cache/ts-conformance
harness/harness selfcheck --out /tmp/ref      # reference records + counts, scored against themselves
```

See [harness/README.md](harness/README.md).

- [docs/DESIGN.md](docs/DESIGN.md): reference data, adapter protocol, metrics, CI, site, limitations.
- [docs/CHECKERS.md](docs/CHECKERS.md): how tsgo produces its baselines, and which checkers can be compared and on what.
- [Roadmap (#5)](https://github.com/ericsssan/ts-conformance/issues/5) tracks milestones M1 to M4.

## Disclosure

The maintainer of ts-conformance also maintains [ez-checker](https://github.com/ericsssan/ez-checker), one of the checkers measured here. Every checker goes through the same adapter rules and scoring, and the site orders checkers alphabetically. No results are published yet. Once the [launch rule](docs/DESIGN.md#9-milestones) is met, per-expression results will be published so anyone can check them.

## License

MIT for this repository's code. The TypeScript test corpus and baselines it reads are Apache-2.0 (microsoft/TypeScript).
