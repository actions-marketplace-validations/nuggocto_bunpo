# Paying startup once per queue batch

On four synthetic suites with 2 seconds of startup per command, the fair-share
cap cut median launches by 41.6–43.5%, runner time by 29.8–32.0%, and elapsed
time by 28.5–31.4%. Both candidates cleared the gate. The [decision](../decisions/0006-setup-aware-batching.md)
explains why we prefer the cap even though a fixed minimum saved more launches.

## Reproduce

Run from the repository root with Go 1.27.5. The baseline was `856ae61` with
the study changes. All times come from a simulated clock.

```sh
BUNPO_BATCH_STUDY=1 go test -count=1 -v ./internal/queue -run '^TestBatchStudy$'
```

The [study](../../internal/queue/batch_study_test.go) uses the Go queue's
`DecideInit`, `DecideLease`, `DecideReport` and event application. Candidates
replace only the millisecond target inside the lease decision. All three keep
the count fallback, deal order, batch limit and single-test retries.

- Guided uses `ceil(all_pending_ms / (2 * machines))`, including retries.
- Minimum uses `max(guided, 10000)`.
- Fair uses `max(guided, min(10000, ceil(first_pending_ms / machines)))`.
  Only pending tests with no prior lease contribute to `first_pending_ms`.

The 10-second target represents five times the 2-second startup cost. We held
it fixed across the sensitivity cases. This study did not optimize that ratio.

Each case replays PCG seeds (1, 1) through (101, 1) per policy. Tests have a
100 ms prediction and take 80–120% of their nominal time in whole percentage
steps. One granted lease launches one process. Its startup delays completion
but stays out of test durations and predictions. Workers run tests serially
and poll again after the server's requested wait. Lower worker index wins ties.
Runner time sums each worker's time from arrival through observing completion
or dying, including all waits. Elapsed time ends when the last survivor observes
completion. The table gives independent medians and nearest-rank elapsed p95
(the 96th sorted observation). Two runs produced identical rows.

## Cases and gate

Uniform, skew, small and wide each require at least 20% fewer median launches,
lower median runner time and at most 5% higher median elapsed time against
guided. Evaluate p95 separately. All 4,848 runs drained with the expected
per-test outcomes, timing checks and verdicts. The study also checks accepted
reports, batch limits and isolated retries. Cold and single matched guided
on all three measures for every seed.

Uniform has 400 tests, eight workers, a 200-test cap and 2 seconds of startup.
Each row below changes only the stated inputs.

- Skew gives each test a 5% chance of taking 1 second before variation.
  Sparse uses that distribution with history only for every tenth test.
  Cold removes all history from uniform.
- Small uses 80 tests on four workers. Single adds a cap of one to small.
  Wide and large use 32 workers with 1,600 and 20,000 tests respectively.
- Zero, low and high set startup to 0, 50 and 10,000 ms.
  Dominant gives one test a nominal duration of 30 seconds.
- Mixed doubles test time on half the workers. Late delays half by 8 seconds.
  Lost kills the first worker immediately after startup. Its lease expires
  after 60 seconds and survivors retry each affected test separately.
- Failures makes test zero fail and seven others report an error once before
  passing on retry. Only this case ends with a failed verdict.

| Case | Target | Launches | Runner ms | Elapsed ms | Elapsed p95 ms |
| --- | --- | ---: | ---: | ---: | ---: |
| uniform | guided | 60 | 174984 | 22032 | 22082 |
| uniform | minimum | 4 | 102984 | 13030 | 13166 |
| uniform | fair | 34 | 120795 | 15578 | 15641 |
| skew | guided | 65 | 204238 | 25979 | 26918 |
| skew | minimum | 6 | 103039 | 13112 | 13600 |
| skew | fair | 37 | 139691 | 17814 | 19931 |
| small | guided | 23 | 58984 | 15010 | 15070 |
| small | minimum | 1 | 39987 | 10000 | 11000 |
| small | fair | 13 | 40100 | 10452 | 10828 |
| wide | guided | 243 | 703005 | 22052 | 22076 |
| wide | minimum | 16 | 415005 | 13146 | 13235 |
| wide | fair | 142 | 493599 | 15766 | 15822 |
| zero | guided | 60 | 46984 | 6032 | 6082 |
| zero | minimum | 4 | 86984 | 11030 | 11166 |
| zero | fair | 34 | 46984 | 6029 | 6083 |
| low | guided | 60 | 49984 | 6432 | 6482 |
| low | minimum | 4 | 87184 | 11080 | 11216 |
| low | fair | 34 | 48684 | 6260 | 6311 |
| high | guided | 60 | 695937 | 87529 | 87581 |
| high | minimum | 4 | 176270 | 22537 | 22707 |
| high | fair | 34 | 446473 | 57055 | 57120 |
| dominant | guided | 61 | 256000 | 32000 | 37812 |
| dominant | minimum | 5 | 256000 | 32000 | 37812 |
| dominant | fair | 35 | 256323 | 32381 | 38620 |
| sparse | guided | 61 | 189937 | 24202 | 25324 |
| sparse | minimum | 5 | 145014 | 19263 | 22206 |
| sparse | fair | 35 | 138587 | 17788 | 18867 |
| cold | guided | 60 | 174984 | 22032 | 22082 |
| cold | minimum | 60 | 174984 | 22032 | 22082 |
| cold | fair | 60 | 174984 | 22032 | 22082 |
| mixed | guided | 60 | 188697 | 23862 | 24082 |
| mixed | minimum | 4 | 182796 | 24962 | 25275 |
| mixed | fair | 34 | 136567 | 17490 | 17754 |
| late | guided | 60 | 174982 | 26030 | 26079 |
| late | minimum | 4 | 70984 | 13030 | 13166 |
| late | fair | 34 | 117944 | 19096 | 19159 |
| lost | guided | 85 | 486492 | 69393 | 69413 |
| lost | minimum | 104 | 647865 | 92450 | 92481 |
| lost | fair | 84 | 544959 | 77730 | 77759 |
| failures | guided | 61 | 175681 | 22118 | 22178 |
| failures | minimum | 11 | 124861 | 16093 | 16117 |
| failures | fair | 41 | 136614 | 17608 | 17697 |
| single | guided | 80 | 170987 | 43010 | 43076 |
| single | minimum | 80 | 170987 | 43010 | 43076 |
| single | fair | 80 | 170987 | 43010 | 43076 |
| large | guided | 410 | 2862937 | 89550 | 89636 |
| large | minimum | 144 | 2480293 | 77760 | 77989 |
| large | fair | 276 | 2597406 | 81434 | 81560 |

## Where the savings stop

Fair reduced elapsed p95 by 26.0–29.2% on the four gate suites. With a
dominant test it raised p95 by 2.1%. Losing the first worker raised p95 by
12.0% because the lost lease held 50 tests instead of 25. The fixed minimum
lost 100. At 20,000 tests the 200-test limit constrained early leases, leaving
a smaller 9.3% runner saving for fair. With zero startup fair saved no median
runner time.

These are modeled costs. The study omits network delay, client wait jitter,
heartbeat traffic, runner provisioning and billing rounding. Healthy commands
finish within their lease. The timing noise does not model correlated stalls,
and the lost-worker run targets the largest initial lease deliberately.
The results cannot estimate how often a real build will lose a worker.
