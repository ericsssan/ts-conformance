# harness

The ts-conformance harness (DESIGN.md 5.1). Written in Go, with `golang.org/x/text` for Unicode normalization of archive name comparisons.

**Why Go.** DESIGN.md 5.1 asks for no runtime beyond what GitHub Actions images provide, deterministic output and streaming. Go is preinstalled on the runner images (and pinned here through `go.mod` and `actions/setup-go`), and builds one static binary. It is also the language of tsgo itself: the tier 2 span dumper (DESIGN.md 2.2) has to be a Go file built inside a checkout of the pin, and the tier 1 parser ports tsgo's baseline writer and test-case splitter (Go `regexp` semantics included) line for line, which is easiest to keep faithful in the same language.

## Commands

The [Tier 2 span dumper README](../tools/span-dumper/README.md) covers building the dumper and running the separate `span-roundtrip` command.

```
harness fetch
harness reference --out DIR [--filter GLOB]
harness selfcheck [--out DIR] [--filter GLOB]
harness archive --out DIR
harness archive --check
harness verify [--inputs FILE] [--answers FILE]
harness run --adapter NAME --out DIR [--build DIR] [--sandbox container|local] [--runtime docker|podman] [--image IMG [--unpinned-image]] [--baselines DIR] [--checker-version V] [--filter GLOB] [--sample N] [--no-test-log] [--entries] [--normaliser-impact]
harness run-diff OLD_DIR NEW_DIR
```

Corpus commands first load and validate `corpus.lock` and `harness.toml` (`--lock`, `--config` to point elsewhere). `run-diff` reads the two run directories directly.
When scoring, the normaliser treats semicolons and commas as equal separators between object type members.

`reference`, `selfcheck --out` and `run` clean the output path before checking it and resolve symlinks before writing. The directory must be absent or empty. The macOS companion file `._.harness-claim` is ignored when checking for emptiness. Each command holds `DIR/.harness-claim` while writing and removes its own claim on normal exit. An existing claim is reported by name. A signal can leave a claim behind. Remove a leftover claim only after confirming no harness run is using the directory.

- `fetch` checks out the pin from `corpus.lock` into `$TS_CONFORMANCE_CACHE`, else `$XDG_CACHE_HOME/ts-conformance`, else `~/.cache/ts-conformance`: one directory per commit, each a depth-1, blobless fetch of exactly that commit with a sparse checkout of only the `.types` and `.errors.txt` baselines, the test-case directories of the pinned suites, `tests/lib` and the lib files (`tsc/internal/bundled/libs/*.d.ts`). For the `submodule` layout (v7.0.x) the test cases come from the `tsc/_submodules/TypeScript` gitlink commit, which is checked against `submodule_commit` in the lock; for the `promoted` layout (v7.1 and later) they are in the same checkout. A finished checkout is stamped and reused. Each git command that uses the network is limited to 4 minutes and tried up to 3 times. An interrupted or failed fetch resumes when run again.
- `reference` writes, per baseline variant, `DIR/types/<suite>/<variant>.jsonl` (one record per entry, DESIGN.md 2.3), `DIR/tests/<suite>/<variant>.json` (the test's files and the variant's options, what an adapter is sent) and `DIR/queries/<suite>/<variant>.jsonl` (the records without types), plus `DIR/counts.json`.
- If `reference` or `selfcheck --out` fails without `--filter`, it removes `DIR/types/`, `DIR/tests/`, `DIR/queries/` (each with everything in it) and `DIR/counts.json`, then `DIR` itself only if the run created it and it is empty; anything else there stays. The counts and results are still printed if the run got that far.
- `selfcheck` builds the reference, reads every JSONL file back, and scores each record against its own type; the constant `any` row (DESIGN.md 4.4) is scored in the same pass. Every entry that would be sent to a checker must match exactly and normalised, and the counts must stay within the `selfcheck_*` limits in `corpus.lock`, which are tied to `typescript_commit`: moving the pin without re-measuring them fails to load. This checks the parser and the scorer only (DESIGN.md 4.4). Nothing is written unless `--out` is given.
- `archive` builds `DIR/inputs.tar.gz` (`tests/` and `queries/`, no types) and `DIR/answers.tar.gz` (`types/`) in one pass and prints their sha256 for `corpus.lock`. Each is a tar of regular files with fixed metadata in a fixed order, starting with TypeScript's `LICENSE.txt` and `ThirdPartyNoticeText.txt` read from the pinned commit's blobs, not the working tree (Apache-2.0 section 4) and ending in `manifest.json` (pin, parser version, sha256 of every other file including the two license files; the inputs manifest also lists the pin's lib files, the answers manifest the counts). The sha256 is of the uncompressed tar, whose bytes depend only on the content; gzip is transport only and its bytes, which can change between Go releases, are never hashed. `archive --check` builds both in memory, writes nothing, and fails if either hash differs from `corpus.lock`; the `archives` CI job runs it after a fresh `harness fetch` (about 50 MB, under a minute).
- `verify` stats each archive and refuses one over 64 MiB compressed, decompresses it into memory and refuses a tar over 512 MiB (about 148 MiB each at v7.0.2; peak memory is about 300 MiB for both archives at v7.0.2, and up to about 1 GiB per archive at the caps, since the tar is held in memory to hash it before any header is parsed), then compares the tar's sha256 with `inputs_sha256` / `answers_sha256` in `corpus.lock` before parsing any tar header. Only then does it read the entries (regular files, clean names with no `..`, each body exactly its header size, size caps) and check the manifest against them. Archive names must be valid UTF-8 before `verify` checks for duplicates using case folding and NFC normalization. A manifest never vouches for its own archive.

- `publish-check SUMMARY.json...` fails unless every summary may be published from this checkout (`--lock`, `--config`, `--adapters` point elsewhere). It accepts only a complete run of the pinned inputs:
  - not `debug_only`, `partial` or `aborted`, run in a container, `selfcheck_passed`, and test statuses that add up to `tests`;
  - `lock_sha256` and `config_sha256` are the sha256 of `corpus.lock` and `harness.toml`, and `typescript_tag`, `typescript_commit`, `parser_version` and `normaliser_version` are this checkout's and harness's;
  - `inputs_sha256` and `answers_sha256` equal the values in `corpus.lock`. `run` computes them by building both archives (hash only) from the reference stream it sends and scores, so a run that left out or changed a file does not match;
  - `adapter_sha256` is the sha256 of every file in `adapters/<checker>/` (names and contents; a stray file there changes it), `repository` and `kind` are its `adapter.toml`'s, and `image` is the digest-pinned image it names, so an `--image` override is refused;
  - `checker_version` is set, is a commit (7 to 40 hex digits) or a release tag with a version number of two or more parts (`v1.2.3`, `release/ezno-0.0.23`, also under `refs/tags/`), either optionally with a commit in parentheses, and equals the pinned one where the repository pins it. `run` refuses any other too. The check is of the form only: it does not look the tag or commit up. Where the adapter has a `Cargo.toml` (ezno), its `version` holds only while `Cargo.toml` and `Cargo.lock` pin the crate version that `cargo_pin` in `adapter.toml` names, locked once and from crates.io, with no `[patch]` or `[replace]` in `Cargo.toml`.

  The file must hold exactly what `run` would write for the values in it: a missing, null or unknown field or metric, a name in another letter case, or a derived metric (`declined`, `wrong`, `precision`) that does not follow from the counts is refused, as are any object with two keys that differ at most in case, an unknown status name and negative counts. So are these metrics: in `all`, `unambiguous` or `no_error_tests`, `exact` over `normalised`, `normalised` over `covered`, `covered` over `n` or `trivial_matches` over `normalised`; a subset, or what `all` has beyond it, that breaks those rules; no entries in `all` or `unambiguous`; and more `placeholder_answers` than `all` declined. Other numbers are not checked against each other. Errors that repeat bytes of the file are Go-quoted. These are the run's own records: the check catches a run of something else, not an edited file, and it does not inspect the binaries in `--build`. Whatever publishes results runs it first.
- `run` runs one adapter over the pinned corpus and scores it, in one pass: the reference is built from the cache, each test variant is sent to the adapter as it is built, and the self-check scores the same stream. It writes `DIR/summary.json` (the checker's metrics, test statuses, sandbox), `DIR/selfcheck.json` and `DIR/counts.json`, and prints the headline numbers (coverage, exact, normalised, precision, declined) each with its unambiguous-only value next to it. A baselines tool's output is logged only when the run fails, and never with `--no-test-log`. A protocol adapter runs from `--build`, the directory holding what `adapters/<name>/adapter.toml` names under `{build}`; a baselines adapter (tsrs) runs from `--build` too, or is read from `--baselines DIR` that the checker already wrote (marked `debug_only`: the harness did not see how it was made). With `--sandbox local` the tool runs **unsandboxed on the host** with your user's access, for debugging only. `--sandbox container` (the default) needs a docker or podman server and refuses to fall back; `--sandbox local` is for debugging and its summary says `debug_only`. `summary.json` records the checker's version (`checker_version`, also printed with the numbers): `version` in `adapter.toml` where the repository pins the checker (ez-checker, ezno, tsrs), the pin for the tsgo row, else what `--checker-version` gives (the release tag or commit of what is in `--build`). Without one the run works but is not publishable. A SIGTERM or SIGINT that arrives before the results are written means no `summary.json` is written. A run stops sending tests after `max_consecutive_failures` failures in a row (the rest score as no answers, the summary says `aborted`, and the command exits non-zero).

`summary.by_suite` counts entries by the pinned reference baseline's suite, including entries the checker did not answer. `publish-check` requires one bucket per suite in `corpus.lock` when the breakdown is present. For both `summary.by_suite` and `summary.by_language`, each bucket must have valid counts and the buckets must sum to `summary.all`. Older summaries may omit either breakdown. The 1 MiB limit applies to all summaries.

Use `harness run --normaliser-impact` to record `summary.normaliser_impact`,
as the [weekly workflow](#weekly-workflow) does.
It counts normalised-only matches by the first matching stage, in this
order: `whitespace`, `member_order`, `separators`. A match that needs several
rules counts once, at the stage where the two strings first agree. See
[DESIGN.md 4.2](../docs/DESIGN.md#42-the-normaliser) for what each stage does.
`publish-check` accepts summaries without this field. When present, all three
counts must be non-negative integers and sum to `all.normalised - all.exact`.

`run --adapter tsgo` is the [tsgo self-check](../adapters/tsgo/README.md): it also fails on any answer that differs from the reference, or on more unanswered queries than `corpus.lock` allows.

### Compare local runs

Add `--entries` to both `run` commands. This writes `entries.jsonl`, with one `[id, outcome]` pair per scored reference entry, and records its SHA-256 in `summary.json`. Outcomes are `exact`, `normalised` (a match after normalisation only), `wrong` and `null` (declined). When a baseline repeats a reference ID, subsequent occurrences get a suffix such as `#occurrence=2`. Runs made without `--entries` need to be rerun to collect outcomes.

`harness run-diff OLD_DIR NEW_DIR` prints both checker versions, counts for the old-to-new outcome pairs, and the changed IDs in lexicographic order. The checker name, repository, kind, TypeScript tag and commit, reference archive hashes, parser and normaliser versions, and sample settings must match. Filtered runs can be compared when they scored the same entries from the same reference inputs. Each entry file must have exactly the IDs present in the other and must agree with its own summary's hash and outcome totals. The command refuses aborted runs, summaries over 1 MiB, and entry files over 128 MiB or one million rows, with a 16 KiB limit per row.

`run --sample N` sends and scores only about one test in N, picked by a hash of the test's name, so every run and every adapter get the same ones. The reference, its self-check and the archive hashes still cover the whole corpus. The summary says `partial` and records `sample`, so it is not publishable, and the run fails if the checker answered none of the sampled queries. For a baselines adapter the tool still runs over every test; only the scoring is sampled.

`--filter` restricts to baseline files matching a glob, for debugging; counts are then partial, and a filtered self-check exits non-zero with "partial run". Filtered commands keep the output files they wrote.

## Weekly workflow

`.github/workflows/weekly.yml` is generated from `adapters/` by `internal/workflow`, one job per adapter; `go test ./harness/internal/workflow -update` rewrites it, and the unit tests fail if the committed file differs. Each job runs `adapters/<name>/build.sh docker <work>`, which pins the checker and checks the hash of what it downloads, then `harness run --normaliser-impact` in the container sandbox. It runs on Mondays at 04:00 UTC, on manual dispatch and, with `--sample 20`, on pull requests that touch the harness or an adapter. Jobs have a read-only token, no secrets and no cache. A full run is checked with `publish-check`. No results are kept or published until the [launch rule](../docs/DESIGN.md#9-milestones) is met: the summary stays on the runner, nothing is uploaded and the printed numbers are dropped.

Setting the repository variable `PUBLISH_SITE` to `true` changes what a full run keeps. Each checker job then uploads its `summary.json` (kept 7 days) and reports its sha256, and a `site` job builds the results pages from them with `site --results` and uploads them as the artifact `site`. Artifacts of this repository can be downloaded by others, so the variable stays unset until the launch. The `site` job fails if a checker has no result, and still uploads the pages; without the tsgo row it writes none. The jobs run with `--no-test-log`, so the `run` step logs no test name and no checker output. A failed run logs its errors and exit status and, where it got as far as scoring, how many tests ended with each status. Workflow commands are turned off while an adapter builds. The build steps print their own output; ezno's runs the adapter's unit tests, so its log has their `cargo test` names.

## Results pages

```sh
harness/harness site --commit "$(git rev-parse HEAD)" --out <dir> <run dir>/summary.json...
```

Builds the overview, one page per checker and the methodology as static HTML in `<dir>`, which must not exist or be empty. It takes only summaries that `publish-check` accepts against this checkout, so a local, sampled or filtered run is refused. `--commit` is the commit the runs were made from, shown in the reproduce commands. Each page starts with the Disclaimer section of `README.md`, sets the Content-Security-Policy of DESIGN.md 6 and loads nothing but its own stylesheet; every value is escaped by `html/template`. An adapter needs a `scope` in its `adapter.toml`. 

With `--results <dir>`, and no summaries as arguments, it reads `<dir>/<adapter>/summary.json` for every adapter and uses a file only if it has the sha256 given by `--sha256 <adapter>=<hex>`, `publish-check` accepts it and it is of that adapter. An adapter without such a file keeps its row, marked as having no result, and the command exits non-zero after writing the pages. If that adapter is tsgo, nothing is written.

The command publishes nothing: see the [launch rule](../docs/DESIGN.md#9-milestones).

## Test inputs

- Options per variant follow the runner's `extractCompilerSettings` and `GetFileBasedTestConfigurations`: every `// @name: value` (names lower-cased, one trailing `;` dropped), with the options named in the variant (`foo(strict=true,target=es2015)`) set to the variant's values. A variant value the test does not list (or cover with `*`) is counted as `variant_mismatch` and fails the self-check. Values are sent as written; `filename`, `symlink` and `link` are file directives, not options.
- Files are sent by absolute virtual path, rooted at `/.src` or `// @currentDirectory`; a later file with the same path replaces the earlier one, as in the runner's map. Links from `// @symlink` and `// @link: target -> link` are listed separately.
- A test whose file, symlink or directory name has a `..` segment, a NUL byte or a backslash is written with status `invalid-path` and no files (DESIGN.md 3.2).
- Lib files: the inputs manifest lists every `tsc/internal/bundled/libs/*.d.ts` at the pin with its git blob id, read from the pinned tree (no blob fetch). The runner mounts them from the pin, read-only at `/pinned-lib` (see Container sandbox).

## Configuration

`harness.toml` at the repository root holds the harness-wide limits and ref policy (DESIGN.md 3.1, 3.2): per-test timeout, memory, disk, stdout and per-line caps, stderr cap, process count, local worker cap, and the ref policy with its fallback. Every key is required and range-checked; unknown keys are refused.

## Cache hardening

Before any git call on a reused checkout the harness reads `.git/config` and `config.worktree` (with `--no-includes`) and refuses any key outside an allowlist of what `git init`, `harness fetch` and `git sparse-checkout` write (`core.repositoryformatversion`, `filemode`, `bare`, `logallrefupdates`, `ignorecase`, `precomposeunicode`, `symlinks`, `sparsecheckout`, `sparsecheckoutcone`, `remote.origin.url`/`fetch`/`promisor`/`partialclonefilter`, `extensions.partialclone`/`worktreeconfig`/`objectformat`), most with a fixed value (`core.bare=false`, the origin is TypeScript's). Anything else, such as `core.worktree`, a filter driver or `include.path`, is refused. `git status` runs with `--ignored`, so a file dropped under an ignored path is caught. git runs with no `GIT_*` variable from the caller's environment. A symlinked cache root is refused as such; group or other write on the root is refused, read is allowed (the corpus is public).

## Tier 1 parsing

- Test cases are decoded as tsgo's VFS does (UTF-16 by BOM, UTF-8 BOM dropped) and split into files as tsgo's runner does (`// @name: value` directives removed, `@filename` starts a file, lines joined with `\n`, leading blank lines dropped). Relative file names are rooted at `/.src`, which is what the runner uses at the pin.
- Each `=== file ===` section is aligned line by line with the file's ECMAScript lines (the writer may insert one blank line before a chunk of source), which gives each entry its zero-based line.
- Split and anchoring follow DESIGN.md 2.2: every ` : ` is tried, a split fits when its left side matches the source at a token boundary on the entry's line (line breaks removed), the longest fitting split wins and more than one fit is `ambiguous_split`; entries with the same line and text take candidates in order, with `ambiguous_anchor` and `unanchored` when the counts differ.
- At the TypeScript 7.0.2 pin, reference records use the dumper spans for 25 unambiguous entries and for 1,706 ambiguous entries whose text anchor differs; the latter keep their ambiguous flag. For all of these queries, baselines adapters match using the original text anchors. Ambiguous entries in cases the dumper audit skips or reports as mismatched keep their text anchor. A build without `--filter` at that pin fails if a listed span matches no record.
- Entries with empty text are zero-width nodes from error recovery and are always `unanchored` (`empty_text` in the counts).

## Runner

`internal/runner` drives one adapter over the protocol of DESIGN.md 3.2: it starts the adapter once (an argv list, never a shell, with only `PATH`, `LC_ALL=C` and a fresh temporary `HOME` in its environment), writes one JSON request line per test variant and reads one reply line. The adapter runs in a sandbox: a container (below) or, for debugging, local mode. Per test, from outside the adapter:

- **timeout** (`timeout_seconds`): the container is killed (the runtime kills its whole cgroup); locally the adapter's process group gets SIGKILL;
- **memory** (`memory_bytes`): the container's cgroup `memory.max` (swap the same); an OOM kill of the adapter or of any process in the container (cgroup `memory.events` `oom_kill`) during the request is scored `oom`. Locally the group's resident set is sampled every 250 ms with `ps`, an approximation;
- **stdout** (`stdout_bytes`, `stdout_line_bytes`): the harness counts bytes as it reads and stops at the caps (`output-limit`);
- **stderr** (`stderr_bytes`): the first bytes per test are kept for the log, the rest is drained and dropped (drained concurrently, so a line written just before a reply may be filed under the next test).

Output the adapter writes after its reply is a protocol error if it arrived with the reply; if it arrives later, the adapter is restarted before the next request so the stray line is never read as the next test's reply. After `max_consecutive_failures` tests in a row end with the adapter killed, the run stops.

A reply must be one JSON object with exactly `test`, `status` and `results`, for the test asked, with an adapter status (`ok`, `crash`, `parse-error`, `unsupported-options`) and results only with `ok`. The decoder rejects repeated `results` fields and replies with more results than sent queries. Result ids follow the rules in `internal/score`. Invalid replies are scored as `protocol-error`. After a limit, a protocol error or the adapter exiting (`crash`), the group is killed and the adapter restarted for the next test.

Options are sent as JSON string values, as written in the test (`// @target: es5` is `"target": "es5"`); they never pass through a shell. Before sending, the runner checks option names (lower-case identifiers) and values (no NUL or line break, at most 4 KiB) and checks each option the pinned corpus uses against an option table (`internal/runner/options.go`): booleans are `true` or `false`, enums (`target`, `module`, ...) one word, lists (`lib`, `types`, ...) comma-separated words or paths, numbers digits. Other names (harness directives, deliberate unknown options in tests) get the generic checks only. Every file, symlink and query path must be absolute with no `..` segment, NUL or backslash.

**Adapter output is untrusted.** Its stderr, and any detail or reason the harness prints, is printed only as Go-quoted ASCII strings, one per line (`internal/safetext`), so ANSI escapes, invalid UTF-8 and GitHub `::` workflow commands never reach a terminal or a CI log. Per-test error detail is capped at 512 bytes before quoting. At most 10 stderr lines per test and 50 tests are logged per run, and none with `--no-test-log`.

### Container sandbox

`--sandbox container` runs the adapter with `docker run` or `podman run` (DESIGN.md 3.2): `--init` (a minimal pid 1 that reaps zombies), `--network none`, `--ipc none`, `--read-only` root, the adapter build bind-mounted read-only at `/adapter`, `--memory` and `--memory-swap` at `memory_bytes` (cgroup `memory.max`), `--pids-limit` at `pids` (`pids.max`), `/work` (working directory and `HOME`) a tmpfs of `disk_bytes`, mounted exec so adapters may unpack helper binaries there, and `/tmp` a 16 MiB tmpfs, user 65534, `--cap-drop ALL`, `no-new-privileges`, and no environment but `PATH`, `LC_ALL` and `HOME`. On timeout, crash or protocol error the harness runs `kill --signal KILL` and `rm --force` on the container, so processes that `setsid` or double-fork out of the adapter's process group die with it (tested in `TestContainerSandbox`, which runs only with `TS_CONFORMANCE_CONTAINER_TEST=1`). There is no `--rm`: an OOM-killed container stays until its state is read, then the harness removes it. Every container carries labels with a random run id, this host's name (and machine id and pid namespace, where there are these), the harness pid and start time, and its creation time. SIGINT and SIGTERM kill the adapter (container or local process group) and remove temporary files before the harness exits with 130 or 143; a kill or removal already under way is waited for. Signal cleanup can take about 12 s when the runtime is slow (two 5 s `kill`/`rm` timeouts and a wait for the runtime client before a last `rm --force`, which catches a container created just as the signal came); failed cleanup calls are logged, quoted and capped at 512 bytes per part. The last `rm --force` is best effort: its wait for the runtime client races the runner's own wait. Containers left by builds before the pid namespace was added to the host label are never swept; remove them once by hand with `docker rm --force $(docker ps -aq --filter label=ts-conformance-run)` (or `podman`), but only when no harness run is active on this daemon, including runs from other hosts sharing it: the command removes every labelled container. At start `harness run` removes only labelled containers from this host whose harness pid is gone, whose start time is not this process's and that are older than ten minutes, so runs from other hosts sharing a daemon keep theirs. Limit: two hosts with the same hostname and no machine id or pid namespace to tell them apart (for example two Macs on one remote daemon) look like one host, so one may sweep the other's container if that harness's pid is not alive on the sweeping host and the container is over ten minutes old. Every `inspect`, `exec`, `kill` and `rm` call has a 5 s timeout. OOM: the cgroup's `oom_kill` count is read before each request and about once a second during it (from the host cgroup file when the runtime is local to a Linux host and that cgroup path names the container id, else with `/bin/cat` by absolute path inside the container), and a rise during the request is evidence of an OOM kill, as is an `OOMKilled` report from the runtime. If both the host cgroup read and the `/bin/cat` fallback fail (for example both time out at the pids limit) and the runtime does not report `OOMKilled`, an OOM kill scores `timeout` or `crash`, and an OOM kill that lands late from one request can count against the next. The image in `adapter.toml` and `--image` must be pinned by digest (`@sha256:` and 64 hex digits); `--unpinned-image` accepts a tag for debugging and records `image_pin: "unpinned"` and `debug_only` in `summary.json`. The pinned lib files are read from their blobs in the pinned commit, not the working tree, and bind-mounted read-only at `/pinned-lib` for every adapter, protocol and baselines (not `/lib`, which belongs to the image). Local mode has no mount. stdout and stderr are read by the harness under the same caps as above.

The tmpfs lives as long as the container, so the disk cap covers the adapter process across tests. Writes fail inside the adapter when the tmpfs fills up. If the adapter exits before a complete reply and the runner sees the resulting I/O error, the test counts once as `crash` and each query has no answer with reason `crash`. If the reply deadline fires first, the test counts as `timeout`. The runner checks for an OOM kill in both cases and records `oom` when it detects one. A complete reply follows the usual protocol rules. There is no separate `disk-limit` status in run summaries.

### Local mode

`--sandbox local` runs the adapter on the host with the timeout and output caps only: no network, disk, process-count or filesystem isolation, memory only sampled. **Local mode can leak processes**: a process that calls `setsid` or `setpgid` leaves the adapter's process group, is not killed on timeout or at the end of the run, and keeps running. Use it for debugging an adapter, never for published numbers (the summary is marked `debug_only`).

## Adapters

Adapters live in `adapters/<name>/` (DESIGN.md 3.1); `internal/adapter` reads `adapter.toml` (`name`, `repository`, `kind`, `run`, `image`, `lib`, `maintainers`, `placeholders`, `version`, `cargo_pin`, `scope`, and for baselines adapters `env` and `output_suffix`; unknown keys refused).

- **protocol** adapters speak DESIGN.md 3.2 over stdin and stdout. `run` is an argv list; `{build}` is the build directory (`/adapter` in the container).
- **baselines** adapters write `.types` baselines for the whole corpus (`{tests}` in, `{out}/<suite>/<variant>.types` out, or `<variant>` plus `output_suffix`; `run` and `env` may name both). In the container, `{tests}` is `/corpus`, which holds only the corpus's `tests/` directory, mounted read-only, and `{out}` is `/out`, a writable bind mount of a fresh temporary directory: the expected answers are not mounted. Each `/out/<suite>` is a mount of its own, so the tool cannot rename or replace it, and the harness restores the modes of its directories before reading and removing them. The writable directory has no size limit of its own: the harness measures it about once a second and kills the tool over 1 GiB or 200,000 entries or when its filesystem has under 2 GiB free (a burst can overshoot between measurements, and deleted files still open are seen only by the free-space check: this is polling, not a quota), and a file over 64 MiB fails the run afterwards (a `.types` file over 8 MiB or 200,000 lines, or with a section line over 256 bytes or not printable, is that test's `parse-error`: parsing costs memory many times the file's size; so is one with a section repeated more often than the test case names that file, since each section rebuilds the file's source), the tool's one run is killed after 30 minutes, and per-test limits are the tool's own flags. A tool may exit 0 or 1. The harness checks the output tree (regular files with one link only), parses each file with the reference parser against the same test case, and an entry answers the reference entry with the same file, line, text and text anchor. A test with no `.types` file is `crash`, an unparsable one `parse-error`.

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
| `internal/runner` | the adapter protocol, per-test limits, container sandbox and local mode, option table |
| `internal/adapter` | reads `adapters/<name>/adapter.toml` |
| `internal/safetext` | quotes adapter output before it is printed or logged |
| `internal/score` | coverage, exact, normalised, unambiguous-only and no-error-test metrics; result-id rules; constant `any` row |

## Testing

Run `go test ./...` and, for `internal/runner`, `go test -race ./harness/internal/runner` before pushing; CI runs both.
