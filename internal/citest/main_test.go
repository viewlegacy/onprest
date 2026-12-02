package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Every eligible test belongs to exactly one shard; exclusions are explicit.
func TestPartitionCoverage(t *testing.T) {
	tests := []testCase{{"TestA", "common_test.go"}, {"TestB", "native_test.go"}, {"TestC", "native_test.go"}, {"TestD", "native_test.go"}}
	seen := map[string]int{}
	for shard := 1; shard <= 2; shard++ {
		for _, name := range partition(tests, regexp.MustCompile("^Test"), regexp.MustCompile("^TestC$"), regexp.MustCompile("native"), shard, 2) {
			seen[name]++
		}
	}
	if len(seen) != 2 || seen["TestB"] != 1 || seen["TestD"] != 1 {
		t.Fatal(seen)
	}
}

func TestRunnerRejectsFailuresSkipsAndEmptyRunsAndKeepsEvidence(t *testing.T) {
	if mode := os.Getenv("CITEST_HELPER_MODE"); mode != "" {
		if mode != "empty" {
			fmt.Printf(`{"Action":%q,"Package":"fixture","Test":"TestFixture","Elapsed":0.1}`+"\n", mode)
		}
		fmt.Println(`{"Action":"pass","Package":"fixture","Elapsed":0.2}`)
		os.Exit(0)
	}
	t.Setenv("GITHUB_STEP_SUMMARY", "")
	for _, mode := range []string{"pass", "fail", "skip", "empty"} {
		t.Run(mode, func(t *testing.T) {
			log := filepath.Join(t.TempDir(), "tests.jsonl")
			cmd := exec.Command(os.Args[0], "-test.run=^TestRunnerRejectsFailuresSkipsAndEmptyRunsAndKeepsEvidence$")
			cmd.Env = append(os.Environ(), "CITEST_HELPER_MODE="+mode)
			if status := run(log, cmd); (status == 0) != (mode == "pass") {
				t.Fatalf("%s: status %d", mode, status)
			}
			for _, path := range []string{log, log + ".md"} {
				if data, err := os.ReadFile(path); err != nil || len(data) == 0 {
					t.Fatalf("missing evidence %s: %v", path, err)
				}
			}
			if data, _ := os.ReadFile(log + ".md"); mode == "skip" && !strings.Contains(string(data), "skipped: 1") {
				t.Fatal(string(data))
			}
		})
	}
}
