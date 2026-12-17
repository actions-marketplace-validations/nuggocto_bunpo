package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nuggocto/bunpo/internal/timing"
)

func TestEstimateJSONReadOnly(t *testing.T) {
	dir := t.TempDir()
	writeTimings(t, dir, timing.File{Tests: map[string]timing.Entry{
		"a":     {Samples: []int64{0, 5, 6}},
		"b":     {Samples: []int64{10}},
		"c":     {Samples: []int64{}},
		"stale": {Samples: []int64{1000}},
	}})

	files := map[string]string{}
	for _, name := range []string{planName, manifestName(0), reportName(0), "summary"} {
		put(t, filepath.Join(dir, name), []byte("keep"))
		files[name] = "keep"
	}

	data, err := os.ReadFile(filepath.Join(dir, timingsName))
	if err != nil {
		t.Fatal(err)
	}
	files[timingsName] = string(data)

	env := map[string]string{
		"BUNPO_INDEX":  "0",
		"BUNPO_TOTAL":  "1",
		envStepSummary: filepath.Join(dir, "summary"),
	}

	code, out, stderr := bunpoEnv(t, env, "c\nb\n./a\nb\n",
		"estimate", "--dir", dir, "--setup", "0.002s", "--target", "15ms", "--format", "json")
	if code != 0 || stderr != "" {
		t.Fatalf("exit %d: %s", code, stderr)
	}

	const want = `{
		"version":1,"status":"partial","tests":3,"timed":2,"unknown":1,"fill_ms":8,
		"setup_ms":2,"target_ms":15,"max_machines":8,"total_test_ms":23,
		"longest":{"test":"b","duration_ms":10},
		"estimates":[
			{"machines":1,"test_ms":23,"finish_ms":25,"runner_ms":25},
			{"machines":2,"test_ms":13,"finish_ms":15,"runner_ms":27},
			{"machines":3,"test_ms":10,"finish_ms":12,"runner_ms":29}
		],"fastest_machines":3,"target_met":true,"recommended_machines":2
	}`
	var got, expected map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(want), &expected); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, expected) {
		t.Fatalf("got %s, want %s", out, want)
	}

	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != len(files) {
		t.Fatalf("directory changed: %v, %v", entries, err)
	}
	for name, before := range files {
		after, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(after) != before {
			t.Fatalf("%s changed: %q, %v", name, after, err)
		}
	}
}

func TestEstimateUnavailable(t *testing.T) {
	cases := []struct {
		name       string
		missingDir bool
		tests      map[string]timing.Entry
		status     string
	}{
		{name: "missing directory", missingDir: true, status: "no_history"},
		{name: "missing timings", status: "no_history"},
		{
			name:   "stale history",
			tests:  map[string]timing.Entry{"stale": {Samples: []int64{50}}},
			status: "no_history",
		},
		{
			name: "only matching duration is zero",
			tests: map[string]timing.Entry{
				"stale": {Samples: []int64{50}},
				"a":     {Samples: []int64{0}},
			},
			status: "no_positive_durations",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if !tc.missingDir {
				if err := os.Mkdir(defaultDir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if tc.tests != nil {
				writeTimings(t, defaultDir, timing.File{Tests: tc.tests})
			}

			out, _ := mustBunpo(t, "a\nb", "estimate", "--format", "json", "--target", "1s")
			assertContains(t, out,
				`"status":"`+tc.status+`"`, `"estimates":[]`, `"longest":null`,
				`"fastest_machines":null`, `"target_met":null`, `"recommended_machines":null`,
			)

			if tc.missingDir {
				if _, err := os.Stat(defaultDir); !os.IsNotExist(err) {
					t.Fatalf("expected no directory, got %v", err)
				}
			}
		})
	}
}

func TestEstimateFormats(t *testing.T) {
	dir := t.TempDir()
	const id = "test.py::x|`a`\x1b[31m"
	writeTimings(t, dir, timing.File{Tests: map[string]timing.Entry{id: {Samples: []int64{1001}}}})

	for _, format := range []string{"text", "markdown"} {
		t.Run(format, func(t *testing.T) {
			out, _ := mustBunpo(t, id+"\nz", "estimate", "--dir", dir, "--format", format, "--setup", "1s", "--target", "2s")
			assertContains(t, out,
				"Warning", "1 unknown test", "1s setup", "2.001s", "4.002s", "Saved vs 1",
				"Fastest: 2 machines", "2s target is below the estimated minimum",
				"run tests serially", "one machine per test", `\x1b`,
			)
			assertNotContains(t, out, "\x1b", "Recommended:", "split into cases")

			if format == "markdown" {
				assertContains(t, out, "``\"test.py::x|`a`", "| 2 | 1.001s | 2.001s | 4.002s | 1.001s |")
			}
		})
	}

	out, _ := mustBunpo(t, id, "estimate", "--dir", dir, "--format", "json", "--target", "1s")
	assertContains(t, out, `"status":"ok"`, `"fastest_machines":1`, `"target_met":false`, `"recommended_machines":null`)

	out, _ = mustBunpo(t, id, "estimate", "--dir", dir, "--format", "json", "--max-machines", "256", "--setup", "720h")
	assertContains(t, out, `"target_ms":null`, `"target_met":null`, `"recommended_machines":1`, `"setup_ms":2592000000`)
}

func TestEstimateTargetBounds(t *testing.T) {
	dir := t.TempDir()
	writeTimings(t, dir, timing.File{Tests: map[string]timing.Entry{
		"slow.py": {Samples: []int64{2000}},
		"fast.py": {Samples: []int64{1000}},
	}})

	const input = "slow.py\nfast.py"

	cases := []struct {
		name    string
		input   string
		args    []string
		want    []string
		exclude []string
	}{
		{
			name:    "one machine misses target",
			input:   input,
			args:    []string{"--setup=1s", "--target=3s", "--max-machines=1"},
			want:    []string{"Only 1 machine was evaluated", "misses the 3s target", "4s"},
			exclude: []string{"below the estimated minimum", "split into cases", "No split meets"},
		},
		{
			name:    "two machines meet target",
			input:   input,
			args:    []string{"--setup=1s", "--target=3s", "--max-machines=2"},
			want:    []string{"Recommended: 2 machines to meet the 3s target"},
			exclude: []string{"one machine per test"},
		},
		{
			name:  "below minimum",
			input: input,
			args:  []string{"--setup=1s", "--target=2999ms"},
			want:  []string{"slow.py", "recorded median 2s", "2.999s target is below the estimated minimum of 3s", "split into cases"},
		},
		{
			name:    "setup consumes target",
			input:   input,
			args:    []string{"--setup=1s", "--target=1s"},
			want:    []string{"Setup alone"},
			exclude: []string{"split into cases"},
		},
		{
			name:    "machine cap prevents meeting target",
			input:   input + "\nother.py",
			args:    []string{"--max-machines=2", "--target=2s"},
			want:    []string{"No estimate from 1 to 2 machines meets the 2s target"},
			exclude: []string{"below the estimated minimum", "split into cases"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"estimate", "--dir", dir}, tc.args...)
			out, _ := mustBunpo(t, tc.input, args...)
			assertContains(t, out, tc.want...)
			assertNotContains(t, out, tc.exclude...)
		})
	}
}

func TestEstimateLongestUsesMedianFill(t *testing.T) {
	dir := t.TempDir()
	// The unknown file sorts first in a tie with the measured test.
	writeTimings(t, dir, timing.File{Tests: map[string]timing.Entry{"z.py": {Samples: []int64{2000}}}})

	out, _ := mustBunpo(t, "a.py\nz.py", "estimate", "--dir", dir, "--target=1s")
	assertContains(t, out, "a.py", "inventory median 2s", "estimated minimum of 2s")
	assertNotContains(t, out, "recorded median", "split into cases")
}

func TestEstimateInvalidInput(t *testing.T) {
	dir := t.TempDir()

	for _, arg := range []string{
		"--max-machines=0", "--max-machines=257", "--max-machines=08", "--max-machines=+1",
		"--setup=-1ms", "--setup=1.5ms", "--setup=720h1ms", "--target=0s", "--target=-1s",
		"--target=720h1ms", "--target=1us", "--target=", "--format=csv", "--speeds=1", "extra",
	} {
		t.Run(arg, func(t *testing.T) {
			code, out, stderr := bunpo(t, "a", "estimate", "--dir", dir, arg)
			name, _, _ := strings.Cut(arg, "=")
			if code != 2 || out != "" || !strings.Contains(stderr, strings.TrimPrefix(name, "--")) {
				t.Errorf("%s: exit %d, stdout %q, stderr %q", arg, code, out, stderr)
			}
		})
	}

	code, out, stderr := bunpoEnv(t, map[string]string{"BUNPO_SPEEDS": "1,2"}, "a", "estimate", "--dir", dir)
	if code != 2 || out != "" || !strings.Contains(stderr, "BUNPO_SPEEDS") {
		t.Fatalf("speeds: exit %d, stdout %q, stderr %q", code, out, stderr)
	}

	for _, tc := range []struct{ name, input string }{
		{"empty", ""},
		{"parent path", "../a"},
		{"file and case", "a\na::b"},
		{"duplicate normalized path", "./a\na"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, _ := bunpo(t, tc.input, "estimate", "--dir", dir)
			if code != 2 || out != "" {
				t.Errorf("inventory %q: exit %d, stdout %q", tc.input, code, out)
			}
		})
	}

	put(t, filepath.Join(dir, timingsName), []byte("{"))
	code, out, stderr = bunpo(t, "a", "estimate", "--dir", dir)
	if code != 2 || out != "" || !strings.Contains(stderr, timingsName) {
		t.Fatalf("timings: exit %d, stdout %q, stderr %q", code, out, stderr)
	}
}

func TestEstimateWriteFailure(t *testing.T) {
	dir := t.TempDir()

	for _, format := range []string{"text", "markdown", "json"} {
		t.Run(format, func(t *testing.T) {
			var stderr strings.Builder
			args := []string{"estimate", "--dir", dir, "--format", format}
			if code := run(args, strings.NewReader(suite), failingWriter{}, &stderr, noEnv); code != 2 {
				t.Fatalf("%s: exit %d after failed write, stderr %q", format, code, stderr.String())
			}
		})
	}
}
