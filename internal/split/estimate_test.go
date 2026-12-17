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
	for seed := range uint64(200) {
		raw, durations, machines := randomCase(rand.New(rand.NewPCG(seed, 0)))
		inv := inventory(t, raw...)
		file := timing.File{Tests: make(map[string]timing.Entry)}
		for id, ms := range durations {
			file.Tests[id] = timing.Entry{Samples: []int64{0, ms, timing.MaxDurationMS}}
		}
		f, err := split.Estimate(inv, file, machines, 123, nil)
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
		if len(f.Estimates) != min(machines, inv.Len()) || f.Longest.DurationMS != baseline.LargestMS() {
			t.Fatalf("seed %d: unexpected forecast %+v", seed, f)
		}
		for i, row := range f.Estimates {
			p := mustSplit(t, inv, durations, i+1)
			if row.Machines != i+1 || row.TestMS != slices.Max(p.Loads) || row.FinishMS != row.TestMS+123 || row.RunnerMS != p.TotalMS()+123*int64(i+1) {
				t.Fatalf("seed %d: row %+v disagrees with loads %v", seed, row, p.Loads)
			}
		}
	}
}

func TestEstimateChoices(t *testing.T) {
	inv := inventory(t, "d", "c", "b", "a")
	file := timing.File{Tests: map[string]timing.Entry{
		"a": {Samples: []int64{5}}, "b": {Samples: []int64{5}},
		"c": {Samples: []int64{3}}, "d": {Samples: []int64{2}},
	}}
	// With 2ms setup, finish times are 17, 10, 7, 7.
	for _, tc := range []struct {
		target *int64
		want   int
	}{
		{nil, 3}, {new(int64(17)), 1}, {new(int64(10)), 2},
		{new(int64(9)), 3}, {new(int64(6)), 0},
	} {
		f, err := split.Estimate(inv, file, split.MaxMachines, 2, tc.target)
		if err != nil {
			t.Fatal(err)
		}
		if f.Status != "ok" || f.Longest.Test != "a" || *f.FastestMachines != 3 || len(f.Estimates) != 4 {
			t.Fatalf("unexpected forecast %+v", f)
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
	}
}

func TestEstimateBounds(t *testing.T) {
	inv := inventory(t, "a", "b")
	const limit = timing.MaxDurationMS
	file := timing.File{Tests: map[string]timing.Entry{"a": {Samples: []int64{limit}}}}
	f, err := split.Estimate(inv, file, split.MaxMachines, limit, new(limit))
	if err != nil || f.Estimates[1].RunnerMS != 4*limit || f.Estimates[0].FinishMS != 3*limit {
		t.Fatalf("forecast %+v, error %v", f, err)
	}
	for _, n := range []int{0, split.MaxMachines + 1} {
		if _, err := split.Estimate(inv, file, n, 0, nil); !errors.Is(err, split.ErrMachines) {
			t.Fatalf("%d machines: %v", n, err)
		}
	}
	for _, ms := range []int64{-1, limit + 1} {
		if _, err := split.Estimate(inv, file, 1, ms, nil); !errors.Is(err, split.ErrInvalidDuration) {
			t.Fatalf("setup %d: %v", ms, err)
		}
		if _, err := split.Estimate(inv, file, 1, 0, &ms); !errors.Is(err, split.ErrInvalidDuration) {
			t.Fatalf("target %d: %v", ms, err)
		}
	}
}
