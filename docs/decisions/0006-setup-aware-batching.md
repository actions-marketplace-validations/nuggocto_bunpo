# 0006. Cap the batch minimum at a share of remaining first attempts

2026-12-17 · Accepted

A fresh test command can spend longer starting up than running its last few
tests. Guided batching keeps shrinking leases as the queue drains, so a suite
of short tests can pay that startup many times.

For a positive time target, use
`max(guided, min(minimum_ms, ceil(first_pending_ms / machines)))`.
Keep guided as the default. Compute guided over all pending work as today.
Count only pending first attempts for the cap because retries must run alone.
Use the configured machine count so a late worker still has a chance to help.
The cap limits the requested minimum. An indivisible test can exceed it.
Keep count fallback and the existing maximum batch size.

Both candidates passed the [seeded study](../trials/2026-12-17-batch-study.md).
The fixed minimum reduced 60 launches to four on the uniform suite, leaving
four of eight workers idle. At zero startup that raised median elapsed time
from 6.03 to 11.03 seconds. With mixed speeds it raised p95 from 24.08 to
25.28 seconds. The cap kept 34 launches, held zero-startup elapsed time near
6 seconds and cut mixed-speed p95 to 17.75 seconds.

Larger leases cost more to recover. When the first worker died, the capped
policy raised median elapsed time from 69.39 to 77.73 seconds. Suites with
frequent worker loss or cheap startup have little reason to opt in. The study
supports trying the capped rule on startup-heavy suites.

Workers opt in with `--min-batch-duration`. The server needs the same target
on every lease, so the build config carries it in milliseconds. A positive
value changes the [digest header](../queue-protocol.md#4-init-digest) so
workers that disagree fail at init. At zero we omit the field and keep the
original v1 digest, preserving existing builds and event logs.
