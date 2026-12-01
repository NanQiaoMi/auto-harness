// Package workflow runs a described sequence of agent and command steps.
//
// A single prompt is a request; a workflow is a plan the harness owns. The
// difference matters when the work has gates: run the tests, stop if they
// fail, ask the user before shipping, then review. The model can imitate that
// with the task plan, but it can also skip a step, forget the gate, or start
// over from the top after a crash.
//
// The engine is deliberately small: a DAG of steps, each of which is one agent
// prompt, one command, or one approval gate. Every transition is written to
// disk before the next one starts, so a run that dies resumes from the last
// completed step instead of from the first prompt.
package workflow

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// SchemaVersion is the definition schema this package accepts.
const SchemaVersion = 1

// Step kinds.
const (
	// KindAgent runs the agent with a prompt.
	KindAgent = "agent"
	// KindCommand runs a shell command; a non-zero exit fails the step.
	KindCommand = "command"
	// KindApproval asks a human (or a service) whether to continue.
	KindApproval = "approval"
)

// Step statuses.
const (
	StatusPending   = "pending"
	StatusRunning   = "running"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"
	StatusSkipped   = "skipped"
)

// Run statuses.
const (
	RunPending   = "pending"
	RunRunning   = "running"
	RunSucceeded = "succeeded"
	RunFailed    = "failed"
	RunCancelled = "cancelled"
)

// idPattern keeps step ids readable in event streams and file names.
var idPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,47}$`)

// profilePattern matches an agent profile name.
var profilePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)

// Definition is one workflow.
type Definition struct {
	SchemaVersion int    `json:"schema_version"`
	Name          string `json:"name"`
	Description   string `json:"description,omitempty"`
	// Steps are executed as their dependencies complete.
	Steps []Step `json:"steps"`
	// Limits bound the whole run.
	Limits Limits `json:"limits,omitempty"`
}

// Limits bound one run.
type Limits struct {
	// MaxParallel is how many ready steps may run at once. Default 1:
	// agent steps share a workspace, and two of them editing files is
	// rarely what the author meant.
	MaxParallel int `json:"max_parallel,omitempty"`
	// TimeoutSeconds bounds the whole run. Zero means no bound.
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
}

// Step is one unit of work.
type Step struct {
	ID string `json:"id"`
	// Title is a human label shown in events and the UI.
	Title string `json:"title,omitempty"`
	// Kind is agent, command or approval.
	Kind string `json:"kind"`
	// DependsOn lists the steps that must succeed first.
	DependsOn []string `json:"depends_on,omitempty"`
	// Prompt is the agent instruction (kind=agent).
	Prompt string `json:"prompt,omitempty"`
	// Profile runs this agent step as a different agent profile — a role.
	// A maker step and a checker step can differ in model, prompt and
	// tools while staying one workflow. Empty uses the runner's default.
	Profile string `json:"profile,omitempty"`
	// Command is the shell command (kind=command). It is trusted input: it
	// comes from the definition file, never from the model.
	Command string `json:"command,omitempty"`
	// Message is the question asked by an approval step.
	Message string `json:"message,omitempty"`
	// TimeoutSeconds bounds this step.
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
	// Retries is how many extra attempts a failing step gets.
	Retries int `json:"retries,omitempty"`
	// ContinueOnError lets the run go on after this step fails. The steps
	// that depend on it are still skipped.
	ContinueOnError bool `json:"continue_on_error,omitempty"`
}

// Load reads and validates a definition file.
func Load(path string) (Definition, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Definition{}, fmt.Errorf("workflow: %w", err)
	}
	definition, err := Parse(data)
	if err != nil {
		return Definition{}, fmt.Errorf("workflow: %s: %w", path, err)
	}
	return definition, nil
}

// Parse decodes and validates a definition.
func Parse(data []byte) (Definition, error) {
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	var definition Definition
	if err := decoder.Decode(&definition); err != nil {
		return Definition{}, fmt.Errorf("invalid definition: %w", err)
	}
	if err := definition.Validate(); err != nil {
		return Definition{}, err
	}
	return definition, nil
}

// Validate checks structure, dependencies and cycles.
func (d Definition) Validate() error {
	if d.SchemaVersion != SchemaVersion {
		return fmt.Errorf("schema_version must be %d", SchemaVersion)
	}
	if !idPattern.MatchString(d.Name) {
		return fmt.Errorf("name %q must match %s", d.Name, idPattern)
	}
	if len(d.Steps) == 0 {
		return fmt.Errorf("a workflow needs at least one step")
	}
	if d.Limits.MaxParallel < 0 || d.Limits.MaxParallel > 16 {
		return fmt.Errorf("limits.max_parallel must be between 0 and 16")
	}
	if d.Limits.TimeoutSeconds < 0 {
		return fmt.Errorf("limits.timeout_seconds must not be negative")
	}
	seen := map[string]bool{}
	for index, step := range d.Steps {
		if !idPattern.MatchString(step.ID) {
			return fmt.Errorf("steps[%d]: id %q must match %s", index, step.ID, idPattern)
		}
		if seen[step.ID] {
			return fmt.Errorf("step %q is declared twice", step.ID)
		}
		seen[step.ID] = true
	}
	for _, step := range d.Steps {
		switch step.Kind {
		case KindAgent:
			if strings.TrimSpace(step.Prompt) == "" {
				return fmt.Errorf("step %q: an agent step needs a prompt", step.ID)
			}
		case KindCommand:
			if strings.TrimSpace(step.Command) == "" {
				return fmt.Errorf("step %q: a command step needs a command", step.ID)
			}
		case KindApproval:
			// A message is optional; the default question names the step.
		default:
			return fmt.Errorf("step %q: kind %q must be agent, command or approval", step.ID, step.Kind)
		}
		if step.Profile != "" && !profilePattern.MatchString(step.Profile) {
			return fmt.Errorf("step %q: profile %q must match %s", step.ID, step.Profile, profilePattern)
		}
		if step.TimeoutSeconds < 0 {
			return fmt.Errorf("step %q: timeout_seconds must not be negative", step.ID)
		}
		if step.Retries < 0 || step.Retries > 10 {
			return fmt.Errorf("step %q: retries must be between 0 and 10", step.ID)
		}
		for _, dependency := range step.DependsOn {
			if dependency == step.ID {
				return fmt.Errorf("step %q depends on itself", step.ID)
			}
			if !seen[dependency] {
				return fmt.Errorf("step %q depends on unknown step %q", step.ID, dependency)
			}
		}
	}
	if _, err := d.Order(); err != nil {
		return err
	}
	return nil
}

// Order returns the steps in a deterministic topological order.
//
// Ties break on declaration order, so two runs of the same definition schedule
// the same way and a replayed event stream reads the same.
func (d Definition) Order() ([]Step, error) {
	index := map[string]int{}
	remaining := map[string]int{}
	children := map[string][]string{}
	for position, step := range d.Steps {
		index[step.ID] = position
		remaining[step.ID] = len(step.DependsOn)
		for _, dependency := range step.DependsOn {
			children[dependency] = append(children[dependency], step.ID)
		}
	}
	var ready []string
	for _, step := range d.Steps {
		if remaining[step.ID] == 0 {
			ready = append(ready, step.ID)
		}
	}
	sort.SliceStable(ready, func(i, j int) bool { return index[ready[i]] < index[ready[j]] })

	byID := map[string]Step{}
	for _, step := range d.Steps {
		byID[step.ID] = step
	}
	var ordered []Step
	for len(ready) > 0 {
		id := ready[0]
		ready = ready[1:]
		ordered = append(ordered, byID[id])
		next := children[id]
		sort.SliceStable(next, func(i, j int) bool { return index[next[i]] < index[next[j]] })
		for _, child := range next {
			remaining[child]--
			if remaining[child] == 0 {
				// Insert in declaration order so the queue stays stable.
				insertAt := len(ready)
				for position, existing := range ready {
					if index[child] < index[existing] {
						insertAt = position
						break
					}
				}
				ready = append(ready, "")
				copy(ready[insertAt+1:], ready[insertAt:])
				ready[insertAt] = child
			}
		}
	}
	if len(ordered) != len(d.Steps) {
		return nil, fmt.Errorf("the dependency graph has a cycle")
	}
	return ordered, nil
}

// MaxParallel is the effective concurrency.
func (d Definition) MaxParallel() int {
	if d.Limits.MaxParallel > 0 {
		return d.Limits.MaxParallel
	}
	return 1
}

// Step finds one step by id.
func (d Definition) Step(id string) (Step, bool) {
	for _, step := range d.Steps {
		if step.ID == id {
			return step, true
		}
	}
	return Step{}, false
}

// StatePath is where a run's state lives.
func StatePath(dir, runID string) string {
	return filepath.Join(dir, runID, "state.json")
}

// EventPath is where a run's events live.
func EventPath(dir, runID string) string {
	return filepath.Join(dir, runID, "events.jsonl")
}
