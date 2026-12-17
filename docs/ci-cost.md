# Choosing how many CI machines to run

Start with the time developers can afford to wait. If a five-minute test job
is fast enough, try the fewest machines that meet it. A faster run can still
consume more runner minutes.

## Count the repeated work

For equal runners starting together, let S be setup per shard and L be the
sum of the recorded durations assigned to a shard. With N shards, estimate

- time to the last shard as S + max(L)
- total runner time for tests as N × S + sum(L)

For example, suppose 16 minutes of tests split evenly and setup takes 30
seconds. Four machines finish in 4m30s and consume 18 runner minutes. Eight
finish in 2m30s and consume 20. A single six-minute file puts both above
five minutes. [Split that file into cases](guides/pytest.md#splitting-a-dominant-file)
before buying more parallelism.

These are model outputs. Measure setup from checkout through dependency
installation, service readiness and runner startup. Include repeated cleanup
and uploads if material. Count only time outside the reported test durations.
Check cold and warm runs separately. If four workers run inside each shard,
summed case seconds can far exceed elapsed time.

Add the plan, shared build and final jobs once each to runner time. For
elapsed time, follow the longest dependency path and include queue waits.
Cap the matrix at the slots you can actually get. Eight jobs in two waves
can lose to four jobs that start together. For a bill, apply your provider's
rounding and rates per job, including differences between Linux and macOS,
then account for storage and transfers.

## What real runs measured

In the [Playwright trial](trials/2026-11-22-souhib-github-actions-trial.md),
68 specs took 19m47s end to end on one machine and 9m58s on two with cold
timings. The warm plan predicted 4m42s on each. The slower browser job still
took 7m32s including setup. In the [iOS trial](trials/2026-12-08-ios-xcode-github-actions-trial.md),
the shared build took 5m41s, longer than either test job (4m08s and 3m08s).
Neither trial measured the savings from a dynamic matrix.

## A dynamic pytest matrix on GitHub Actions

Save this as `.github/workflows/pytest.yml`. It assumes Bunpō v1.1.0 or later
with `estimate` JSON version 1. Check `bunpo estimate --help`
before rollout. For an unreleased build, replace each setup action with
installation of the same tested binary. Use a clean workspace, list pytest
in `requirements.txt` and adjust discovery to match your suite. Give this
workflow its own timing cache prefix. Replace `main` with your default branch
so pushes to an open PR trigger only the pull request run.

The target covers each test job including setup. With complete history,
choose the recommendation, or the fastest candidate if the target is out
of reach. With missing, partial or all-zero history, use up to four machines,
capped at the number of files. Empty discovery, invalid output and command
errors must fail planning.

```yaml
name: Pytest
on:
  push:
    branches: [main]
  pull_request:
permissions:
  contents: read
defaults:
  run:
    shell: bash

jobs:
  plan:
    runs-on: ubuntu-latest
    timeout-minutes: 10
    outputs:
      indexes: ${{ steps.choose.outputs.indexes }}
      generation: ${{ steps.choose.outputs.generation }}
    steps:
      - uses: actions/checkout@v7
      - uses: nuggocto/bunpo@v1
      - uses: actions/cache/restore@v6
        with:
          path: .bunpo/timings.json
          key: pytest-times-v1-${{ github.run_id }}-${{ github.run_attempt }}
          restore-keys: pytest-times-v1-
      - id: choose
        run: |
          set -euo pipefail
          find tests -type f \( -name 'test_*.py' -o -name '*_test.py' \) | sort > tests.txt
          test -s tests.txt
          bunpo estimate --max-machines 8 --target 5m --setup 30s --format json < tests.txt > estimate.json
          total=$(python3 - <<'PY'
          import json, os
          with open("estimate.json") as f:
              result = json.load(f)
          with open("tests.txt", "rb") as f:
              tests = sum(1 for _ in f)
          if type(result["tests"]) is not int or result["tests"] != tests:
              raise SystemExit("estimate inventory mismatch")
          if type(result["version"]) is not int or result["version"] != 1:
              raise SystemExit("unsupported estimate version")
          status = result["status"]
          if status == "ok":
              if result["target_met"] is True:
                  total = result["recommended_machines"]
              elif result["target_met"] is False:
                  total = result["fastest_machines"]
              else:
                  raise SystemExit("invalid target result")
          elif status in ("partial", "no_history", "no_positive_durations"):
              total = min(4, tests)
          else:
              raise SystemExit(f"unexpected estimate status {status!r}")
          if type(total) is not int or not 1 <= total <= min(8, tests):
              raise SystemExit("invalid machine count")
          with open(os.environ["GITHUB_OUTPUT"], "a") as out:
              print("indexes=" + json.dumps(list(range(total))), file=out)
          print(total)
          PY
          )
          bunpo plan --total "$total" < tests.txt
          cp tests.txt estimate.json .bunpo/
          echo "generation=$GITHUB_RUN_ATTEMPT" >> "$GITHUB_OUTPUT"
      - uses: actions/upload-artifact@v7
        with:
          name: pytest-plan-${{ steps.choose.outputs.generation }}
          path: |
            .bunpo/tests.txt
            .bunpo/estimate.json
            .bunpo/plan.json
            .bunpo/timings.json
          include-hidden-files: true
          if-no-files-found: error

  test:
    needs: plan
    runs-on: ubuntu-latest
    timeout-minutes: 20
    strategy:
      fail-fast: false
      matrix:
        index: ${{ fromJSON(needs.plan.outputs.indexes) }}
    steps:
      - uses: actions/checkout@v7
      - uses: actions/setup-python@v7
        with:
          python-version: "3.13"
          cache: pip
      - run: python -m pip install -r requirements.txt
      - uses: nuggocto/bunpo@v1
      - uses: actions/download-artifact@v8
        with:
          name: pytest-plan-${{ needs.plan.outputs.generation }}
          path: .bunpo
      - env:
          INDEX: ${{ matrix.index }}
        run: |
          set -euo pipefail
          bunpo split --plan --index "$INDEX" > mine.txt
          if [[ ! -s mine.txt ]]; then
            bunpo record --index "$INDEX"
            exit 0
          fi
          mine=()
          while IFS= read -r path; do mine+=("$path"); done < mine.txt
          status=0
          pytest --rootdir=. -o junit_family=xunit1 --junitxml=junit.xml -- "${mine[@]}" || status=$?
          bunpo record --index "$INDEX" junit.xml
          exit "$status"
      - if: ${{ !cancelled() }}
        uses: actions/upload-artifact@v7
        with:
          name: pytest-shard-${{ needs.plan.outputs.generation }}-${{ matrix.index }}
          overwrite: true
          path: |
            .bunpo/manifest-*.json
            .bunpo/report-*.json
          include-hidden-files: true
          if-no-files-found: error

  verify:
    needs: [plan, test]
    if: ${{ !cancelled() }}
    runs-on: ubuntu-latest
    timeout-minutes: 10
    steps:
      - run: test "${{ needs.plan.result }}" = success
      - uses: nuggocto/bunpo@v1
      - uses: actions/download-artifact@v8
        with:
          name: pytest-plan-${{ needs.plan.outputs.generation }}
          path: .bunpo
      - uses: actions/download-artifact@v8
        with:
          pattern: pytest-shard-${{ needs.plan.outputs.generation }}-*
          path: .bunpo
          merge-multiple: true
      - env:
          TEST_RESULT: ${{ needs.test.result }}
        run: |
          set -euo pipefail
          bunpo verify < .bunpo/tests.txt
          bunpo merge
          test "$TEST_RESULT" = success
      - if: ${{ success() && github.event_name == 'push' && github.ref == format('refs/heads/{0}', github.event.repository.default_branch) }}
        uses: actions/cache/save@v6
        with:
          path: .bunpo/timings.json
          key: pytest-times-v1-${{ github.run_id }}-${{ github.run_attempt }}
```

The plan job restores history once. A cold snapshot contains the list,
estimate and plan. Every shard reads the same plan, and merge starts with the same
history even if another run saves a cache meanwhile. The plan job exports
its attempt number. Re-running failed jobs replaces only those shard
artifacts under the original plan. Re-running all jobs creates a fresh
generation, so old shards cannot enter a smaller matrix. If artifacts
expire, re-run all jobs.

Make `verify` required. It checks assignment against the frozen inventory.
It cannot prove pytest ran every case. The final status check keeps a
failing test red even when recording and merging succeed. Only a successful
default-branch push saves history.

## Try it on your runners

The [manual estimate trial](../.github/workflows/estimate-trial.yml) shows
how to check cold fallback and run a measured matrix with small pytest and
Playwright suites.

In a [successful GitHub-hosted run](https://github.com/nuggocto/bunpo/actions/runs/50118454555),
each suite had six files that took about 1s each. pytest ran serially and
Playwright used two workers without a browser. The workflow checked the
four-machine fallback without launching that matrix. With measured timings,
a 5s target and 1s of estimated setup, bunpo chose two machines per suite.
Each suite ran on two machines. The workflow verified that each file had one
assignment and two timing samples.

For your own workflow, check the following.

1. Start with a new cache prefix and a default-branch push. Check the plan
   artifact and count the test jobs. Check that verify reports the expected
   file count and the cache save ran.
2. Repeat with the same files. Inspect the restored timings and compare the
   chosen count with the estimate. Record queue delay, longest shard, total
   runner minutes and time to the required check over several runs. Compare
   with a fixed matrix on the same revision and runner type.
3. On a pull request, force one assertion to fail. Check that its report
   uploads, verify fails and no timing cache is saved. Re-run failed jobs
   and check that they reuse the same plan. A deterministic failure should
   stay red. Remove the failure and confirm a green PR still skips the save.

## Build once when compilation dominates

Measure the time to archive, upload, download and unpack before moving a
build upstream. Keep the toolchain, architecture, paths and build flags
consistent. Use a tar archive for executables and symlinks. Keep the build
artifact separate from the plan and shard reports.

- [Go](guides/go.md) can share a warmed build cache. For expensive packages,
  run `go test -c -o dist/pkg.test ./pkg` once per package with distinct
  names. Run assigned binaries from their package directories with fixtures
  available. Adapt timing collection for direct binaries or keep
  `go test -json -count=1` with the build cache.
- [JVM](guides/java.md) projects can run `mvn test-compile` once, transfer
  each module's compiled classes and resources, then invoke
  `mvn surefire:test` with the guide's class filter. For Gradle, prime the
  shared build cache with `./gradlew testClasses --build-cache` and check
  for cache hits on the filtered test tasks.
- [.NET](guides/csharp.md) projects can run `dotnet build -c Release`,
  transfer matching bin and obj trees and restore the package cache.
  Use `dotnet test -c Release --no-build` with the same target framework,
  filter and logger.
- [Swift and Xcode](guides/swift.md#ios-and-macos-apps-xcode) can use
  `xcodebuild build-for-testing`, archive Build/Products including the
  xctestrun file, and run `test-without-building` on each simulator.
  For SwiftPM, try `swift build --build-tests` and `swift test --skip-build`
  with the same workspace path and build directory.
- For Docker, build one test image and pass its digest to every shard, or
  transfer a `docker save` archive and use `docker load`. Start a separate
  database per shard. For Python, compare a shared wheelhouse built with
  `pip wheel -r requirements.txt -w wheels` against the pip cache above.

## Cut wasted runs

If a quick lint or configuration check often catches failures, run it in
`plan` before exporting the matrix. Every shard waits for that preflight,
so count its time when comparing workflows.

The example caps the matrix at the file count. If you use a fixed matrix
that can leave shards empty, download the plan and run `bunpo split --plan`
before checkout. Keep the plan, manifest and file list outside the checkout
directory so checkout cannot delete them. On an empty shard, record and
upload the empty result. Skip checkout, dependency installation and pytest.

Cancel superseded PR runs with a concurrency group keyed by
workflow and PR number. Keep default-branch saves independent. Set job
timeouts above observed slow runs and give services shorter readiness
deadlines. Keep dependency caches keyed by platform, toolchain and lockfile.
Separate timing caches by suite and backend.

Track flaky cases and first-attempt failures. Retry a failed shard against
the frozen plan while investigating, and count retry minutes in comparisons.
If late starts or variable runner speeds repeatedly leave machines idle,
try the [live queue](guides/pytest.md#live-queue). Keep static plans for
fork PRs without queue secrets.

## Reduce queue startups

Each batch pays pytest startup and session fixture costs again. If short
batches spend most of their time there, [upgrade the queue](self-hosting.md#upgrading-the-queue)
and try `--min-batch-duration 10s` on all workers. Compare similar builds
with and without the flag. Check batch counts and expired leases with
`--status`, then compare elapsed time and total runner minutes in CI.

In a [Linux queue trial](trials/2026-12-17-queue-startup.md), two staggered
workers launched pytest or Playwright four times per build with a one-second
minimum, down from seven launches with the default policy.

In a [simulation](trials/2026-12-17-batch-study.md) with two seconds of
startup per command, the 10-second target cut median runner time by 30–32%
across four synthetic suites. When the first worker died, median elapsed
time rose from 69.39 to 77.73 seconds. Larger batches left more tests to
retry one at a time.
