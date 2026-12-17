package queuerunner

import (
	"testing"

	"github.com/nuggocto/bunpo/internal/queue"
	"github.com/nuggocto/bunpo/internal/queueapi"
)

func attempt(generation int, lease, elapsed int64, status queue.AttemptStatus) queue.AttemptRecord {
	start := 1000 * lease
	return queue.AttemptRecord{
		Generation:   generation,
		LeaseID:      lease,
		RunnerID:     "r",
		Status:       status,
		LeasedAtMS:   start,
		FinishedAtMS: start + elapsed,
	}
}

func completedTest(index int, name string, state queue.TestStatus, attempts ...queue.AttemptRecord) queue.TestView {
	return queue.TestView{
		TestIndex:  index,
		Test:       name,
		State:      state,
		Generation: len(attempts),
		Attempts:   attempts,
	}
}

func TestStatusEfficiencyAcrossPages(t *testing.T) {
	sm := NewStatusMachine(StatusMachineConfig{BuildID: "pages", Entropy: &fixedEntropy{}})
	action := sm.Step(0, Event{Kind: EvStart})[0]

	respond := func(resp Response) {
		t.Helper()
		if action.Kind != ActSend || action.Req.Kind != resp.Kind {
			t.Fatalf("want request %s, got %+v", resp.Kind, action)
		}

		actions := sm.Step(1, Event{Kind: EvResponse, OpID: action.OpID, Resp: resp})
		if len(actions) != 1 {
			t.Fatalf("unexpected actions: %+v", actions)
		}

		action = actions[0]
	}

	status := Response{
		Kind: ReqStatus,
		Status: &queueapi.StatusResponse{
			BuildID: "pages",
			Verdict: queue.VerdictFailed,
			Counts: queue.Counts{
				Total:   4,
				Passed:  2,
				Failed:  1,
				Skipped: 1,
			},
		},
	}
	respond(status)

	// Both first-attempt leases span pages. The expired one took longer
	// than any report and must not contribute to elapsed time.
	expired := attempt(1, 1, 900, queue.AttemptExpired)
	cursor := 2

	respond(Response{
		Kind: ReqListTests,
		ListTests: &queueapi.ListTestsResponse{
			Verdict:    queue.VerdictFailed,
			NextCursor: &cursor,
			Tests: []queue.TestView{
				completedTest(0, "a", queue.StatusPassed, expired,
					attempt(2, 3, 20, queue.AttemptError),
					attempt(3, 5, 50, queue.AttemptPassed)),
				completedTest(1, "b", queue.StatusFailed, attempt(1, 2, 100, queue.AttemptFailed)),
			},
		},
	})

	respond(Response{
		Kind: ReqListTests,
		ListTests: &queueapi.ListTestsResponse{
			Verdict: queue.VerdictFailed,
			Tests: []queue.TestView{
				completedTest(2, "c", queue.StatusSkipped, expired, attempt(2, 4, 30, queue.AttemptSkipped)),
				completedTest(3, "d", queue.StatusPassed, attempt(1, 2, 100, queue.AttemptPassed)),
			},
		},
	})

	respond(status)

	want := Efficiency{
		Batches:          5,
		FirstBatches:     2,
		RetryBatches:     3,
		ExpiredBatches:   1,
		ReportedBatches:  4,
		RetriedTests:     2,
		RetryAttempts:    3,
		RecoveredTests:   1,
		MedianBatchSize:  1,
		LargestBatchSize: 2,
		HasDurations:     true,
		MedianLeaseMS:    40,
		LongestLeaseMS:   100,
	}
	if action.Kind != ActDone || !action.HasReport || action.Efficiency == nil || *action.Efficiency != want {
		t.Fatalf("done %+v, efficiency %+v, want %+v", action, action.Efficiency, want)
	}
}

func TestEfficiencyInconsistentTimestampsKeepCounts(t *testing.T) {
	c := newEfficiencyCollector()
	c.add(completedTest(0, "a", queue.StatusPassed, attempt(1, 1, 20, queue.AttemptPassed)))
	c.add(completedTest(1, "b", queue.StatusPassed, attempt(1, 1, 30, queue.AttemptPassed)))

	got := c.finish(2)
	if got == nil || got.HasDurations || got.ReportedBatches != 1 || got.MedianBatchSize != 2 {
		t.Fatalf("want one two-test batch without durations, got %+v", got)
	}
}

func TestEfficiencyProtocolBounds(t *testing.T) {
	c := newEfficiencyCollector()
	test := queue.TestView{
		State:      queue.StatusPassed,
		Generation: queue.MaxAttemptsLimit,
		Attempts:   make([]queue.AttemptRecord, queue.MaxAttemptsLimit),
	}

	var id int64
	for range queue.MaxTests {
		for i := range test.Attempts {
			id++
			test.Attempts[i] = attempt(i+1, id, 1, queue.AttemptError)
		}
		test.Attempts[len(test.Attempts)-1].Status = queue.AttemptPassed
		c.add(test)
	}

	if got := c.finish(queue.MaxTests); got == nil || got.Batches != queue.MaxTests*queue.MaxAttemptsLimit {
		t.Fatalf("lost batches at protocol limit: %+v", got)
	}

	c.add(queue.TestView{
		State:      queue.StatusPassed,
		Generation: 1,
		Attempts:   []queue.AttemptRecord{attempt(1, id+1, 1, queue.AttemptPassed)},
	})

	if got := c.finish(queue.MaxTests + 1); got != nil {
		t.Fatalf("accepted more than the protocol limit: %+v", got)
	}
}
