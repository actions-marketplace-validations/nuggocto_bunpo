package split_test

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/nuggocto/bunpo/internal/split"
	"github.com/nuggocto/bunpo/internal/timing"
)

// BenchmarkSplit checks the performance budget: under one second for
// 50,000 tests.
func BenchmarkSplit(b *testing.B) {
	benchmarkSplit(b, true)
}

func BenchmarkSplitWithoutHistory(b *testing.B) {
	benchmarkSplit(b, false)
}

func benchmarkSplit(b *testing.B, withHistory bool) {
	const tests = 50_000

	r := rand.New(rand.NewPCG(1, 2))
	raw := make([]string, tests)
	durations := make(map[string]int64, tests)

	for i := range raw {
		raw[i] = fmt.Sprintf("pkg%d/sub%d/test_%d.py", i%97, i%13, i)
		if withHistory && i%10 != 0 {
			durations[raw[i]] = int64(r.IntN(600_000))
		}
	}

	b.ReportAllocs()

	for b.Loop() {
		inv, err := split.NewInventory(raw, split.POSIX)
		if err != nil {
			b.Fatal(err)
		}

		if _, err := split.Split(inv, durations, split.MaxMachines); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkEstimate measures one complete sweep over an inventory and decoded history.
func BenchmarkEstimate(b *testing.B) {
	for _, size := range []struct{ tests, machines int }{
		{100, 8},
		{10_000, 32},
		{50_000, 64},
		{split.MaxTests, split.MaxMachines},
	} {
		b.Run(fmt.Sprintf("%d/%d", size.tests, size.machines), func(b *testing.B) {
			r := rand.New(rand.NewPCG(1, 2))
			raw := make([]string, size.tests)
			file := timing.File{Tests: make(map[string]timing.Entry, size.tests)}
			for i := range raw {
				raw[i] = fmt.Sprintf("pkg%d/test_%d.py", i%97, i)
				if i%10 != 0 {
					file.Tests[raw[i]] = timing.Entry{Samples: []int64{r.Int64N(600_000)}}
				}
			}
			inv, err := split.NewInventory(raw, split.POSIX)
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				f, err := split.Estimate(inv, file, size.machines, 1000, nil)
				if err != nil || len(f.Estimates) != size.machines {
					b.Fatalf("got %d rows, error %v", len(f.Estimates), err)
				}
			}
		})
	}
}
