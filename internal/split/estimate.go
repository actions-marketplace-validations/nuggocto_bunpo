package split

import (
	"fmt"
	"slices"

	"github.com/nuggocto/bunpo/internal/timing"
)

// Forecast compares equal-speed splits of the same inventory.
type Forecast struct {
	Version             int           `json:"version"`
	Status              string        `json:"status"`
	Tests               int           `json:"tests"`
	Timed               int           `json:"timed"`
	Unknown             int           `json:"unknown"`
	FillMS              int64         `json:"fill_ms"`
	SetupMS             int64         `json:"setup_ms"`
	TargetMS            *int64        `json:"target_ms"`
	MaxMachines         int           `json:"max_machines"`
	TotalTestMS         int64         `json:"total_test_ms"`
	Longest             *LongestTest  `json:"longest"`
	Estimates           []EstimateRow `json:"estimates"`
	FastestMachines     *int          `json:"fastest_machines"`
	TargetMet           *bool         `json:"target_met"`
	RecommendedMachines *int          `json:"recommended_machines"`
}

// LongestTest sets a lower bound on the test time of every split.
type LongestTest struct {
	Test       string `json:"test"`
	DurationMS int64  `json:"duration_ms"`
}

// EstimateRow separates the slowest shard, elapsed time and total runner time.
type EstimateRow struct {
	Machines int   `json:"machines"`
	TestMS   int64 `json:"test_ms"`
	FinishMS int64 `json:"finish_ms"`
	RunnerMS int64 `json:"runner_ms"`
}

// Estimate compares every useful machine count up to maxMachines. A nil
// target selects the fastest split, preferring fewer machines on ties.
func Estimate(inv Inventory, file timing.File, maxMachines int, setupMS int64, targetMS *int64) (Forecast, error) {
	if maxMachines < 1 || maxMachines > MaxMachines {
		return Forecast{}, fmt.Errorf("%w: %d, want 1 to %d", ErrMachines, maxMachines, MaxMachines)
	}

	if setupMS < 0 || setupMS > timing.MaxDurationMS {
		return Forecast{}, fmt.Errorf("%w: setup must be 0 to %d ms", ErrInvalidDuration, timing.MaxDurationMS)
	}

	if targetMS != nil && (*targetMS < 1 || *targetMS > timing.MaxDurationMS) {
		return Forecast{}, fmt.Errorf("%w: target must be 1 to %d ms", ErrInvalidDuration, timing.MaxDurationMS)
	}

	effective, fill, unknown, err := effectiveDurations(inv.ids, len(file.Tests), file.Duration)
	if err != nil {
		return Forecast{}, err
	}

	f := Forecast{
		Version:     1,
		Status:      "ok",
		Tests:       inv.Len(),
		Timed:       inv.Len() - unknown,
		Unknown:     unknown,
		FillMS:      fill,
		SetupMS:     setupMS,
		TargetMS:    targetMS,
		MaxMachines: maxMachines,
		Estimates:   []EstimateRow{},
	}

	for _, ms := range effective {
		f.TotalTestMS += ms
	}

	switch {
	case f.Timed == 0:
		f.Status = "no_history"
		return f, nil
	case f.TotalTestMS == 0:
		f.Status = "no_positive_durations"
		return f, nil
	case unknown > 0:
		f.Status = "partial"
	}

	order := longestFirst(effective)
	first := order[0]
	f.Longest = &LongestTest{Test: inv.ids[first], DurationMS: effective[first]}

	limit := min(maxMachines, inv.Len())
	f.Estimates = make([]EstimateRow, limit)
	fastest := 0

	for i := range f.Estimates {
		n := i + 1
		loads := make([]int64, n)
		dealEqual(effective, order, nil, loads, make([]int, n))

		testMS := slices.Max(loads)
		row := &f.Estimates[i]
		*row = EstimateRow{
			Machines: n,
			TestMS:   testMS,
			FinishMS: testMS + setupMS,
			RunnerMS: f.TotalTestMS + int64(n)*setupMS,
		}

		if row.FinishMS < f.Estimates[fastest].FinishMS {
			fastest = i
		}

		if targetMS != nil && row.FinishMS <= *targetMS && f.RecommendedMachines == nil {
			f.RecommendedMachines = &row.Machines
		}
	}

	f.FastestMachines = &f.Estimates[fastest].Machines
	if targetMS == nil {
		f.RecommendedMachines = f.FastestMachines
	} else {
		met := f.RecommendedMachines != nil
		f.TargetMet = &met
	}

	return f, nil
}
