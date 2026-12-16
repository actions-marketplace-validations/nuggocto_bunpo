package main

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/nuggocto/bunpo/internal/ci"
	"github.com/nuggocto/bunpo/internal/diagnostic"
	"github.com/nuggocto/bunpo/internal/junit"
	"github.com/nuggocto/bunpo/internal/manifest"
	"github.com/nuggocto/bunpo/internal/split"
	"github.com/nuggocto/bunpo/internal/timing"
)

const noFileHint = `turn on file paths in your runner's JUnit report:
  pytest:     -o junit_family=xunit1
  Jest:       jest-junit with addFileAttribute: "true"
  Vitest:     use the Vitest guide's inline reporter with --format lines (or junit reporter with addFileAttribute: true)
  Playwright: run bunpo record with --file-from classname --path-prefix <testDir>`

var fileSources = map[string]junit.Source{
	"file":      junit.FileAttribute,
	"classname": junit.Classname,
	"suite":     junit.SuiteName,
}

type reportOptions struct {
	requireEntries bool
	format         string
	fileFrom       string
	caseFrom       string
	prefix         string
	splitFiles     map[string]bool
}

func (fs *flags) reportFlags(formatUsage string) *reportOptions {
	opts := new(reportOptions)
	fs.StringVar(&opts.format, "format", "junit", formatUsage)
	fs.StringVar(&opts.fileFrom, "file-from", "file", `where JUnit reports keep each test's file: "file", "classname" or "suite"`)
	fs.StringVar(&opts.caseFrom, "case-from", "", `match JUnit test cases in split files as file::name ("name" only, requires --format junit)`)
	fs.StringVar(&opts.prefix, "path-prefix", "", "directory to put before every path in the reports")
	return opts
}

func (opts reportOptions) validateFormat(fs *flags) error {
	_, ok := fileSources[opts.fileFrom]
	switch {
	case opts.format != "junit" && opts.format != "lines":
		return fs.fail(`--format must be "junit" or "lines"`)
	case !ok:
		return fs.fail(`--file-from must be "file", "classname" or "suite"`)
	case opts.caseFrom != "" && opts.caseFrom != "name":
		return fs.fail(`--case-from must be "name"`)
	case opts.caseFrom != "" && opts.format != "junit":
		return fs.fail(`--case-from can only be used with --format junit`)
	}
	return nil
}

func (opts reportOptions) validatePrefix(fs *flags) error {
	if opts.prefix == "" {
		return nil
	}
	if _, _, isCase := split.SplitCaseID(opts.prefix); isCase {
		return fs.fail(`invalid --path-prefix: must not contain "::"`)
	}
	if _, err := split.Canonical(opts.prefix, pathStyle()); err != nil {
		return fs.fail("invalid --path-prefix: %v", err)
	}
	return nil
}

func splitFileSet(ids []string) map[string]bool {
	var set map[string]bool
	for _, id := range ids {
		if file, _, isCase := split.SplitCaseID(id); isCase {
			if set == nil {
				set = make(map[string]bool)
			}
			set[file] = true
		}
	}
	return set
}

func cmdRecord(args []string, _ io.Reader, _ io.Writer, con *console, getenv func(string) string) error {
	fs := newFlags("record", "record [--index N] [--dir DIR] [--format junit|lines] [--file-from file|classname|suite] [--case-from name] [--path-prefix DIR] [REPORT...]", con)
	dir := fs.String("dir", defaultDir, "directory for Bunpō's files")
	indexFlag := fs.decimal("index", "this machine's index, as given to split (from BUNPO_INDEX or CI env if unset)")
	opts := fs.reportFlags(`"junit" for JUnit XML, or "lines" for a path and milliseconds per line`)

	parseErr := fs.parse(args)
	if !fs.canClean(args, parseErr) {
		return parseErr
	}

	visited := visitedFlags(fs.FlagSet)
	env := ci.Detect(getenv, split.MaxMachines)

	idx, err := resolveIndex(visited["index"], *indexFlag, env, split.MaxMachines)
	if err == nil && idx.isSet() {
		if err := removeStale(*dir, reportName(idx.value)); err != nil {
			return err
		}
	}
	if parseErr != nil {
		return parseErr
	}
	if err != nil {
		return fs.fail("%v", err)
	}
	if !idx.isSet() {
		return fs.fail("--index is required; %s", missingFlagHint("record", env.Recognized))
	}

	if err := opts.validateFormat(fs); err != nil {
		return err
	}
	if err := opts.validatePrefix(fs); err != nil {
		return err
	}

	root, err := openDir(*dir, false)
	if err != nil {
		return fmt.Errorf("%w; run bunpo split first", err)
	}
	defer root.Close()

	m, err := readManifest(root, *dir, idx.value)
	if err != nil {
		return err
	}

	if idx.fromEnv() {
		// Cross-check the manifest's machine count against the env/provider
		// total only when the index itself came from the environment, because
		// record has no --total flag to override an explicit split --total.
		detTot, err := resolveTotal(false, 0, env, idx.source == sourceProvider, split.MaxMachines)
		if err != nil {
			return err
		}

		if err := checkProviderTotalMismatch(idx, detTot, env); err != nil {
			return err
		}

		if detTot.isSet() && detTot.value != m.Machines {
			return fmt.Errorf("%s, but %s was split for %d machines", detTot.label(), manifestName(idx.value), m.Machines)
		}
	}

	if fs.NArg() == 0 && len(m.Tests) > 0 {
		return fmt.Errorf("no reports given, but machine %d was assigned %d tests", idx.value, len(m.Tests))
	}

	if opts.caseFrom == "name" {
		opts.splitFiles = splitFileSet(m.Tests)
	}
	files, err := readReports(fs.Args(), *opts)
	if err != nil {
		return err
	}

	if opts.format == "lines" && len(m.Tests) > 0 && len(files) == 0 {
		return fmt.Errorf("reports contain no entries for machine %d; the runner may have failed before writing them", idx.value)
	}

	if err := compareWithManifest(con, m, files); err != nil {
		return err
	}

	speed, err := split.ParseSpeed(m.Speed)
	if err != nil {
		return fmt.Errorf("%s: %w", manifestName(idx.value), err)
	}

	report, failed, skipped, err := runReport(m, speed, files)
	if err != nil {
		return err
	}

	data, err := manifest.EncodeRunReport(report)
	if err != nil {
		return err
	}

	if err := writeFile(root, reportName(idx.value), data); err != nil {
		return err
	}

	summary := fmt.Sprintf("recorded %d %s for machine %d%s", len(files), plural(len(files), "file", "files"), idx.value, sourceNote(idx, resolvedInt{}))
	if !speed.IsUnit() {
		summary += fmt.Sprintf(" (scaled by speed %s to speed-1 baseline)", speed.Text)
	}
	if failed > 0 {
		summary += fmt.Sprintf("; %d had failures and %s %s earlier times",
			failed, plural(failed, "keeps", "keep"), plural(failed, "its", "their"))
	}

	if skipped > 0 {
		summary += fmt.Sprintf("; %d had every case skipped and %s %s earlier times",
			skipped, plural(skipped, "keeps", "keep"), plural(skipped, "its", "their"))
	}

	con.info("%s", summary)
	return nil
}

func readManifest(root *os.Root, dir string, index int) (manifest.Manifest, error) {
	name := manifestName(index)

	data, found, err := readFile(root, name, manifest.MaxFileBytes)
	if err != nil {
		return manifest.Manifest{}, err
	}

	if !found {
		return manifest.Manifest{}, fmt.Errorf("no %s in %s; run bunpo split on this machine first", name, dir)
	}

	m, err := manifest.DecodeManifest(data)
	if err != nil {
		return manifest.Manifest{}, fmt.Errorf("%s: %w", name, err)
	}

	if m.Index != index {
		return manifest.Manifest{}, fmt.Errorf("%s is for machine %d", name, m.Index)
	}

	return m, nil
}

// compareWithManifest fails on reported files that were not assigned to this
// machine, since they may have run twice, and warns about assigned files the
// reports left out.
func compareWithManifest(con *console, m manifest.Manifest, files map[string]junit.File) error {
	var extra, missing []string
	for _, id := range m.Tests {
		if _, ok := files[id]; !ok {
			missing = append(missing, id)
		}
	}

	// Manifest IDs are unique and sorted. Only look for extras when the
	// reports contain more entries than we matched.
	if len(files) > len(m.Tests)-len(missing) {
		for id := range files {
			if _, found := slices.BinarySearch(m.Tests, id); !found {
				extra = append(extra, id)
			}
		}
		slices.Sort(extra)
	}

	splitHint := ""
	if len(extra) > 0 {
		sf := splitFileSet(m.Tests)
		for _, id := range extra {
			if sf[id] {
				splitHint = "\nthis machine was assigned sub-file cases; pass --case-from name (for simple testcase names) or use --format lines"
				break
			}
		}
	}

	switch {
	case len(extra) > 0 && len(m.Tests) == 0:
		return checkFailed("machine %d was assigned no tests, but the reports name %d files; "+
			"given no files, most runners run the whole suite, so skip the test command on a machine with no tests",
			m.Index, len(files))

	case len(extra) > 0 && len(extra) == len(files):
		return fmt.Errorf("none of the %d files in the reports were assigned to machine %d (first: %s); "+
			"check --index, --file-from and --path-prefix%s", len(files), m.Index, diagnostic.Path(extra[0]), splitHint)

	case len(extra) > 0:
		n := len(extra)
		return checkFailed("%d %s in the reports %s not assigned to machine %d, so %s may have run on two machines: %s\n"+
			"some runners treat file arguments as patterns; see the guide for your runner%s",
			n, plural(n, "file", "files"), plural(n, "was", "were"), m.Index, plural(n, "it", "they"), sample(extra, 5), splitHint)
	}

	if n := len(missing); n > 0 {
		con.warn("%d assigned %s no test cases in the reports and %s unrecorded: %s",
			n, plural(n, "file has", "files have"), plural(n, "stays", "stay"), sample(missing, 5))
	}

	return nil
}

// runReport turns report totals into observations and counts the files that
// record no time: those with a failure, and those whose every case was
// skipped. Timed files are multiplied by the machine's speed factor (in exact
// rational arithmetic, rounded half-up once per file) so timings from faster
// or slower machines are stored on one speed-1 baseline.
func runReport(m manifest.Manifest, speed split.Speed, files map[string]junit.File) (report manifest.RunReport, failed, skipped int, err error) {
	report = manifest.RunReport{Index: m.Index, Machines: m.Machines, RunID: m.RunID, Tests: make(timing.Report, len(files))}

	// compareWithManifest rejected extras. Visit the assigned IDs in byte
	// order so a scaling error still names the first offending test.
	for _, id := range m.Tests {
		f, ok := files[id]
		if !ok {
			continue
		}
		switch {
		case f.Failed:
			report.Tests[id] = timing.Observation{}
			failed++

		case f.Cases > 0 && f.Skipped == f.Cases:
			report.Tests[id] = timing.Observation{}
			skipped++

		default:
			ms, ok := f.ScaledMS(speed.Num, speed.Den)
			if !ok {
				return manifest.RunReport{}, 0, 0, fmt.Errorf(
					"%s scaled by speed %s exceeds %d ms; use speed 1 for your reference machine (for example --speeds 1.6,1)",
					diagnostic.Path(id), speed.Text, timing.MaxDurationMS,
				)
			}
			report.Tests[id] = timing.Observation{Timed: true, MS: ms}
		}
	}

	return report, failed, skipped, nil
}

// readReports adds up every report per canonical identifier, so
// "./spec/a_spec.rb" and "spec/a_spec.rb" count as one file.
func readReports(paths []string, opts reportOptions) (map[string]junit.File, error) {
	files := make(map[string]junit.File)
	var bytesRead int64

	for _, path := range paths {
		r, n, err := readReport(path, opts)
		if err != nil {
			return nil, err
		}

		// Once reports are combined, a sibling can hide an empty file.
		if opts.requireEntries && len(r.Files) == 0 {
			return nil, fmt.Errorf("%s: report contains no entries", diagnostic.Path(path))
		}

		bytesRead += n
		if bytesRead > maxAllReports {
			return nil, fmt.Errorf("reports add up to more than %d bytes", maxAllReports)
		}

		// Sorted, so a bad report always names the same file.
		// When ReadWithKey mapped JUnit keys, they are already canonical and prefixed.
		alreadyCanonical := opts.format == "junit" && opts.caseFrom == "name"
		for _, raw := range slices.Sorted(maps.Keys(r.Files)) {
			file := r.Files[raw]
			id := raw
			if !alreadyCanonical {
				var err error
				id, err = reportID(raw, opts.prefix)
				if err != nil {
					return nil, fmt.Errorf("%s: %w", diagnostic.Path(path), err)
				}
			}

			if _, exists := files[id]; !exists && len(files) >= split.MaxTests {
				return nil, fmt.Errorf("reports name more than %d files", split.MaxTests)
			}

			sum, ok := files[id].Add(file)
			if !ok {
				return nil, fmt.Errorf("%s adds up to more than %d ms across the reports", diagnostic.Path(id), timing.MaxDurationMS)
			}

			files[id] = sum
		}
	}

	return files, nil
}

// reportID checks the path as the report wrote it before adding the prefix,
// so "/a" with prefix "tests" fails instead of becoming "tests/a".
func reportID(raw, prefix string) (string, error) {
	id, err := split.Canonical(raw, pathStyle())
	if err != nil || prefix == "" {
		return id, err
	}

	return split.Canonical(prefix+"/"+id, pathStyle())
}

// readReport reads one report through an os.Root of its directory, so a
// symlink cannot point the read elsewhere. It returns the bytes read.
func readReport(path string, opts reportOptions) (junit.Report, int64, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return junit.Report{}, 0, err
	}
	defer root.Close()

	f, err := root.Open(filepath.Base(path))
	if err != nil {
		return junit.Report{}, 0, fmt.Errorf("%s: %w", diagnostic.Path(path), err)
	}
	defer f.Close()

	counted := &countingReader{r: f}

	var r junit.Report
	switch {
	case opts.format == "lines":
		r, err = junit.ReadLines(counted)
	case opts.caseFrom == "name":
		r, err = junit.ReadWithKey(counted, fileSources[opts.fileFrom], func(rawFile, caseName string) (string, error) {
			if _, _, hasCase := split.SplitCaseID(rawFile); hasCase {
				return "", fmt.Errorf("%w: file path %q must not contain \"::\"", junit.ErrInvalidReport, rawFile)
			}
			canonFile, err := reportID(rawFile, opts.prefix)
			if err != nil {
				return "", err
			}
			if !opts.splitFiles[canonFile] {
				return canonFile, nil
			}
			if caseName == "" {
				return "", fmt.Errorf("%w: test case in split file %q has no name attribute", junit.ErrInvalidReport, canonFile)
			}
			return split.Canonical(canonFile+"::"+caseName, pathStyle())
		})
	default:
		r, err = junit.Read(counted, fileSources[opts.fileFrom])
	}

	switch {
	case errors.Is(err, junit.ErrNoFile):
		return junit.Report{}, 0, fmt.Errorf("%s: %w; %s", diagnostic.Path(path), err, noFileHint)

	case err != nil:
		return junit.Report{}, 0, fmt.Errorf("%s: %w", diagnostic.Path(path), err)
	}

	return r, counted.n, nil
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}
