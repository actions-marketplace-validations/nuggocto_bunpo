package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/nuggocto/bunpo/internal/diagnostic"
	"github.com/nuggocto/bunpo/internal/split"
	"github.com/nuggocto/bunpo/internal/timing"
)

func cmdEstimate(args []string, stdin io.Reader, stdout io.Writer, con *console, getenv func(string) string) error {
	fs := newFlags("estimate", "estimate [--dir DIR] [--max-machines N] [--setup D] [--target D] [--format text|markdown|json] < tests.txt", con)
	dir := fs.String("dir", defaultDir, "directory holding timings.json (read only)")
	machines := fs.decimal("max-machines", fmt.Sprintf("compare 1 to N equal-speed machines (1 to %d, default 8)", split.MaxMachines))
	setup := fs.Duration("setup", 0, "setup per machine in whole milliseconds, up to 720h (default 0s)")
	target := fs.Duration("target", 0, "finish within this duration, from 1ms to 720h in whole milliseconds")
	format := fs.String("format", "text", "output format: text, markdown or json")
	if err := fs.parse(args); err != nil {
		return err
	}

	visited := visitedFlags(fs.FlagSet)
	if !visited["max-machines"] {
		*machines = 8
	}

	switch {
	case fs.NArg() != 0:
		return fs.fail("unexpected argument %q; the test list comes on stdin", fs.Arg(0))
	case *dir == "":
		return fs.fail("--dir must not be empty")
	case *machines < 1 || *machines > split.MaxMachines:
		return fs.fail("--max-machines must be from 1 to %d", split.MaxMachines)
	case *setup < 0 || *setup%time.Millisecond != 0 || setup.Milliseconds() > timing.MaxDurationMS:
		return fs.fail("--setup must be 0s to 720h in whole milliseconds")
	case visited["target"] && (*target <= 0 || *target%time.Millisecond != 0 || target.Milliseconds() > timing.MaxDurationMS):
		return fs.fail("--target must be 1ms to 720h in whole milliseconds")
	case *format != "text" && *format != "markdown" && *format != "json":
		return fs.fail("--format must be text, markdown or json")
	case getenv("BUNPO_SPEEDS") != "":
		return fs.fail("estimate assumes equal machine speeds; unset BUNPO_SPEEDS")
	}

	inv, err := readInventory(stdin)
	if err != nil {
		return err
	}

	file, err := estimateTimings(*dir)
	if err != nil {
		return err
	}

	var targetMS *int64
	if visited["target"] {
		targetMS = new(target.Milliseconds())
	}

	f, err := split.Estimate(inv, file, *machines, setup.Milliseconds(), targetMS)
	if err != nil {
		return err
	}

	if *format == "json" {
		return json.NewEncoder(stdout).Encode(f)
	}

	_, err = io.WriteString(stdout, renderEstimate(f, file, *format == "markdown"))
	return err
}

func estimateTimings(dir string) (timing.File, error) {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, os.ErrNotExist) {
		return timing.File{}, nil
	}
	if err != nil {
		return timing.File{}, err
	}
	defer root.Close()

	file, _, err := readTimings(root)
	return file, err
}

func renderEstimate(f split.Forecast, file timing.File, markdown bool) string {
	var b strings.Builder
	if markdown {
		b.WriteString("## Bunpō estimate\n\n")
	}

	fmt.Fprintf(&b, "Timings for %d of %d tests. ", f.Timed, f.Tests)
	switch f.Status {
	case "no_history":
		b.WriteString("No matching history. Run split, record and merge before estimating.\n")
		return b.String()
	case "no_positive_durations":
		b.WriteString("All recorded medians are zero. No estimate available.\n")
		return b.String()
	case "partial":
		fmt.Fprintf(&b, "Warning: using the median of %s for %d unknown %s. ", estimateTime(f.FillMS), f.Unknown, plural(f.Unknown, "test", "tests"))
	}

	fmt.Fprintf(&b, "Estimates assume equal-speed machines start together and run tests serially after %s setup each.", estimateTime(f.SetupMS))
	if f.MaxMachines > f.Tests {
		b.WriteString(" The comparison stops at one machine per test.")
	}
	b.WriteString("\n\n")

	name := diagnostic.Path(f.Longest.Test)
	if markdown {
		name = mdCode(name)
	}

	fastest := f.Estimates[*f.FastestMachines-1]
	minimum := f.Longest.DurationMS + f.SetupMS
	belowMinimum := f.TargetMS != nil && *f.TargetMS < minimum

	source := "inventory median"
	ms, recorded := file.Duration(f.Longest.Test)
	if recorded {
		source = "recorded median"
	}

	fmt.Fprintf(&b, "Longest estimated test: %s (%s %s). ", name, source, estimateTime(f.Longest.DurationMS))
	if belowMinimum {
		fmt.Fprintf(&b, "The %s target is below the estimated minimum of %s including setup.", estimateTime(*f.TargetMS), estimateTime(minimum))
	} else {
		fmt.Fprintf(&b, "Estimated minimum including setup: %s.", estimateTime(minimum))
	}

	_, _, isCase := split.SplitCaseID(f.Longest.Test)
	setupConsumesTarget := f.TargetMS != nil && f.SetupMS >= *f.TargetMS
	if setupConsumesTarget {
		b.WriteString(" Setup alone uses the entire target or more.")
	} else if recorded && ms > 0 && !isCase && (belowMinimum || fastest.FinishMS == minimum) {
		b.WriteString(" Check whether this file can be split into cases.")
	}
	b.WriteString("\n\n")

	w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	rowFormat := "%d\t%s\t%s\t%s\t%s\n"
	if markdown {
		fmt.Fprint(w, "| Machines | Slowest shard | Elapsed | Total runner time | Saved vs 1 |\n| ---: | ---: | ---: | ---: | ---: |\n")
		rowFormat = "| %d | %s | %s | %s | %s |\n"
	} else {
		fmt.Fprint(w, "Machines\tSlowest shard\tElapsed\tTotal runner time\tSaved vs 1\n")
	}

	for _, row := range f.Estimates {
		fmt.Fprintf(w, rowFormat, row.Machines, estimateTime(row.TestMS), estimateTime(row.FinishMS),
			estimateTime(row.RunnerMS), estimateTime(f.Estimates[0].FinishMS-row.FinishMS))
	}
	_ = w.Flush() // strings.Builder never fails.
	b.WriteString("\n")

	fmt.Fprintf(&b, "Fastest: %d %s in %s.", fastest.Machines, plural(fastest.Machines, "machine", "machines"), estimateTime(fastest.FinishMS))

	switch {
	case belowMinimum:
		b.WriteByte('\n')
	case f.RecommendedMachines == nil:
		if len(f.Estimates) == 1 {
			fmt.Fprintf(&b, " Only 1 machine was evaluated. It misses the %s target.\n", estimateTime(*f.TargetMS))
		} else {
			fmt.Fprintf(&b, " No estimate from 1 to %d machines meets the %s target.\n", len(f.Estimates), estimateTime(*f.TargetMS))
		}
	default:
		n := *f.RecommendedMachines
		fmt.Fprintf(&b, " Recommended: %d %s", n, plural(n, "machine", "machines"))
		if f.TargetMS != nil {
			fmt.Fprintf(&b, " to meet the %s target", estimateTime(*f.TargetMS))
		}
		b.WriteString(".\n")
	}
	return b.String()
}

// Keep sub-second differences visible when a target is close. Suite totals
// can exceed the range of time.Duration even though individual tests cannot.
func estimateTime(ms int64) string {
	if ms > math.MaxInt64/int64(time.Millisecond) {
		return fmt.Sprintf("%dms", ms)
	}

	return (time.Duration(ms) * time.Millisecond).String()
}
