package eval

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTask(t *testing.T, root, dir string, task map[string]any) {
	t.Helper()
	taskDir := filepath.Join(root, dir)
	if err := os.MkdirAll(filepath.Join(taskDir, "workspace"), 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := json.MarshalIndent(task, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(taskDir, "task.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func validTask(id string) map[string]any {
	return map[string]any{
		"schema_version": 1,
		"id":             id,
		"suite":          "unit",
		"prompt":         "do the thing",
		"checks": []any{
			map[string]any{"type": "file_exists", "path": "workspace.txt"},
		},
	}
}

func TestDiscoverFindsAndSortsTasks(t *testing.T) {
	root := t.TempDir()
	writeTask(t, root, "b-task", validTask("b"))
	writeTask(t, root, "a-task", validTask("a"))

	tasks, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 2 {
		t.Fatalf("tasks = %d, want 2", len(tasks))
	}
	if tasks[0].ID != "a" || tasks[1].ID != "b" {
		// Discovery walks paths in order, so "a-task" comes first.
		t.Fatalf("task order = %q, %q", tasks[0].ID, tasks[1].ID)
	}
	if tasks[0].Dir == "" || tasks[0].Source == "" {
		t.Fatal("task source metadata is empty")
	}
}

func TestDiscoverRejectsDuplicateIDs(t *testing.T) {
	root := t.TempDir()
	writeTask(t, root, "one", validTask("same"))
	writeTask(t, root, "two", validTask("same"))
	if _, err := Discover(root); err == nil || !strings.Contains(err.Error(), "duplicate task id") {
		t.Fatalf("error = %v, want duplicate-id error", err)
	}
}

func TestDiscoverRejectsUnknownFields(t *testing.T) {
	root := t.TempDir()
	task := validTask("strict")
	task["unknown_field"] = true
	writeTask(t, root, "task", task)
	if _, err := Discover(root); err == nil {
		t.Fatal("want an error for an unknown field")
	}
}

func TestTaskValidateRejectsWorkspaceEscape(t *testing.T) {
	task := Task{
		ID:        "escape",
		Prompt:    "x",
		Workspace: "../outside",
		Checks:    []Check{{Type: "file_exists", Path: "x"}},
	}
	if err := task.Validate(); err == nil {
		t.Fatal("want an error for a workspace outside the task directory")
	}
}

func TestCheckValidateRejectsBadPattern(t *testing.T) {
	check := Check{Type: "file_contains", Path: "x", Pattern: "("}
	if err := check.Validate(); err == nil {
		t.Fatal("want an error for an invalid regex")
	}
}

func TestTaskMatch(t *testing.T) {
	task := Task{ID: "fix-bug", Suite: "coding-core", Domain: "coding", Tags: []string{"go"}}
	for _, filter := range []string{"", "fix", "CODING", "go"} {
		if !task.Match(filter) {
			t.Fatalf("filter %q did not match", filter)
		}
	}
	if task.Match("research") {
		t.Fatal("unrelated filter matched")
	}
}
