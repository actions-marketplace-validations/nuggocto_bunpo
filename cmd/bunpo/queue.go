package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/nuggocto/bunpo/internal/ci"
	"github.com/nuggocto/bunpo/internal/diagnostic"
	"github.com/nuggocto/bunpo/internal/junit"
	"github.com/nuggocto/bunpo/internal/manifest"
	"github.com/nuggocto/bunpo/internal/queue"
	"github.com/nuggocto/bunpo/internal/queueapi"
	"github.com/nuggocto/bunpo/internal/queuerunner"
)

type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }

func (s *stringList) Set(v string) error {
	if v == "" {
		return errors.New("path must not be empty")
	}

	*s = append(*s, v)
	return nil
}

// isQueueInvocation reports whether args starts with --queue / -queue and
// returns the URL (if inline) plus the remaining flags.
func isQueueInvocation(args []string) (queueURL string, rest []string, ok bool) {
	if len(args) == 0 {
		return "", nil, false
	}

	a := args[0]
	switch {
	case a == "--queue" || a == "-queue":
		if len(args) == 1 {
			return "", nil, true
		}

		if args[1] == "-h" || args[1] == "--help" || args[1] == "-help" {
			return "", []string{"-h"}, true
		}

		return args[1], args[2:], true
	case strings.HasPrefix(a, "--queue="):
		return strings.TrimPrefix(a, "--queue="), args[1:], true
	case strings.HasPrefix(a, "-queue="):
		return strings.TrimPrefix(a, "-queue="), args[1:], true
	default:
		return "", nil, false
	}
}

func cmdQueue(queueURL string, args []string, stdin io.Reader, stdout io.Writer, con *console, getenv func(string) string) error {
	fs := newFlags("queue", "--queue URL --build ID [--index N] [--total M] [--dir DIR] --report PATH... [flags] < tests.txt -- command args...\n"+
		"       bunpo --queue URL --build ID --status [--dir DIR] [--run-id ID]", con)
	dir := fs.String("dir", defaultDir, "directory for Bunpō's files")
	buildID := fs.String("build", "", "build identifier (required)")
	statusMode := fs.Bool("status", false, "print build verdict and write report-0.json when resolved")
	runIDFlag := fs.String("run-id", "", "identifier for this CI run with --status (from BUNPO_RUN_ID or CI env if unset)")
	indexFlag := fs.decimal("index", "optional machine index metadata, 0 to 255 (from BUNPO_INDEX or CI env if unset)")
	totalFlag := fs.decimal("total", "number of parallel machines in worker mode (from BUNPO_TOTAL or CI env if unset)")

	var reportPaths stringList
	fs.Var(&reportPaths, "report", "test report path written by the command (repeatable, required in worker mode)")
	opts := fs.reportFlags(`"junit" for JUnit XML, or "lines" for two-column timings`)

	leaseTTL := fs.Duration("lease-ttl", time.Duration(queue.DefaultLeaseTTLMS)*time.Millisecond, "lease TTL duration (minimum enforced by server)")
	buildTimeout := fs.Duration("build-timeout", time.Duration(queue.DefaultBuildTimeoutMS)*time.Millisecond, "build deadline duration")
	maxAttempts := fs.Int("max-attempts", queue.DefaultMaxAttempts, "maximum attempts per test (1 to 10)")
	maxBatch := fs.Int("max-batch", queue.DefaultMaxBatch, "maximum tests per lease (1 to 200)")
	minBatchDuration := fs.Duration("min-batch-duration", 0,
		"minimum predicted batch duration, capped at a share of remaining first attempts (whole milliseconds, 0 to 24h)")
	allowInsecure := fs.Bool("allow-insecure-http", false, "allow plain http:// outside loopback (for private networks)")

	parseErr := fs.parse(args)
	if !fs.canClean(args, parseErr) {
		return parseErr
	}

	// Remove any leftover report-0.json before the checks below, so a failed
	// --status call never leaves an older verdict for merge.
	if *statusMode {
		if err := removeStale(*dir, reportName(0)); err != nil {
			return err
		}
	}

	if parseErr != nil {
		return parseErr
	}

	if queueURL == "" {
		return fs.fail("--queue URL is required")
	}

	if *buildID == "" {
		return fs.fail("--build is required")
	}

	if !queue.ValidBuildID(*buildID) {
		return fs.fail("invalid --build %q", *buildID)
	}

	if *allowInsecure {
		if u, err := url.Parse(queueURL); err == nil && u.Scheme == "http" {
			con.warn("using plain http:// with --allow-insecure-http; ensure transport security on this network")
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	visited := visitedFlags(fs.FlagSet)

	if *statusMode {
		if visited["min-batch-duration"] {
			return fs.fail("--min-batch-duration is only valid in worker mode")
		}

		if fs.NArg() > 0 {
			return fs.fail("unexpected argument %q with --status", fs.Arg(0))
		}

		env := ci.Detect(getenv, queue.MaxMachines)
		runID, err := resolveRunID(visited["run-id"], *runIDFlag, env)
		if err != nil {
			return fs.fail("%v", err)
		}

		tok := getenv("BUNPO_QUEUE_READ_TOKEN")
		if tok == "" {
			tok = getenv("BUNPO_QUEUE_TOKEN")
		}

		if tok == "" {
			return fs.fail("BUNPO_QUEUE_READ_TOKEN or BUNPO_QUEUE_TOKEN must be set")
		}

		client, err := queueapi.NewClient(queueapi.ClientConfig{
			BaseURL:           queueURL,
			Token:             tok,
			AllowInsecureHTTP: *allowInsecure,
		})
		if err != nil {
			return err
		}

		return runQueueStatus(ctx, client, *buildID, *dir, runID, con, getenv)
	}

	if visited["run-id"] {
		return fs.fail("--run-id is only valid with --status")
	}

	env := ci.Detect(getenv, queue.MaxMachines)

	tot, err := resolveTotal(visited["total"], *totalFlag, env, true, queue.MaxMachines)
	if err != nil {
		return fs.fail("%v", err)
	}

	if !tot.isSet() {
		return fs.fail("--total is required; %s", missingFlagHint("queue", env.Recognized))
	}

	idx, err := resolveIndex(visited["index"], *indexFlag, env, queue.MaxMachines)
	if err != nil {
		return fs.fail("%v", err)
	}

	// Mixed fleets can share a build with an explicit combined total.
	// Drop the provider's local index because it collides across fleets.
	var droppedProviderIndexMsg string
	if shard, mismatch := mismatchedShard(idx, tot, env); mismatch {
		droppedProviderIndexMsg = fmt.Sprintf("ignoring %s machine index (%s=%s differs from %s)",
			shard.Provider, shard.Total.Name, shard.Total.Raw, tot.label())
		idx = resolvedInt{}
	}

	if len(reportPaths) == 0 {
		return fs.fail("at least one --report path is required")
	}
	if err := opts.validateFormat(fs); err != nil {
		return err
	}

	switch {
	case leaseTTL.Milliseconds() <= 0:
		return fs.fail("--lease-ttl must be positive")
	case buildTimeout.Milliseconds() <= 0:
		return fs.fail("--build-timeout must be positive")
	case *maxAttempts < 1 || *maxAttempts > queue.MaxAttemptsLimit:
		return fs.fail("--max-attempts must be from 1 to %d", queue.MaxAttemptsLimit)
	case *maxBatch < 1 || *maxBatch > queue.MaxBatchLimit:
		return fs.fail("--max-batch must be from 1 to %d", queue.MaxBatchLimit)
	case *minBatchDuration < 0 || *minBatchDuration%time.Millisecond != 0 || minBatchDuration.Milliseconds() > queue.MaxMinBatchDurationMS:
		return fs.fail("--min-batch-duration must be whole milliseconds from 0 to 24h")
	case fs.NArg() == 0:
		return fs.fail("test command is required after --")
	}

	if err := opts.validatePrefix(fs); err != nil {
		return err
	}

	tok := getenv("BUNPO_QUEUE_TOKEN")
	if tok == "" {
		return fs.fail("BUNPO_QUEUE_TOKEN must be set")
	}

	client, err := queueapi.NewClient(queueapi.ClientConfig{
		BaseURL:           queueURL,
		Token:             tok,
		AllowInsecureHTTP: *allowInsecure,
	})
	if err != nil {
		return err
	}

	inv, err := readInventory(stdin)
	if err != nil {
		return err
	}

	root, err := openDir(*dir, true)
	if err != nil {
		return err
	}

	timings, _, err := readTimings(root)
	_ = root.Close()

	if err != nil {
		return err
	}

	ids := inv.IDs()
	preds := make([]*int64, len(ids))
	for i, id := range ids {
		if ms, ok := timings.Duration(id); ok {
			preds[i] = new(ms)
		}
	}

	if droppedProviderIndexMsg != "" {
		con.info("%s", droppedProviderIndexMsg)
	}

	if idx.fromEnv() || tot.fromEnv() {
		if idx.isSet() {
			con.info("using machine %d of %d%s", idx.value, tot.value, sourceNote(idx, tot))
		} else {
			con.info("using %d %s%s", tot.value, plural(tot.value, "machine", "machines"), sourceNote(resolvedInt{}, tot))
		}
	}

	var machineIdx *int
	if idx.isSet() {
		machineIdx = new(idx.value)
	}

	opts.requireEntries = true
	if opts.caseFrom == "name" {
		opts.splitFiles = splitFileSet(ids)
	}

	verdict, err := queuerunner.Run(ctx, queuerunner.RunConfig{
		Client:       client,
		BuildID:      *buildID,
		MachineIndex: machineIdx,
		Config: queue.Config{
			Machines:           tot.value,
			LeaseTTLMS:         leaseTTL.Milliseconds(),
			BuildTimeoutMS:     buildTimeout.Milliseconds(),
			MaxAttempts:        *maxAttempts,
			MaxBatch:           *maxBatch,
			MinBatchDurationMS: minBatchDuration.Milliseconds(),
		},
		Tests:         ids,
		PredictionsMS: preds,
		Dir:           *dir,
		Command:       fs.Args(),
		ReportPaths:   reportPaths,
		Format:        opts.format,
		ReadReports: func(paths []string) (map[string]junit.File, error) {
			return readReports(paths, *opts)
		},
		Stdout:  stdout,
		Stderr:  con.w,
		LogInfo: con.info,
		LogWarn: con.warn,
	})

	if err != nil {
		return formatQueueRunError(err)
	}

	if verdict == queue.VerdictPassed {
		con.success("queue passed", "build %s passed (%d tests)", *buildID, len(ids))
		return nil
	}

	return checkFailed("build %s finished with verdict %s", *buildID, verdict)
}

func formatQueueRunError(err error) error {
	var extraErr *queuerunner.ExtraFilesError
	if errors.As(err, &extraErr) {
		return checkFailed("%v\nsome runners treat file arguments as patterns; see the guide for your runner", extraErr)
	}

	var apiErr *queueapi.APIError
	if errors.As(err, &apiErr) {
		if apiErr.HTTPStatus == 400 {
			return err
		}

		if apiErr.Code == queueapi.ErrCodeAtCapacity {
			return checkFailed("queue server is at capacity: %s", apiErr.Message)
		}

		return checkFailed("%v", err)
	}

	return checkFailed("%v", err)
}

func runQueueStatus(ctx context.Context, client *queueapi.Client, buildID, dir string, runID resolvedRunID, con *console, getenv func(string) string) error {
	root, err := openDir(dir, true)
	if err != nil {
		return err
	}
	defer root.Close()

	existing, err := indexedFiles(root, "report-")
	if err != nil {
		return err
	}

	if len(existing) > 0 {
		return checkFailed("found other run report(s) in %s (for example %s); clean the directory before running --status", dir, reportName(existing[0]))
	}

	res, err := queuerunner.RunStatus(ctx, queuerunner.StatusConfig{
		Client:  client,
		BuildID: buildID,
	})
	if err != nil {
		return checkFailed("%v", err)
	}

	st := res.Status

	con.info("build %s: verdict %s (%d passed, %d skipped, %d failed, %d unresolved, %d pending, %d leased)",
		st.BuildID, st.Verdict, st.Counts.Passed, st.Counts.Skipped, st.Counts.Failed, st.Counts.Unresolved, st.Counts.Pending, st.Counts.Leased)

	for _, c := range st.Conflicts {
		con.warn("init conflict from runner %s: %s", diagnostic.Path(c.RunnerID), diagnostic.Path(c.Reason))
	}

	if st.ConflictsTruncated {
		con.warn("more init conflicts occurred past the 8-entry limit")
	}

	for _, p := range st.Problems {
		con.warn("%s: %s (attempts: %d)", p.State, diagnostic.Path(p.Test), p.Generation)
	}

	if line := stderrFlakyLine(res.Flaky); line != "" {
		con.info("%s", line)
	}

	if res.HasReport {
		for _, line := range queueEfficiencyLines(res.Efficiency) {
			con.info("%s", line)
		}
		if warning := queueEfficiencyWarning(res.Efficiency); warning != "" {
			con.warn("%s", warning)
		}
		res.Report.RunID = runID.value
		data, err := manifest.EncodeRunReport(res.Report)
		if err != nil {
			return err
		}

		if err := writeFile(root, reportName(0), data); err != nil {
			return err
		}

		con.info("wrote %s (%d files)%s for bunpo merge", reportName(0), len(res.Report.Tests), runIDNote(runID))
	} else {
		con.info("queue efficiency unavailable for this build")
	}

	writeStepSummary(getenv, renderQueueStepSummary(buildQueueSummary(res, maxStepSummaryRows)), con)

	if st.Verdict == queue.VerdictPassed {
		con.success("queue passed", "build %s passed (%d tests)", st.BuildID, st.Counts.Total)
		return nil
	}

	return checkFailed("build %s verdict is %s", st.BuildID, st.Verdict)
}
