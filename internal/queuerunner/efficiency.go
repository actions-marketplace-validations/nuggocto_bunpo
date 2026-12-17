package queuerunner

import (
	"slices"

	"github.com/nuggocto/bunpo/internal/queue"
	"github.com/nuggocto/bunpo/internal/timing"
)

// Efficiency describes a confirmed build. Each lease contributes one batch,
// even when its tests appear on different pages.
type Efficiency struct {
	Batches          int
	FirstBatches     int
	RetryBatches     int
	ExpiredBatches   int
	ReportedBatches  int
	RetriedTests     int
	RetryAttempts    int
	RecoveredTests   int
	MedianBatchSize  float64
	LargestBatchSize int
	HasDurations     bool
	MedianLeaseMS    int64
	LongestLeaseMS   int64
}

type batch struct {
	runner         string
	start, finish  int64
	size           int
	retry, expired bool
}

type efficiencyCollector struct {
	batches map[int64]batch
	tests   int
	stats   Efficiency
}

func newEfficiencyCollector() efficiencyCollector {
	return efficiencyCollector{
		batches: make(map[int64]batch),
		stats:   Efficiency{HasDurations: true},
	}
}

func validAttempts(test queue.TestView) bool {
	n := len(test.Attempts)
	if n == 0 || n > queue.MaxAttemptsLimit || n != test.Generation {
		return false
	}

	switch test.State {
	case queue.StatusPassed, queue.StatusFailed, queue.StatusSkipped:
		if queue.TestStatus(test.Attempts[n-1].Status) != test.State {
			return false
		}
	default:
		return false
	}

	var previousID int64
	for i, a := range test.Attempts {
		if a.Generation != i+1 || a.LeaseID <= previousID || !queue.ValidRunnerID(a.RunnerID) {
			return false
		}
		if i < n-1 && a.Status != queue.AttemptExpired && a.Status != queue.AttemptError && a.Status != queue.AttemptFailed {
			return false
		}
		previousID = a.LeaseID
	}
	return true
}

// A nil map discards inconsistent statistics without affecting the timing report.
// The two protocol limits bound the map to at most 200,000 distinct leases.
func (c *efficiencyCollector) add(test queue.TestView) {
	if c.batches == nil {
		return
	}

	c.tests++
	if c.tests > queue.MaxTests || !validAttempts(test) {
		c.batches = nil
		return
	}

	for i, a := range test.Attempts {
		expired := a.Status == queue.AttemptExpired
		b, seen := c.batches[a.LeaseID]
		if !seen {
			b = batch{
				runner:  a.RunnerID,
				start:   a.LeasedAtMS,
				finish:  a.FinishedAtMS,
				retry:   i > 0,
				expired: expired,
			}
		} else if b.runner != a.RunnerID || b.expired != expired || b.retry || i > 0 || b.size >= queue.MaxBatchLimit {
			// The queue always leases retries individually.
			c.batches = nil
			return
		}

		if !expired && (a.LeasedAtMS < 0 || a.FinishedAtMS < a.LeasedAtMS ||
			a.FinishedAtMS-a.LeasedAtMS > queue.MaxBuildTimeoutMS ||
			b.start != a.LeasedAtMS || b.finish != a.FinishedAtMS) {
			c.stats.HasDurations = false
		}

		b.size++
		c.batches[a.LeaseID] = b
	}

	if n := len(test.Attempts); n > 1 {
		c.stats.RetriedTests++
		c.stats.RetryAttempts += n - 1
		if test.State == queue.StatusPassed {
			c.stats.RecoveredTests++
		}
	}
}

func (c *efficiencyCollector) finish(total int) *Efficiency {
	if len(c.batches) == 0 || c.tests != total {
		return nil
	}

	e := c.stats
	e.Batches = len(c.batches)
	sizes := make([]int, 0, e.Batches)
	elapsed := make([]int64, 0, e.Batches)
	for _, b := range c.batches {
		sizes = append(sizes, b.size)
		if b.retry {
			e.RetryBatches++
		}
		if b.expired {
			e.ExpiredBatches++
		} else if e.HasDurations {
			elapsed = append(elapsed, b.finish-b.start)
		}
	}

	e.FirstBatches = e.Batches - e.RetryBatches
	e.ReportedBatches = e.Batches - e.ExpiredBatches

	slices.Sort(sizes)
	e.LargestBatchSize = sizes[e.Batches-1]
	e.MedianBatchSize = float64(sizes[(e.Batches-1)/2]+sizes[e.Batches/2]) / 2

	if len(elapsed) > 0 {
		e.MedianLeaseMS, _ = timing.Median(elapsed)
		e.LongestLeaseMS = slices.Max(elapsed)
	}

	return &e
}
