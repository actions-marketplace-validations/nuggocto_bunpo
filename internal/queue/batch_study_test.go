package queue

import (
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"testing"
)

type batchCase struct {
	name                 string
	tests, machines, cap int
	startupMS            int64
	gate                 bool
}

type batchSample struct {
	launches, runnerMS, elapsedMS int64
}

// TestBatchStudy keeps the experimental targets private to the queue package.
// Each seed supplies the same inventory and actual test times to all policies.
func TestBatchStudy(t *testing.T) {
	if os.Getenv("BUNPO_BATCH_STUDY") == "" {
		t.Skip("opt-in simulation")
	}

	const minimumMS = 10_000
	minimumTarget := func(cfg Config, guided, _ int64) int64 {
		return max(guided, cfg.MinBatchDurationMS)
	}

	policies := []struct {
		name    string
		minimum int64
		target  batchTarget
	}{
		{"guided", 0, nil},
		{"minimum", minimumMS, minimumTarget},
		{"fair", minimumMS, nil},
	}

	cases := []batchCase{
		{"uniform", 400, 8, 200, 2000, true},
		{"skew", 400, 8, 200, 2000, true},
		{"small", 80, 4, 200, 2000, true},
		{"wide", 1600, 32, 200, 2000, true},
		{"zero", 400, 8, 200, 0, false},
		{"low", 400, 8, 200, 50, false},
		{"high", 400, 8, 200, 10000, false},
		{"dominant", 400, 8, 200, 2000, false},
		{"sparse", 400, 8, 200, 2000, false},
		{"cold", 400, 8, 200, 2000, false},
		{"mixed", 400, 8, 200, 2000, false},
		{"late", 400, 8, 200, 2000, false},
		{"lost", 400, 8, 200, 2000, false},
		{"failures", 400, 8, 200, 2000, false},
		{"single", 80, 4, 1, 2000, false},
		{"large", 20000, 32, 200, 2000, false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var baseline [101]batchSample
			var guidedMedian batchSample
			checkFallback := c.name == "cold" || c.cap == 1

			for _, policy := range policies {
				var samples [len(baseline)]batchSample
				for i := range samples {
					seed := uint64(i + 1)
					samples[i] = simulateBatches(t, c, policy.minimum, policy.target, seed)
					if policy.name == "guided" {
						baseline[i] = samples[i]
					} else if checkFallback && baseline[i] != samples[i] {
						t.Fatalf("%s seed %d: fallback changed from %+v to %+v", policy.name, seed, baseline[i], samples[i])
					}
				}

				median, p95 := summarizeBatches(samples[:])
				t.Logf("| %s | %s | %d | %d | %d | %d |",
					c.name, policy.name, median.launches, median.runnerMS, median.elapsedMS, p95)

				if policy.name == "guided" {
					guidedMedian = median
					continue
				}
				if !c.gate {
					continue
				}

				pass := median.launches*100 <= 80*guidedMedian.launches &&
					median.runnerMS < guidedMedian.runnerMS &&
					median.elapsedMS*100 <= 105*guidedMedian.elapsedMS
				t.Logf("%s gate passed=%t", policy.name, pass)
				if policy.name == "fair" && !pass {
					t.Error("fair-share target missed the gate")
				}
			}
		})
	}
}

func summarizeBatches(samples []batchSample) (median batchSample, elapsedP95 int64) {
	var launches, runner, elapsed []int64
	for _, sample := range samples {
		launches = append(launches, sample.launches)
		runner = append(runner, sample.runnerMS)
		elapsed = append(elapsed, sample.elapsedMS)
	}

	slices.Sort(launches)
	slices.Sort(runner)
	slices.Sort(elapsed)

	mid := len(samples) / 2
	median = batchSample{launches[mid], runner[mid], elapsed[mid]}
	return median, elapsed[(len(samples)-1)*95/100]
}

func batchInventory(c batchCase, seed uint64) (InitCommand, []int64) {
	rng := rand.New(rand.NewPCG(seed, 1))
	init := InitCommand{
		BuildID:  "study",
		RunnerID: "0",
		Config: Config{
			Machines:       c.machines,
			MaxBatch:       c.cap,
			MaxAttempts:    3,
			LeaseTTLMS:     DefaultLeaseTTLMS,
			BuildTimeoutMS: DefaultBuildTimeoutMS,
		},
	}

	actual := make([]int64, c.tests)
	for i := range actual {
		ms := int64(100)
		if (c.name == "skew" || c.name == "sparse") && rng.IntN(20) == 0 {
			ms = 1000
		}
		if c.name == "dominant" && i == 0 {
			ms = 30000
		}

		actual[i] = ms * (80 + rng.Int64N(41)) / 100
		init.Tests = append(init.Tests, fmt.Sprintf("test/%05d", i))

		var prediction *int64
		if c.name != "cold" && (c.name != "sparse" || i%10 == 0) {
			prediction = &ms
		}
		init.PredictionsMS = append(init.PredictionsMS, prediction)
	}

	return init, actual
}

func simulateBatches(t *testing.T, c batchCase, minimum int64, target batchTarget, seed uint64) batchSample {
	init, actual := batchInventory(c, seed)
	init.Config.MinBatchDurationMS = minimum

	s := NewState(Limits{})
	apply := func(events []Event, err error) {
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}

		for _, ev := range events {
			if err := s.Apply(ev); err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}
		}
	}

	events, _, err := DecideInit(s, 0, init)
	apply(events, err)

	type worker struct {
		start, next int64
		report      ReportCommand
	}

	workers := make([]worker, c.machines)
	for i := range workers {
		if c.name == "late" && i >= c.machines/2 {
			workers[i].start = 8000
			workers[i].next = 8000
		}
		workers[i].report.RunnerID = fmt.Sprint(i)
	}

	var sample batchSample

	// Run the next report or poll, breaking ties by worker index.
	for step := 0; step < 100000; step++ {
		index := -1
		for i, w := range workers {
			if w.next >= 0 && (index < 0 || w.next < workers[index].next) {
				index = i
			}
		}
		if index < 0 {
			break
		}

		w := &workers[index]
		now := w.next

		if w.report.LeaseID != 0 {
			events, resp, err := DecideReport(s, now, w.report)
			apply(events, err)
			for _, r := range resp.Results {
				if r.Disposition != DispositionAccepted {
					t.Fatalf("seed %d: %v", seed, r)
				}
			}

			w.report.LeaseID = 0
			w.report.Results = nil
		}

		cmd := LeaseCommand{RunnerID: w.report.RunnerID, RequestID: fmt.Sprint(step)}
		var lease LeaseResponse
		if target == nil {
			events, lease, err = DecideLease(s, now, cmd)
		} else {
			events, lease, err = decideLease(s, now, cmd, target)
		}
		apply(events, err)

		switch lease.Status {
		case LeaseDone:
			sample.elapsedMS = max(sample.elapsedMS, now)
			sample.runnerMS += now - w.start
			w.next = -1

		case LeaseWait:
			w.next += lease.RetryAfterMS

		case LeaseGranted:
			sample.launches++
			w.next += c.startupMS
			w.report.LeaseID = lease.LeaseID

			for _, a := range lease.Attempts {
				if len(lease.Attempts) > c.cap || (a.Generation > 1 && len(lease.Attempts) != 1) {
					t.Fatalf("seed %d: invalid batch %v", seed, lease)
				}

				ms := actual[a.TestIndex]
				if c.name == "mixed" && index%2 == 0 {
					ms *= 2
				}
				w.next += ms
				w.report.Results = append(w.report.Results, studyResult(a, ms, c.name == "failures"))
			}

			if c.name == "lost" && step == 0 {
				sample.runnerMS += c.startupMS
				w.next = -1
			}

		default:
			t.Fatalf("seed %d: %v", seed, lease)
		}
	}

	for _, w := range workers {
		if w.next >= 0 {
			t.Fatalf("seed %d: simulation did not drain", seed)
		}
	}

	verdict := VerdictPassed
	for i, test := range s.Tests {
		want := StatusPassed
		if c.name == "failures" && i == 0 {
			want = StatusFailed
			verdict = VerdictFailed
		}

		if want == StatusPassed {
			ms := actual[i]
			if test.DurationMS != ms && !(c.name == "mixed" && test.DurationMS == 2*ms) {
				t.Fatalf("seed %d: test %d duration %d, want %d", seed, i, test.DurationMS, ms)
			}
		}

		if test.Status != want || test.Timed != (want == StatusPassed) {
			t.Fatalf("seed %d: test %d: %+v", seed, i, test)
		}
	}

	if s.Verdict() != verdict {
		t.Fatalf("seed %d: verdict %s", seed, s.Verdict())
	}

	return sample
}

func studyResult(a LeasedAttemptView, ms int64, failures bool) ReportResult {
	r := ReportResult{
		AttemptID:  a.AttemptID,
		TestIndex:  a.TestIndex,
		Generation: a.Generation,
		Outcome:    OutcomePassed,
		Timed:      true,
		DurationMS: ms,
	}

	if failures {
		if a.TestIndex == 0 {
			r.Outcome = OutcomeFailed
		} else if a.TestIndex%50 == 0 && a.Generation == 1 {
			r.Outcome = OutcomeError
		}

		if r.Outcome != OutcomePassed {
			r.Timed = false
			r.DurationMS = 0
		}
	}

	return r
}
