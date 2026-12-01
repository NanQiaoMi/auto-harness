package eval

import (
	"os"
	"path/filepath"
	"testing"
)

// TestPackSuitesAreValid keeps the shipped pack suites honest: every task
// parses and validates, each pack has at least two tasks, and every pack has a
// held-out task so its report can show what it was not tuned on.
func TestPackSuitesAreValid(t *testing.T) {
	root := filepath.Join("..", "packs")
	suites, err := DiscoverSuites([]string{root})
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	if len(suites) != 5 {
		t.Fatalf("found %d pack suites, want 5: %+v", len(suites), suites)
	}
	for _, suite := range suites {
		// The suite name is the pack name, and the pack directory is its
		// parent.
		packDir := filepath.Dir(suite.Dir)
		if _, err := os.Stat(filepath.Join(packDir, "pack.json")); err != nil {
			t.Fatalf("%s is not a pack directory: %v", packDir, err)
		}
		tasks, err := Discover(suite.Dir)
		if err != nil {
			t.Fatalf("%s: %v", suite.Name, err)
		}
		// The roadmap number: five tasks per pack, at least one held out.
		if len(tasks) < 5 {
			t.Fatalf("%s has %d tasks; a pack needs at least 5", suite.Name, len(tasks))
		}
		heldOut := 0
		for index := range tasks {
			if err := tasks[index].Validate(); err != nil {
				t.Fatalf("%s/%s: %v", suite.Name, tasks[index].ID, err)
			}
			if len(tasks[index].Checks) == 0 {
				t.Fatalf("%s/%s has no checks", suite.Name, tasks[index].ID)
			}
			if tasks[index].HeldOut {
				heldOut++
			}
			// Every task must ship its fixture, or it fails for the wrong
			// reason at eval time.
			workspace := tasks[index].Workspace
			if workspace == "" {
				workspace = "workspace"
			}
			fixture := filepath.Join(tasks[index].Dir, workspace)
			if info, err := os.Stat(fixture); err != nil || !info.IsDir() {
				// A task with no fixture is legal (an empty workspace),
				// but a named one that does not exist is a bug.
				if tasks[index].Workspace != "" {
					t.Fatalf("%s/%s: fixture %s is missing", suite.Name, tasks[index].ID, fixture)
				}
			}
		}
		if heldOut == 0 {
			t.Fatalf("%s has no held-out task", suite.Name)
		}
	}
}
