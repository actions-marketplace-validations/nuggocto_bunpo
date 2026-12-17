# Decision 5: Estimate CI time with the static splitter

Date: 2026-12-17

## Context

A CI job needs to choose a matrix size before any runner writes a manifest.
Dividing total test time by the machine count can suggest an impossible
finish time. A four-minute test still takes four minutes on eight machines.
Each machine also repeats setup, so a shorter wait can cost more runner time.

## Decision

`bunpo estimate` reads the current inventory and timing history without
creating a directory or writing a plan. The inventory determines which
recorded medians count. Unknown tests receive the same median fill as in
`split`. The report warns about partial coverage and withholds predictions
when no current test has a positive median.

Assume identical machines starting together. Reject a nonempty
`BUNPO_SPEEDS` because a list for one fleet says nothing about which
machines would run at each candidate size. For every count up to the
smaller of the requested maximum and the inventory size, add setup once
to the longest load for finish time and once per machine to total test
time for runner time.

Choose the fewest machines that meet an inclusive target. If none qualify,
leave the recommendation empty and report the fastest count. Without a
target, recommend the fastest count. Ties favor fewer machines. The
versioned JSON report leaves fallback choices to CI.

## Consequences

The estimator computes effective durations and sorts once. It shares the
equal-speed scheduler with `split`. A min-heap orders machines by load,
test count, then index. Adding the same duration to each candidate would
preserve that order, so only the machine that received the test needs to
move. With unequal speeds the choice depends on the next test's duration,
and the weighted scheduler still compares every machine.

The sweep visits at most 200,000 tests for each of 256 counts. It keeps
loads and counts for one candidate at a time and skips shard lists and
digests. The ordering and assignments stay the same, so the split digest
version stays at 1. See the [measurements](../benchmark.md#estimating-machine-counts).

These predictions exclude queue delays, provider billing rules and work
outside the modeled setup and test durations. A team can check the
[assumptions](../ci-cost.md) against its own jobs.
