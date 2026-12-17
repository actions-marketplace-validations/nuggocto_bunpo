package split_test

import (
	"errors"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/nuggocto/bunpo/internal/split"
	"github.com/nuggocto/bunpo/internal/timing"
)

func TestEstimateMatchesSplit(t *testing.T) {
	const setupMS = 123

	for seed := range uint64(200) {
		raw, durations, machines := randomCase(rand.New(rand.NewPCG(seed, 0)))
		inv := inventory(t, raw...)

		file := timing.File{Tests: make(map[string]timing.Entry)}
		for id, ms := range durations {
			file.Tests[id] = timing.Entry{Samples: []int64{0, ms, timing.MaxDurationMS}}
		}

		f, err := split.Estimate(inv, file, machines, setupMS, nil)
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}

		baseline := mustSplit(t, inv, durations, 1)
		if f.Unknown != baseline.Unknown || f.FillMS != baseline.FillMS || f.TotalTestMS != baseline.TotalMS() {
			t.Fatalf("seed %d: forecast %+v disagrees with plan %+v", seed, f, baseline)
		}

		if baseline.TotalMS() == 0 {
			if len(f.Estimates) != 0 || f.FastestMachines != nil {
				t.Fatalf("seed %d: predicted without a positive duration: %+v", seed, f)
			}
			continue
		}

		if want := min(machines, inv.Len()); len(f.Estimates) != want {
			t.Fatalf("seed %d: got %d estimates, want %d", seed, len(f.Estimates), want)
		}

		if f.Longest == nil || f.Longest.DurationMS != baseline.LargestMS() {
			t.Fatalf("seed %d: unexpected forecast %+v", seed, f)
		}

		for i, row := range f.Estimates {
			n := i + 1
			plan := mustSplit(t, inv, durations, n)
			testMS := slices.Max(plan.Loads)
			want := split.EstimateRow{
				Machines: n,
				TestMS:   testMS,
				FinishMS: testMS + setupMS,
				RunnerMS: plan.TotalMS() + setupMS*int64(n),
			}

			if row != want {
				t.Fatalf("seed %d: row %+v, want %+v for loads %v", seed, row, want, plan.Loads)
			}
		}
	}
}

func TestEstimateChoices(t *testing.T) {
	inv := inventory(t, "d", "c", "b", "a")
	file := timing.File{Tests: map[string]timing.Entry{
		"a": {Samples: []int64{5}},
		"b": {Samples: []int64{5}},
		"c": {Samples: []int64{3}},
		"d": {Samples: []int64{2}},
	}}

	// With 2ms setup, finish times are 17, 10, 7, 7.
	tests := []struct {
		name   string
		target *int64
		want   int
	}{
		{"no target prefers fewer machines on a tie", nil, 3},
		{"one machine meets target", new(int64(17)), 1},
		{"two machines meet target exactly", new(int64(10)), 2},
		{"three machines beat target", new(int64(9)), 3},
		{"unreachable target", new(int64(6)), 0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f, err := split.Estimate(inv, file, split.MaxMachines, 2, tc.target)
			if err != nil {
				t.Fatal(err)
			}

			if f.Status != "ok" || f.Longest == nil || f.Longest.Test != "a" {
				t.Fatalf("unexpected forecast %+v", f)
			}

			if f.FastestMachines == nil || *f.FastestMachines != 3 || len(f.Estimates) != 4 {
				t.Fatalf("want 3 machines fastest over 4 estimates, got %+v", f)
			}

			if tc.target == nil {
				if f.TargetMet != nil {
					t.Fatal("reported a target result without a target")
				}
			} else if f.TargetMet == nil || *f.TargetMet != (tc.want != 0) {
				t.Fatalf("incorrect target result for %dms", *tc.target)
			}

			if tc.want == 0 {
				if f.RecommendedMachines != nil {
					t.Fatal("recommended a split that misses the target")
				}
			} else if f.RecommendedMachines == nil || *f.RecommendedMachines != tc.want {
				t.Fatalf("want recommendation %d, got %+v", tc.want, f)
			}
		})
	}
}

func TestEstimateBounds(t *testing.T) {
	const limit = timing.MaxDurationMS
	inv := inventory(t, "a", "b")
	file := timing.File{Tests: map[string]timing.Entry{"a": {Samples: []int64{limit}}}}

	f, err := split.Estimate(inv, file, split.MaxMachines, limit, new(limit))
	if err != nil {
		t.Fatal(err)
	}

	if len(f.Estimates) != 2 || f.Estimates[1].RunnerMS != 4*limit || f.Estimates[0].FinishMS != 3*limit {
		t.Fatalf("unexpected estimates at duration limit: %+v", f.Estimates)
	}

	tests := []struct {
		name     string
		machines int
		setupMS  int64
		targetMS *int64
		wantErr  error
	}{
		{"zero machines", 0, 0, nil, split.ErrMachines},
		{"too many machines", split.MaxMachines + 1, 0, nil, split.ErrMachines},
		{"negative setup", 1, -1, nil, split.ErrInvalidDuration},
		{"setup above limit", 1, limit + 1, nil, split.ErrInvalidDuration},
		{"negative target", 1, 0, new(int64(-1)), split.ErrInvalidDuration},
		{"target above limit", 1, 0, new(limit + 1), split.ErrInvalidDuration},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := split.Estimate(inv, file, tc.machines, tc.setupMS, tc.targetMS)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
		})
	}
}
