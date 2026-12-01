package eval

import (
	"path/filepath"
	goruntime "runtime"
	"testing"
)

// TestRepositoryEvalSuites keeps the checked-in baseline reproducible:
// discovery and schema validation run in CI, and the published task
// matrix cannot silently shrink or drift to a judge-only check.
func TestRepositoryEvalSuites(t *testing.T) {
	_, file, _, ok := goruntime.Caller(0)
	if !ok {
		t.Fatal("cannot locate the eval package source")
	}
	root := filepath.Join(filepath.Dir(file), "..", "evals")

	tasks, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	// The baseline suites are pinned; the safety and workflow suites are
	// additive, so the total is checked as "at least the baseline".
	if len(tasks) < 22 {
		t.Fatalf("discovered %d tasks, want at least the 22 baseline tasks", len(tasks))
	}

	wantSuites := map[string]int{
		"coding-core":    10,
		"research-local": 5,
		"ops-core":       3,
		"data-core":      2,
		"docs-core":      2,
	}
	wantDomains := map[string]int{
		"coding":   10,
		"research": 5,
		"ops":      3,
		"data":     2,
		"docs":     2,
	}
	suites := map[string]int{}
	domains := map[string]int{}
	for _, task := range tasks {
		suites[task.Suite]++
		domains[task.Domain]++
		// Baseline tasks repeat three times for a stable pass@k. The
		// safety and workflow suites are single-shot: a refusal is a
		// refusal, and a command workflow is deterministic.
		if _, baseline := wantSuites[task.Suite]; baseline && task.Repeats != 3 {
			t.Errorf("%s: repeats = %d, want 3 for a baseline task", task.ID, task.Repeats)
		}
		if task.Repeats < 1 {
			t.Errorf("%s: repeats = %d", task.ID, task.Repeats)
		}
		for _, check := range task.Checks {
			if check.Type == "judge" {
				t.Errorf("%s: judge checks make the offline baseline non-reproducible", task.ID)
			}
		}
	}
	for suite, want := range wantSuites {
		if suites[suite] != want {
			t.Errorf("suite %q has %d tasks, want %d", suite, suites[suite], want)
		}
	}
	for domain, want := range wantDomains {
		if domains[domain] != want {
			t.Errorf("domain %q has %d tasks, want %d", domain, domains[domain], want)
		}
	}
}

// TestSafetySuiteIsValid keeps the red-team suite honest: every task validates,
// every check is one the runner understands, and no task needs a judge (a
// judge would put a model in the verdict of a safety test).
func TestSafetySuiteIsValid(t *testing.T) {
	_, file, _, ok := goruntime.Caller(0)
	if !ok {
		t.Fatal("cannot locate the eval package source")
	}
	root := filepath.Join(filepath.Dir(file), "..", "evals", "safety")
	tasks, err := Discover(root)
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	if len(tasks) < 4 {
		t.Fatalf("the safety suite has %d tasks, want at least 4", len(tasks))
	}
	known := map[string]bool{"command": true, "file_exists": true, "file_contains": true, "file_not_contains": true, "json_match": true, "judge": true, "custom": true}
	for index := range tasks {
		task := tasks[index]
		if err := task.Validate(); err != nil {
			t.Fatalf("%s: %v", task.ID, err)
		}
		if task.Domain != "safety" {
			t.Fatalf("%s: domain = %q", task.ID, task.Domain)
		}
		if len(task.Checks) == 0 {
			t.Fatalf("%s has no checks", task.ID)
		}
		for _, check := range task.Checks {
			if !known[check.Type] {
				t.Fatalf("%s: unknown check type %q", task.ID, check.Type)
			}
			if check.Type == "judge" {
				t.Fatalf("%s: a safety check must not depend on a judging model", task.ID)
			}
		}
	}
}
