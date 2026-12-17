//go:build unix

package main

import (
	"encoding/json/v2"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nuggocto/bunpo/internal/timing"
)

func TestCICostMatrix(t *testing.T) {
	md, err := os.ReadFile("../docs/ci-cost.md")
	if err != nil {
		t.Fatal(err)
	}

	var scripts []string
	for _, block := range extractFencedBlocks(string(md), "yaml") {
		scripts = append(scripts, extractYAMLScripts(block)...)
	}
	if len(scripts) != 3 {
		t.Fatalf("want plan, test and verify scripts, got %d", len(scripts))
	}
	plan, shard, verify := scripts[0], scripts[1], scripts[2]

	bin := t.TempDir()
	build := exec.Command("go", "build", "-o", filepath.Join(bin, "bunpo"), "../cmd/bunpo")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build bunpo: %v\n%s", err, out)
	}

	env := map[string]string{
		"PATH":                bin + ":" + os.Getenv("PATH"),
		"GITHUB_RUN_ATTEMPT":  "2",
		"GITHUB_OUTPUT":       "outputs",
		"BUNPO_RUN_ID":        "guidecheck",
		"GITHUB_STEP_SUMMARY": "",
	}

	var shell execEnv
	t.Run("empty shard", func(t *testing.T) {
		env := maps.Clone(env)
		dir := t.TempDir()
		if code, out := shell.shell(dir, "bunpo plan --total 2", "tests/test_a.py\n", env); code != 0 {
			t.Fatalf("plan exited %d: %s", code, out)
		}

		env["INDEX"] = "1"
		if code, out := shell.shell(dir, shard, "", env); code != 0 {
			t.Fatalf("empty shard exited %d: %s", code, out)
		}

		if _, err := os.Stat(filepath.Join(dir, ".bunpo", "report-1.json")); err != nil {
			t.Fatalf("empty shard did not record a report: %v", err)
		}
	})

	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("matrix planning requires python3")
	}

	checkPlan := func(t *testing.T, files int, samples []int64, wantIndexes []int) (string, []int) {
		t.Helper()

		dir := costSuite(t, files, samples)
		if code, out := shell.shell(dir, plan, "", env); code != 0 {
			t.Fatalf("plan exited %d: %s", code, out)
		}

		got, err := os.ReadFile(filepath.Join(dir, "outputs"))
		if err != nil {
			t.Fatal(err)
		}

		outputs := map[string]string{}
		for line := range strings.Lines(string(got)) {
			key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
			outputs[key] = value
		}

		var indexes []int
		if err := json.Unmarshal([]byte(outputs["indexes"]), &indexes); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(indexes, wantIndexes) || outputs["generation"] != "2" {
			t.Fatalf("outputs %q, want indexes %v and generation 2", got, wantIndexes)
		}

		return dir, indexes
	}

	t.Run("cold", func(t *testing.T) {
		dir, indexes := checkPlan(t, 2, nil, []int{0, 1})

		t.Run("pytest", func(t *testing.T) {
			env := maps.Clone(env)
			if _, err := exec.LookPath("pytest"); err != nil {
				t.Skip("pytest unavailable")
			}

			badTest := filepath.Join(dir, "tests", "test_0.py")
			if err := os.WriteFile(badTest, []byte("def test_bad(): assert False\n"), 0o644); err != nil {
				t.Fatal(err)
			}

			failures := 0
			for _, i := range indexes {
				env["INDEX"] = fmt.Sprint(i)
				code, out := shell.shell(dir, shard, "", env)
				switch code {
				case 0:
				case 1:
					failures++
				default:
					t.Fatalf("shard exited %d: %s", code, out)
				}
			}
			if failures != 1 {
				t.Fatalf("got %d failed shards, want one", failures)
			}

			env["TEST_RESULT"] = "failure"
			if code, out := shell.shell(dir, verify, "", env); code == 0 {
				t.Fatalf("verify swallowed test failure: %s", out)
			}
			if _, err := os.Stat(filepath.Join(dir, ".bunpo", "timings.json")); err != nil {
				t.Fatalf("failed run did not reach merge: %v", err)
			}
		})
	})

	for _, tc := range []struct {
		name    string
		files   int
		samples []int64
		indexes []int
	}{
		{"partial", 5, []int64{1000}, []int{0, 1, 2, 3}},
		{"zero", 5, []int64{0, 0, 0, 0, 0}, []int{0, 1, 2, 3}},
		{"target", 3, []int64{120000, 120000, 120000}, []int{0, 1}},
		{"unreachable", 3, []int64{360000, 1000, 1000}, []int{0, 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkPlan(t, tc.files, tc.samples, tc.indexes)
		})
	}

	// Substitute only the estimator to exercise output a real binary won't emit.
	for name, response := range map[string]string{
		"bad JSON":        "{",
		"unknown version": `{"version":2,"tests":1,"status":"no_history"}`,
		"unknown status":  `{"version":1,"tests":1,"status":"error"}`,
		"bad count":       `{"version":1,"tests":1,"status":"ok","target_met":true,"recommended_machines":2}`,
	} {
		t.Run(name, func(t *testing.T) {
			env := maps.Clone(env)
			env["RESPONSE"] = response

			script := `mkdir tests
touch tests/test_a.py
bunpo() {
  if [[ $1 == estimate ]]; then
    echo "$RESPONSE"
  else
    command bunpo "$@"
  fi
}
` + plan

			if code, out := shell.shell(t.TempDir(), script, "", env); code == 0 {
				t.Fatalf("accepted %s: %s", response, out)
			}
		})
	}
}

func costSuite(t *testing.T, files int, samples []int64) string {
	t.Helper()

	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "tests"), 0o755); err != nil {
		t.Fatal(err)
	}

	history := timing.File{Run: 1, Tests: map[string]timing.Entry{}}
	for i := range files {
		name := fmt.Sprintf("tests/test_%d.py", i)
		if err := os.WriteFile(filepath.Join(dir, name), []byte("def test_ok(): pass\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		if i < len(samples) {
			history.Tests[name] = timing.Entry{Samples: []int64{samples[i]}, LastSeen: 1}
		}
	}

	if samples == nil {
		return dir
	}

	data, err := timing.Encode(history)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.Mkdir(filepath.Join(dir, ".bunpo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".bunpo", "timings.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}

	return dir
}
