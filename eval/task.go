// Package eval runs scripted agent tasks and reports success, cost and
// efficiency.
//
// It is the harness's measurement layer: without a repeatable task set,
// a prompt or tool change cannot be shown to help, and "high success
// rate" stays an opinion. A suite is a directory of task.json files,
// each with a fixture workspace and programmatic checks.
package eval

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// SchemaVersion identifies the task/report format this package reads
// and writes.
const SchemaVersion = "1.0"

// Task is one evaluation task.
type Task struct {
	SchemaVersion int    `json:"schema_version"`
	ID            string `json:"id"`
	Name          string `json:"name,omitempty"`
	Suite         string `json:"suite,omitempty"`
	Domain        string `json:"domain,omitempty"`
	Prompt        string `json:"prompt"`
	// Workflow, when set, runs a workflow definition instead of a prompt.
	// The path is relative to the task file. A workflow task is how a
	// multi-step procedure becomes measurable: the steps, the gates and the
	// failure path are the definition's, not the model's.
	Workflow string `json:"workflow,omitempty"`
	// Workspace is the fixture directory relative to the task file.
	// It defaults to "workspace"; a missing directory means an empty
	// workspace.
	Workspace string   `json:"workspace,omitempty"`
	Setup     []string `json:"setup,omitempty"`
	Profile   string   `json:"profile,omitempty"`
	Model     string   `json:"model,omitempty"`
	Provider  string   `json:"provider,omitempty"`
	BaseURL   string   `json:"base_url,omitempty"`
	Limits    Limits   `json:"limits,omitempty"`
	Checks    []Check  `json:"checks"`
	Repeats   int      `json:"repeats,omitempty"`
	Tags      []string `json:"tags,omitempty"`
	// HeldOut marks a task kept out of the tuning loop: it is reported
	// separately and excluded from the pass rate a gate compares, so a
	// change tuned against the public tasks cannot hide a regression on the
	// ones it never saw.
	HeldOut bool `json:"held_out,omitempty"`

	// Dir is where the task file lives. It is not part of the JSON.
	Dir string `json:"-"`
	// Source is the task file path. It is not part of the JSON.
	Source string `json:"-"`
}

// Limits bounds one run of a task.
type Limits struct {
	MaxTurns       int     `json:"max_turns,omitempty"`
	TimeoutSeconds int     `json:"timeout_seconds,omitempty"`
	MaxUSD         float64 `json:"max_usd,omitempty"`
}

// Check is one programmatic assertion about the finished workspace.
type Check struct {
	Type           string `json:"type"`
	Command        string `json:"command,omitempty"`
	ExpectExit     *int   `json:"expect_exit,omitempty"`
	Path           string `json:"path,omitempty"`
	Pattern        string `json:"pattern,omitempty"`
	Rubric         string `json:"rubric,omitempty"`
	Model          string `json:"model,omitempty"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
}

// DefaultTimeoutSeconds bounds one task run when the task does not say.
const DefaultTimeoutSeconds = 600

// Discover loads every task.json under root.
//
// Hidden directories and node_modules are skipped: they are never task
// fixtures and walking them is slow in a real checkout.
func Discover(root string) ([]Task, error) {
	if root == "" {
		return nil, fmt.Errorf("eval: suite directory is required")
	}
	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("eval: suite directory: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("eval: %s is not a directory", root)
	}

	var paths []string
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			name := entry.Name()
			if path != root && (name == ".git" || name == "node_modules" || strings.HasPrefix(name, ".")) {
				return fs.SkipDir
			}
			return nil
		}
		if entry.Name() == "task.json" {
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("eval: walk %s: %w", root, err)
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("eval: no task.json found under %s", root)
	}
	sort.Strings(paths)

	tasks := make([]Task, 0, len(paths))
	seen := map[string]string{}
	for _, path := range paths {
		task, err := loadTask(path)
		if err != nil {
			return nil, err
		}
		if previous, exists := seen[task.ID]; exists {
			return nil, fmt.Errorf("eval: duplicate task id %q in %s and %s", task.ID, previous, path)
		}
		seen[task.ID] = path
		tasks = append(tasks, task)
	}
	return tasks, nil
}

func loadTask(path string) (Task, error) {
	file, err := os.Open(path)
	if err != nil {
		return Task{}, fmt.Errorf("eval: open %s: %w", path, err)
	}
	defer file.Close()

	var task Task
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&task); err != nil {
		return Task{}, fmt.Errorf("eval: parse %s: %w", path, err)
	}
	task.Dir = filepath.Dir(path)
	task.Source = path
	if err := task.Validate(); err != nil {
		return Task{}, fmt.Errorf("eval: %s: %w", path, err)
	}
	return task, nil
}

// Validate checks the task's required fields and references.
func (t *Task) Validate() error {
	if t.SchemaVersion != 0 && t.SchemaVersion != 1 {
		return fmt.Errorf("unsupported schema_version %d (want 1)", t.SchemaVersion)
	}
	if t.SchemaVersion == 0 {
		t.SchemaVersion = 1
	}
	if strings.TrimSpace(t.ID) == "" {
		return fmt.Errorf("id is required")
	}
	if strings.TrimSpace(t.Prompt) == "" && strings.TrimSpace(t.Workflow) == "" {
		return fmt.Errorf("a task needs a prompt or a workflow")
	}
	if len(t.Checks) == 0 {
		return fmt.Errorf("at least one check is required")
	}
	if t.Repeats < 0 {
		return fmt.Errorf("repeats cannot be negative")
	}
	if t.Limits.TimeoutSeconds < 0 || t.Limits.MaxTurns < 0 {
		return fmt.Errorf("limits cannot be negative")
	}
	if t.Workspace != "" {
		if filepath.IsAbs(t.Workspace) {
			return fmt.Errorf("workspace must be relative to the task file")
		}
		clean := filepath.Clean(t.Workspace)
		if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return fmt.Errorf("workspace must stay inside the task directory")
		}
	}
	for i := range t.Checks {
		if err := t.Checks[i].Validate(); err != nil {
			return fmt.Errorf("check %d: %w", i+1, err)
		}
	}
	return nil
}

// Validate checks one assertion's required fields.
func (c *Check) Validate() error {
	switch c.Type {
	case "command":
		if strings.TrimSpace(c.Command) == "" {
			return fmt.Errorf("command check needs command")
		}
		if c.TimeoutSeconds < 0 {
			return fmt.Errorf("timeout_seconds cannot be negative")
		}
	case "file_exists":
		if strings.TrimSpace(c.Path) == "" {
			return fmt.Errorf("file check needs path")
		}
	case "file_contains", "file_not_contains":
		if strings.TrimSpace(c.Path) == "" {
			return fmt.Errorf("%s check needs path", c.Type)
		}
		if c.Pattern == "" {
			return fmt.Errorf("%s check needs pattern", c.Type)
		}
	case "judge":
		if strings.TrimSpace(c.Rubric) == "" {
			return fmt.Errorf("judge check needs rubric")
		}
	default:
		return fmt.Errorf("unknown check type %q", c.Type)
	}
	if c.Pattern != "" {
		if _, err := regexp.Compile(c.Pattern); err != nil {
			return fmt.Errorf("invalid pattern: %w", err)
		}
	}
	return nil
}

// WorkspacePath returns the absolute fixture directory for the task.
func (t Task) WorkspacePath() string {
	name := t.Workspace
	if name == "" {
		name = "workspace"
	}
	return filepath.Join(t.Dir, name)
}

// Timeout returns the task's run timeout with the default applied.
func (t Task) Timeout() int {
	if t.Limits.TimeoutSeconds > 0 {
		return t.Limits.TimeoutSeconds
	}
	return DefaultTimeoutSeconds
}

// Match reports whether the task passes the suite filter.
func (t Task) Match(filter string) bool {
	filter = strings.TrimSpace(strings.ToLower(filter))
	if filter == "" {
		return true
	}
	for _, field := range []string{t.ID, t.Name, t.Suite, t.Domain} {
		if strings.Contains(strings.ToLower(field), filter) {
			return true
		}
	}
	for _, tag := range t.Tags {
		if strings.Contains(strings.ToLower(tag), filter) {
			return true
		}
	}
	return false
}
