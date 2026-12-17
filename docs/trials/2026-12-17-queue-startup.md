# Queue startup trial on Linux, 2026-12-17

With two staggered workers, a 1 s minimum cut seven launches to four in
each pair. Both workers ran tests in every build. The later worker ran
four or five files. The minimum exceeded the suite's entire predicted
600 ms, so the cap on remaining work determined the opt-in batch size.

| Runner | Pair | Policy | Launches | Elapsed (s) | Runner-seconds |
| --- | ---: | --- | ---: | ---: | ---: |
| pytest | 1 | Default | 7 | 3.21 | 5.35 |
| pytest | 1 | 1 s | 4 | 2.74 | 4.22 |
| pytest | 2 | 1 s | 4 | 2.58 | 3.70 |
| pytest | 2 | Default | 7 | 2.77 | 4.59 |
| Playwright | 1 | Default | 7 | 4.27 | 8.00 |
| Playwright | 1 | 1 s | 4 | 3.53 | 5.71 |
| Playwright | 2 | 1 s | 4 | 4.05 | 6.79 |
| Playwright | 2 | Default | 7 | 4.33 | 8.10 |

I timed each worker with a monotonic clock around its Bunpō CLI process.
Elapsed time spans the first start through the last exit. Runner-seconds
sum both lifetimes, including setup and waiting for the verdict. The
stagger before worker 1 starts counts only toward elapsed time. Both
measures exclude fixture preparation, server startup and the status check.

After both workers exited successfully I ran `bunpo --queue "$url" --build
"$id" --status`. All eight builds reported 12 passes without retries,
skips or expired leases. I checked the combined batch lists and test-body
logs separately against the input, including duplicates. Each file appeared
once in each check. The final report contained the same 12 filenames and
the reported batch counts matched the launch logs.

Three fewer launches saved 750 ms of injected setup per build alone.
The observed savings also include variations in process startup and queue
waits. Two pairs on one machine with uniform synthetic tests give little
evidence about CI billing, browser startup or uneven suites.

## How to repeat the comparison

I built both Go commands from the working tree at `856ae61` with the
[batch minimum](../decisions/0006-setup-aware-batching.md) changes applied.
The host ran Linux 7.3.8 on an Intel Core Ultra 9 288V with eight logical
CPUs. I used Go 1.27.5, Python 3.14.10 with pytest 9.2.0 and Node 26.15.0
with Playwright 1.65.1.

1. Build with `go build -o "$tmp/" ./cmd/bunpo ./cmd/bunpo-server`. Set
   distinct queue write and read tokens and run one in-memory
   `bunpo-server --addr 127.0.0.1:0`. Use its logged address for every build.
2. Give each worker a fresh directory. Create 12 files numbered 00 through
   11, named `test_00.py` or `test_00.spec.js` and so on. Each contains one
   test that sleeps for 50 ms and appends its filename to a worker-local
   log. Playwright uses an awaited timer without launching a browser.
3. List the filenames in ascending order in `tests.txt`. Give every worker
   the same frozen `.bunpo/timings.json` for its suite. Use version 1,
   run 1 and a `tests` entry of `{"samples":[50],"last_seen":1}` for each
   filename. Never merge between runs.
4. For each suite run two pairs in opposite order, default then opt-in,
   opt-in then default. Give each build a fresh ID. Start index 0, then
   index 1 about 200 ms later. Both workers use the same flags.

```bash
bunpo --queue "$url" --build "$id" --index "$i" --total 2 \
  --report junit.xml < tests.txt -- bash batch.sh
```

Add `--min-batch-duration 1s` for opt-in builds and `--file-from classname`
for Playwright before the command separator. The batch script logs each
lease and adds a fixed 250 ms setup delay before each real runner launch.

```bash
set -eu
mapfile -t files < "$BUNPO_TESTS_FILE"
echo "${files[*]}" >> launches
sleep 0.25
exec pytest -q --rootdir=. -o junit_family=xunit1 --junitxml=junit.xml -- "${files[@]}"
```

For Playwright replace the last line with the following two lines. These
simple filenames have unique numbers, so each filter selects one spec.

```bash
export PLAYWRIGHT_JUNIT_OUTPUT_FILE=junit.xml
exec playwright test --workers=1 --reporter=junit "${files[@]}"
```
