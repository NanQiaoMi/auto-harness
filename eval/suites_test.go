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
	if len(tasks) != 20 {
		t.Fatalf("discovered %d tasks, want 20", len(tasks))
	}

	wantSuites := map[string]int{
		"coding-core":    10,
		"research-local": 5,
		"ops-core":       3,
		"data-core":      2,
	}
	wantDomains := map[string]int{
		"coding":   10,
		"research": 5,
		"ops":      3,
		"data":     2,
	}
	suites := map[string]int{}
	domains := map[string]int{}
	for _, task := range tasks {
		suites[task.Suite]++
		domains[task.Domain]++
		if task.Repeats != 3 {
			t.Errorf("%s: repeats = %d, want 3 for a baseline task", task.ID, task.Repeats)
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
