# Bunpō CLI reference

Reference for `bunpo` and `bunpo-server`. Standard output carries test paths for `bunpo split` and reports for `bunpo estimate` and `bunpo summary`. Every command writes status and error messages to standard error. For the live-queue HTTP contract, see [docs/queue-protocol.md](queue-protocol.md). For deploying `bunpo-server` or the Cloudflare Worker, see [docs/self-hosting.md](self-hosting.md).

## Exit codes

| Binary | `0` | `1` | `2` |
| --- | --- | --- | --- |
| `bunpo` | Success, `version`, or `-h` | Check or build failed (`verify`, `merge`, partial `record` overlap or tests run on an empty shard, `--queue` non-`passed` verdict or runtime error) | Bad usage, invalid flags, missing env vars, invalid input, or `record` report matching none of the manifest |
| `bunpo-server` | Clean shutdown (`SIGINT`/`SIGTERM`) or `-h` | Listen failure, `--data` load/runtime error, or shutdown error | Bad flags, unexpected arguments, or invalid/missing tokens |

## Commands

### `bunpo split`

Reads test identifiers from standard input — whole test files, Go packages, or sub-file cases in `file::selector` form (cleaned to canonical POSIX form on the file part, so `./a.py::test_one` is accepted as `a.py::test_one`; mixing `<file>` and `<file>::<selector>` in one run is rejected) — or reads `plan.json` with `--plan`, prints this machine's share to standard output, and writes `manifest-<index>.json` into `--dir`.

```sh
find tests -name 'test_*.py' | bunpo split --index 0 --total 4
```

| Flag | Default | Description |
| --- | --- | --- |
| `--dir` | `.bunpo` | Directory for Bunpō's files |
| `--index` | `BUNPO_INDEX` or CI env | This machine's 0-based index (`0` to `total-1`) |
| `--total` | `BUNPO_TOTAL` or CI env | Number of parallel machines (`1` to `256`; optional with `--plan`, still cross-checked if set) |
| `--speeds` | `BUNPO_SPEEDS` | Comma-separated positive decimal speed per machine relative to a speed-`1` reference (e.g. `1.6,1`; optional spaces around commas; higher is faster). Rejected with `--plan` (inherited `BUNPO_SPEEDS` is ignored with `--plan`) |
| `--plan` | `false` | Take this machine's share from `plan.json` instead of stdin (fails exit `1` if `plan.json` has a different run ID) |
| `--run-id` | `BUNPO_RUN_ID` or CI env | Identifier for this CI run (empty when unset locally; explicit `""` is exit `2`) |

### `bunpo estimate`

Reads the current test list from standard input, one identifier per line, and prints a comparison for 1 through `min(--max-machines, tests)` equal-speed machines. Unset `BUNPO_SPEEDS` before running it. The command creates no files or directories and leaves existing plans and timings alone.

```sh
bunpo estimate --max-machines 12 --setup 30s --target 5m --format json < tests.txt
```

| Flag | Default | Description |
| --- | --- | --- |
| `--dir` | `.bunpo` | Read `timings.json` here. A missing directory or file means no history. |
| `--max-machines` | `8` | Plain decimal integer from `1` to `256` |
| `--setup` | `0s` | Nonnegative setup time per machine |
| `--target` | unset | Positive finish time, including setup |
| `--format` | `text` | `text`, `markdown` or `json` |

Both durations must be whole milliseconds and at most 30 days (`720h`). Invalid input exits `2`. An unavailable estimate or a missed target exits `0`, so check the result before setting a CI matrix size.

#### JSON output (version 1)

| Field | Meaning |
| --- | --- |
| `version` | `1` |
| `status` | `ok` for full coverage, `partial` for a prediction with missing timings, `no_history` if no current test has a timing, or `no_positive_durations` if all known times are zero |
| `tests`, `timed`, `unknown` | Current test count and counts with and without timings |
| `fill_ms` | Median of known times in this list, used for each unknown test |
| `setup_ms`, `target_ms`, `max_machines` | Requested settings. An omitted target is `null`. |
| `total_test_ms` | Sum of test times including estimates for unknown tests |
| `longest` | Longest test as `{test, duration_ms}`, or `null` |
| `estimates` | One row per machine count in ascending order |
| `fastest_machines` | Machine count with the earliest finish. Fewer machines win ties. |
| `target_met` | Whether any row meets the target, or `null` without a target or prediction |
| `recommended_machines` | Fewest machines with `finish_ms <= target_ms`, or `null` if none qualify. Without a target, equals `fastest_machines`. |

Each row gives `machines`, the busiest machine's test time (`test_ms`), elapsed time (`finish_ms = test_ms + setup_ms`) and total runner time (`runner_ms = total_test_ms + machines × setup_ms`).

With `partial` coverage, Bunpō still produces rows and warns in text and Markdown. JSON callers can check `status`. With `no_history` or `no_positive_durations`, `estimates` is `[]` and `longest`, `fastest_machines`, `target_met` and `recommended_machines` are `null`. If a prediction misses the target, `fastest_machines` still gives the fastest option. See [CI cost](ci-cost.md) for fallback choices.

### `bunpo plan`

Reads the full test list from standard input, splits once for all machines, and writes `plan.json` into `--dir` so every machine running `bunpo split --plan` uses the exact same split.

```sh
find tests -name 'test_*.py' | bunpo plan --total 4
```

| Flag | Default | Description |
| --- | --- | --- |
| `--dir` | `.bunpo` | Directory for Bunpō's files |
| `--total` | `BUNPO_TOTAL` | Number of parallel machines (`1` to `256`; ignores CI provider totals) |
| `--speeds` | `BUNPO_SPEEDS` | Comma-separated positive decimal speed per machine relative to a speed-`1` reference (e.g. `1.6,1`; optional spaces around commas; higher is faster) |
| `--run-id` | `BUNPO_RUN_ID` or CI env | Identifier for this CI run, written into `plan.json` and checked by `split --plan` |

### `bunpo record`

Reads one or more JUnit XML or two-column timing reports, checks reported files against `manifest-<index>.json`, scales observed durations by the machine's speed factor from the manifest back to speed-`1` baseline units (rounded half-up once per file), and writes `report-<index>.json` into `--dir`. Fails with exit `1` if some reported files were not assigned to this machine (or if the machine was assigned no tests but reports name files), and with exit `2` if none of the reported files match the manifest (likely wrong `--index`, `--file-from`, or `--path-prefix`) or if a scaled duration exceeds 30 days.

```sh
bunpo record --index 0 junit.xml
```

| Flag | Default | Description |
| --- | --- | --- |
| `--dir` | `.bunpo` | Directory for Bunpō's files |
| `--index` | `BUNPO_INDEX` or CI env | This machine's 0-based index, matching `split` |
| `--format` | `junit` | Report format: `junit` (JUnit XML) or `lines` (`path<ws>ms`, `path<ws>-`, or `path<ws>skip`) |
| `--file-from` | `file` | Where JUnit XML keeps each test's file path: `file`, `classname`, or `suite` |
| `--case-from` | `""` | Match JUnit `<testcase name>` as `file::name` for files split into sub-file cases (`name` only; requires `--format junit`) |
| `--path-prefix` | `""` | Relative directory prepended to every path in the reports (must not contain `::`) |

### `bunpo merge`

Folds every machine's `report-<index>.json` in `--dir` into `timings.json` (keeping up to 5 timed samples per file, pruning files unseen for 30 merges, and recording the last 30 non-empty merged run IDs), then removes the consumed report files. Fails with exit `1` if reports came from different runs, if any machine's report is missing, or if two reports overlap.

After merging, `merge` prints one compact `slowest:` line on standard error (top 3 timed files) and, when `GITHUB_STEP_SUMMARY` is set, appends a Markdown summary with the top 10 slowest files from `timings.json` (skipping with a warning if the summary exceeds 64 KiB or cannot be written; a summary error never changes the exit code). Both list only files that this merge's reports included, so a renamed or deleted file drops out at once instead of when it is pruned.

If every present report carries the same non-empty run ID and that ID is already in `timings.json`'s `merged_runs` list (for example after an interrupted merge or a re-run final job), `merge` leaves `timings.json` unchanged, removes the present reports, prints an info line on standard error, appends a single already-merged line to `GITHUB_STEP_SUMMARY` if set, and exits `0`. An empty run ID (typical local use) is never recorded or deduplicated.

```sh
bunpo merge --dir .bunpo
```

| Flag | Default | Description |
| --- | --- | --- |
| `--dir` | `.bunpo` | Directory holding `timings.json` and every machine's `report-<index>.json` |

### `bunpo verify`

Reads the full test list from standard input and verifies every `manifest-<index>.json` in `--dir`: matching run IDs, matching machine counts, matching input/timings digests, no duplicates, no missing files, and no extra files.

```sh
find tests -name 'test_*.py' | bunpo verify --dir .bunpo
```

| Flag | Default | Description |
| --- | --- | --- |
| `--dir` | `.bunpo` | Directory holding every machine's `manifest-<index>.json` |

### `bunpo summary`

Read-only command that reads `timings.json` from `--dir` and prints the slowest timed files (ordered by median descending, then path ascending, with min–max range or `—` for a single sample) to standard output. Fails with exit `2` if `--dir` or `timings.json` does not exist. For local flaky-test inspection on a live-queue build, use `bunpo --queue URL --build ID --status`.

```sh
bunpo summary --dir .bunpo
bunpo summary --dir .bunpo --format markdown --top 10
```

| Flag | Default | Description |
| --- | --- | --- |
| `--dir` | `.bunpo` | Directory holding `timings.json` |
| `--format` | `text` | Output format: `text` or `markdown` |
| `--top` | `10` | Maximum slowest files to list (`1` to `100`) |

### `bunpo --queue`

Runs in live-queue worker mode (pulling dynamically sized test batches from a queue server until the build finishes) or queries a build's status with `--status`. Plain `http://` is refused outside loopback unless `--allow-insecure-http` is set.

With `--status`, when the build finished with no unresolved tests or init conflicts, Bunpō pages `/tests` and counts each lease ID as one batch across all pages. It reports first and retry batches, expired and reported batches, retried tests, extra attempts and recoveries, median and maximum batch size, and median and longest elapsed time from lease to report. A pass after expiry counts as a recovery.

Bunpō prints a compact `flaky (passed on retry):` line on standard error if any test had a `failed` or `error` attempt followed by a `passed` attempt in the same build (an `expired` lease followed by a pass is not counted as flaky; at most 5 names plus `and N more`; note that `failed` is terminal on Bunpō's queue server). When `GITHUB_STEP_SUMMARY` is set, `--status` also appends a bounded Markdown summary (verdict, counts, batch statistics when available, flaky tests when paged, failed/unresolved tests, and top 10 slowest files; write errors warn without changing the exit code). Worker mode never writes `GITHUB_STEP_SUMMARY`.

```sh
# Worker mode (each machine)
find tests -name 'test_*.py' | \
  bunpo --queue "$BUNPO_QUEUE_URL" --build "$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT" \
    --index 0 --total 4 --report junit.xml -- bash run-batch.sh

# Final status job (writes report-0.json when resolved so bunpo merge can run)
bunpo --queue "$BUNPO_QUEUE_URL" --build "$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT" --status
```

| Flag | Default | Description |
| --- | --- | --- |
| `--allow-insecure-http` | `false` | Allow plain `http://` outside loopback (for private networks) |
| `--build` | *(required)* | Build identifier (`[A-Za-z0-9][A-Za-z0-9._-]{0,127}`, no `..`) |
| `--build-timeout` | `6h0m0s` | Build deadline (`lease-ttl` to `24h`) |
| `--case-from` | `""` | Match JUnit `<testcase name>` as `file::name` for files split into sub-file cases (`name` only; requires `--format junit`) |
| `--dir` | `.bunpo` | Directory for `timings.json`, batch files, and `report-0.json` |
| `--file-from` | `file` | Where JUnit XML keeps each test's file path: `file`, `classname`, or `suite` |
| `--format` | `junit` | Report format: `junit` or `lines` |
| `--index` | `BUNPO_INDEX` or CI env (optional) | Optional machine index metadata (`0` to `255`) |
| `--lease-ttl` | `1m0s` | Lease TTL duration (`10s` to `10m`, enforced by server) |
| `--max-attempts` | `3` | Maximum attempts per test file (`1` to `10`) |
| `--max-batch` | `200` | Maximum test files per lease (`1` to `200`) |
| `--min-batch-duration` | `0` | Worker only. Target predicted test time per batch in whole milliseconds from `0` to `24h`. Zero keeps guided batching. |
| `--path-prefix` | `""` | Relative directory prepended to every path in the reports (must not contain `::`) |
| `--report` | *(required in worker mode)* | Repeat for each required report. A missing, empty or invalid report makes the entire batch retryable. |
| `--run-id` | `BUNPO_RUN_ID` or CI env (`--status` only) | Identifier for this CI run written into `report-0.json` with `--status` (exit `2` if passed without `--status`) |
| `--status` | `false` | Print verdict and write `report-0.json` when build finished with no unresolved tests or conflicts |
| `--total` | `BUNPO_TOTAL` or CI env | Number of parallel machines in worker mode (`1` to `256`) |

If runner startup dominates short batches, [upgrade the server and clients](self-hosting.md#upgrading-the-queue), then try `--min-batch-duration 10s` on every worker in a new build. All workers must agree. Omit the flag with `--status`.

The server caps the requested minimum at one machine's share of pending first attempts. The 10 seconds refer to predicted test time. The target sets no launch delay or minimum runtime. If all pending predictions are zero, the server sizes batches by file count. `--max-batch` still applies and retries run alone. Larger batches can take longer to recover if a worker dies.

### `bunpo version` and `bunpo help`

- `bunpo version` (aliases: `-version`, `--version`): prints `bunpo <version>` and exits `0`.
- `bunpo help` (aliases: `-h`, `-help`, `--help`): prints usage summary and exits `0`.
- `bunpo <command> -h` or `bunpo --queue -h`: prints command flags and exits `0`.

### `bunpo-server`

Standalone HTTP server for the live queue and embedded web dashboard. Terminate TLS at a reverse proxy. Tokens are read only from environment variables, never flags. Run at most one process per `--data` directory.

```sh
bunpo-server --addr 127.0.0.1:8080 --data /var/lib/bunpo
```

| Flag | Default | Description |
| --- | --- | --- |
| `--addr` | `127.0.0.1:8080` | TCP address to listen on |
| `--data` | `""` | Directory for persistent CRC-32C build logs (omit for in-memory only) |

## Environment variables

| Variable | Used by | Purpose |
| --- | --- | --- |
| `BUNPO_INDEX` | `split`, `record`, `--queue` | Portable 0-based machine index (`0` to `255`). Overrides CI provider variables; overridden by `--index`. |
| `BUNPO_TOTAL` | `split`, `plan`, `record` (cross-check), `--queue` | Portable machine count (`1` to `256`). Overrides CI provider variables; overridden by `--total`. |
| `BUNPO_SPEEDS` | `split`, `plan` | Comma-separated positive decimal speed factors per machine relative to speed `1` (e.g. `1.6,1`; optional spaces around commas). Overridden by `--speeds`; ignored by `split --plan`. A nonempty value makes `estimate` exit `2`. |
| `BUNPO_RUN_ID` | `split`, `plan`, `--queue --status` | Portable CI run identifier (1 to 256 bytes, valid UTF-8, no control characters, not only whitespace). Overrides CI provider variables; overridden by `--run-id`. |
| `BUNPO_QUEUE_TOKEN` | `bunpo --queue`, `bunpo-server` | Write bearer token (`>= 16` bytes, distinct from read token). Fallback for `--status`. Stripped from child test command environments. |
| `BUNPO_QUEUE_READ_TOKEN` | `bunpo --queue --status`, `bunpo-server` | Read-only bearer token (`>= 16` bytes, distinct from write token). Preferred by `--status` and used in the browser dashboard. Stripped from child test command environments. |
| `BUNPO_TESTS_FILE` | Child command of `bunpo --queue` | Absolute path to the newline-delimited list of test files in the current lease (e.g. `.bunpo/queue-<runner-id>.txt`). |
| `GITHUB_ACTIONS` | `bunpo` | When `true`, formats warnings, errors, and notices as GitHub Actions workflow commands (`::warning::`, `::error::`, `::notice::`) and tailors missing-flag hints. |
| `GITHUB_STEP_SUMMARY` | `merge`, `--queue --status` | Path to append a bounded Markdown summary (at most 64 KiB). Treated strictly as an output sink (never changes `timings.json` or exit codes; write errors only warn). |
| `NO_COLOR`, `COLORTERM`, `TERM`, `WT_SESSION` | `bunpo` | Control ANSI label colors on terminal stderr (`NO_COLOR` non-empty or `TERM=dumb` disables color; `COLORTERM=truecolor` or `24bit` enables truecolor). |

### CI provider detection (index, total, and run ID)

For each value, precedence is: **explicit flag > `BUNPO_*` > CI provider**. An empty environment variable is treated as unset; passing `--run-id ""` explicitly fails with exit `2`. Index and total values must be plain decimal integers with no sign, leading zero, or whitespace. Run IDs must be 1 to 256 bytes of valid UTF-8 with no Unicode control characters and not only whitespace (spaces inside values such as Jenkins `BUILD_TAG` are allowed). Invalid values, half-set provider pairs, or two conflicting providers with no override exit `2` naming the variables involved. Whenever a value comes from the environment, Bunpō prints the source on standard error (never standard output).

| CI provider | Marker | Index variable | Total variable | Run ID variable | Notes |
| --- | --- | --- | --- | --- | --- |
| GitLab CI | `GITLAB_CI=true` | `CI_NODE_INDEX` | `CI_NODE_TOTAL` | `CI_PIPELINE_ID` | `CI_NODE_INDEX` is 1-based (`1..CI_NODE_TOTAL`) and converted to 0-based. Shard detection is skipped when `CI_NODE_INDEX` is unset (non-parallel jobs always set `CI_NODE_TOTAL=1`). |
| Buildkite | `BUILDKITE=true` | `BUILDKITE_PARALLEL_JOB` | `BUILDKITE_PARALLEL_JOB_COUNT` | `BUILDKITE_BUILD_ID` | 0-based; both index and total must be set on parallel steps. |
| CircleCI | `CIRCLECI=true` | `CIRCLE_NODE_INDEX` | `CIRCLE_NODE_TOTAL` | `CIRCLE_WORKFLOW_ID` | 0-based; both index and total must be set. |
| GitHub Actions | `GITHUB_ACTIONS=true` (when `FORGEJO_ACTIONS != true` and `GITEA_ACTIONS != true`) | — | — | `GITHUB_RUN_ID` | No attempt number, so "Re-run failed jobs" keeps one run ID across attempts. |
| Forgejo Actions | `FORGEJO_ACTIONS=true` | — | — | `FORGEJO_RUN_ID` (fallback `GITHUB_RUN_ID`) | Takes precedence over `GITHUB_ACTIONS=true` exported for runner compatibility. |
| Gitea Actions | `GITEA_ACTIONS=true` (when `FORGEJO_ACTIONS != true`) | — | — | `GITHUB_RUN_ID` | Takes precedence over `GITHUB_ACTIONS=true` exported for runner compatibility. |
| Woodpecker CI | `CI=woodpecker` | — | — | `CI_PIPELINE_NUMBER` | Per-repository pipeline number. |
| Jenkins | `JENKINS_URL` non-empty | — | — | `BUILD_TAG` | Shared across parallel/matrix stages in one build; internal spaces are allowed. |

Command rules:

- `bunpo split`: resolves index, total, speeds, and run ID from flags, `BUNPO_*`, or CI provider. Fails with exit `2` if index came from a CI provider whose total differs from an explicit `--total` or `BUNPO_TOTAL`. When any speed differs from `1`, canonical decimal speeds are hashed into the digest so every machine agrees on both the split and the speed-`1` recording baseline. Pick one machine class as speed `1` and keep it consistent across runs (changing which machine is `1` shifts stored baseline times until the 5-sample median refills), and do not share one `timings.json` between `--speeds` runs and unscaled runs from non-speed-`1` machines or `--queue --status`. With `--plan`, total is checked against `plan.json` (exit `2`), an explicit `--speeds` flag exits `2` (inherited `BUNPO_SPEEDS` is ignored), and the resolved run ID must equal `plan.json`'s `run_id` (exit `1` otherwise).
- `bunpo plan`: reads `--total`/`BUNPO_TOTAL` (ignoring CI provider totals, since upfront plan jobs are not parallel), `--speeds`/`BUNPO_SPEEDS`, and resolves run ID from `--run-id`, `BUNPO_RUN_ID`, or CI provider.
- `bunpo record`: resolves index only and copies `run_id` directly from `manifest-<index>.json` (never reads `BUNPO_RUN_ID` or provider run IDs). Cross-checks the manifest's machine count against a detected total only when the index itself came from the environment.
- `bunpo --queue`: in worker mode, an explicit `--total` or `BUNPO_TOTAL` wins over a differing CI provider total (allowing mixed fleets to share one build) and drops the provider index with an info line on stderr; `--run-id` is rejected with exit `2` without `--status`. With `--status`, Bunpō ignores index/total variables and resolves the run ID like `split` (never falling back to `--build`), stamping it into `report-0.json`.
- `bunpo verify` and `bunpo merge`: never read or validate CI environment variables, so cross-workflow artifact jobs (such as GitHub `workflow_run`) and local inspection of downloaded artifacts work unchanged. Instead, they require every manifest (`verify`) or report (`merge`) to carry the same `run_id` and fail with exit `1` naming the machines per run ID otherwise.

Run ID caveats:

- **Multiple merges in one CI run:** If a single workflow runs two sequential `bunpo merge` steps into the *same* `timings.json` (for example, unit tests followed by E2E tests sharing one cache), both inherit the same provider run ID and the second `merge` will skip as already merged. Pass distinct `--run-id` values (such as `"$GITHUB_RUN_ID-unit"` and `"$GITHUB_RUN_ID-e2e"`) or use separate caches.
- **Reusing a working directory.** `verify` and `merge` check agreement across files. A complete set from an earlier run can still agree if no shard reached cleanup. The commands that write plans, manifests and reports clear old output even on flag errors when they can identify it safely. Help and ambiguous output paths leave files alone. On persistent runners, use a fresh directory per run and restore only `timings.json`.

On CI systems without built-in parallel index environment variables, set `BUNPO_INDEX` and `BUNPO_TOTAL` in the job environment (or set `BUNPO_TOTAL` at the workflow's top-level `env:` so an upfront `bunpo plan` job and the matrix jobs share it). Complete tested workflow guides live in [docs/ci/](ci/):

- **GitHub Actions:**
  ```yaml
  env:
    BUNPO_INDEX: ${{ strategy.job-index }}
    BUNPO_TOTAL: ${{ strategy.job-total }}
  ```
- **Forgejo and Gitea Actions** ([docs/ci/forgejo.md](ci/forgejo.md)):
  ```yaml
  env:
    BUNPO_INDEX: ${{ matrix.shard }}
    BUNPO_TOTAL: "4"
  ```
- **Woodpecker CI** ([docs/ci/woodpecker.md](ci/woodpecker.md), with a `matrix.SHARD` list):
  ```yaml
  environment:
    BUNPO_INDEX: ${SHARD}
    BUNPO_TOTAL: "4"
  ```
- **Jenkins** ([docs/ci/jenkins.md](ci/jenkins.md), inside a declarative `matrix` with an `axis { name 'SHARD' ... }`, whose values are exposed as environment variables):
  ```groovy
  environment {
    BUNPO_INDEX = "${env.SHARD}"
    BUNPO_TOTAL = "4"
  }
  ```

## Sub-file identifiers (`file::selector`)

Any command that reads a test list (`split`, `plan`, `verify`, `--queue`) accepts a mix of whole test files (`tests/test_fast.py`) and sub-file cases (`tests/test_slow.py::TestBox::test_one`) in one run:

- Bunpō splits an identifier at the first `::`. The file part goes through normal path canonicalization; the selector must be non-empty valid UTF-8 with no NUL, CR, or LF and is kept verbatim (slashes, backslashes, spaces, and `..` inside parametrized names stay intact).
- Mixing a whole file (`<file>`) and a case from that file (`<file>::<selector>`) in the same run is rejected across static mode, `merge`, and the live queue so the file cannot run twice. `timings.json` allows old `<file>` entries and new `<file>::<selector>` entries to coexist while a dominant file transitions.
- To record timings, use `--format lines` (`path<ws>ms`, `path<ws>-` for failed, or `path<ws>skip` for skipped — note that trailing spaces/tabs in a selector cannot round-trip through `lines`) or `--case-from name` with `--format junit` when split files contain top-level `<testcase name="...">` cases. See the sub-file sections in [docs/guides/pytest.md](guides/pytest.md), [docs/guides/rspec.md](guides/rspec.md), and [docs/guides/playwright.md](guides/playwright.md).

## Files in `.bunpo/`

Every command opens `--dir` (default `.bunpo`) via `os.Root`, preventing path traversal or symlink escape.

| File | Format version | Written by | Read by | Purpose |
| --- | --- | --- | --- | --- |
| `timings.json` | Writes `2`, reads `1` or `2` | `merge` | `split`, `plan`, `estimate`, `merge`, `summary`, `--queue` | Versioned per-file timing history (up to 5 samples/file; pruned after 30 merges unseen) and the last 30 `merged_runs` IDs. |
| `plan.json` | `3` | `plan` | `split --plan` | Precomputed shards, `run_id`, per-machine `speeds`, and input/timings digest shared across machines. |
| `manifest-<index>.json` | `3` | `split` | `record`, `verify` | Machine's assigned files, machine count, `run_id`, `speed`, and input/timings digest. |
| `report-<index>.json` | `3` | `record`, `--queue --status` (`report-0.json`) | `merge` | Per-file observed durations (normalized to speed-`1` baseline, plus untimed failure markers) and `run_id`; removed by `merge` after folding. |
| `queue-<runner-id>.txt` | plain text | `--queue` | Child test command (`BUNPO_TESTS_FILE`) | Current leased batch's file paths, one per line; removed when `bunpo --queue` exits. |

**Upgrading `timings.json` from version 1 to version 2:** Bunpō reads existing version 1 timing caches (treating them as having no recorded `merged_runs`) and writes version 2 on the next `merge`. Because older `v0.1.x` binaries only read version 1, any branch still pinned to `v0.1.x` that restores a cache written by `v0.2.0` or later will fail with `timing file version 2; this build reads version 1`. Upgrade every branch sharing the cache, or bump the cache key prefix (for example from `bunpo-timings-` to `bunpo-timings-v2-`).

## Static mode vs. live queue

Static mode needs no server, starts each test runner only once per machine, and works on fork pull requests without secrets. Live queue mode runs a self-hosted queue server (`bunpo-server` or the Cloudflare Worker) and hands out batches as machines finish, reassigning work when a machine is slower, starts late, or gets killed.

| Condition | Recommended mode |
| --- | --- |
| Identical CI machines starting together | Static (`split`, `record`, `verify`, `merge`) |
| Fork pull requests without repository secrets | Static |
| Mixed-speed runners with known ratios starting together (e.g. x64 + ARM64) | **Static** with `--speeds` (or live queue if start delays or noise also matter) |
| Mixed-speed or noisy runners with unpredictable drift | Live queue (`--queue`) |
| Runners starting minutes apart behind CI queues | Live queue (`--queue`) |
| Spot or preemptible runners that can be killed mid-build | Live queue (`--queue`) |
