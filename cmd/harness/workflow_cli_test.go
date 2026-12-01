package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/workflow"
)

// stubRunner satisfies workflow.Runner for CLI tests.
type stubRunner struct{}

func (stubRunner) Agent(ctx context.Context, prompt string) (string, error) {
	return "agent: " + prompt, nil
}

func (stubRunner) Command(ctx context.Context, command string) (workflow.CommandResult, error) {
	return workflow.CommandResult{Output: "ok\n"}, nil
}

const cliDefinition = `{
  "schema_version": 1,
  "name": "cli-flow",
  "steps": [
    {"id": "first", "kind": "command", "command": "echo first"},
    {"id": "second", "kind": "agent", "prompt": "do it", "depends_on": ["first"]}
  ]
}`

func TestWorkflowValidateCommand(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "flow.json")
	if err := os.WriteFile(path, []byte(cliDefinition), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, err := runWorkflowCommand([]string{"validate", path}); err != nil || code != 0 {
		t.Fatalf("validate: %v %d", err, code)
	}
	broken := filepath.Join(dir, "broken.json")
	if err := os.WriteFile(broken, []byte(`{"schema_version":1,"name":"x","steps":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, err := runWorkflowCommand([]string{"validate", broken}); err == nil || code == 0 {
		t.Fatal("an empty definition must fail validation")
	}
}

func TestWorkflowTemplatesCommand(t *testing.T) {
	if code, err := runWorkflowCommand([]string{"templates"}); err != nil || code != 0 {
		t.Fatalf("templates: %v %d", err, code)
	}
	if code, err := runWorkflowCommand([]string{"templates", "plan-execute-verify"}); err != nil || code != 0 {
		t.Fatalf("template by name: %v %d", err, code)
	}
	if code, err := runWorkflowCommand([]string{"templates", "nope"}); err == nil || code == 0 {
		t.Fatal("an unknown template must fail")
	}
}

// seedRun writes one finished run into a state directory.
func seedRun(t *testing.T, dir string) string {
	t.Helper()
	definition, err := workflow.Parse([]byte(cliDefinition))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	engine, err := workflow.New(workflow.Options{
		Definition: definition,
		Runner:     stubRunner{},
		Dir:        dir,
		RunID:      "cli-run",
	})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if state, err := engine.Run(context.Background()); err != nil || state.Status != workflow.RunSucceeded {
		t.Fatalf("run: %v %+v", err, state)
	}
	return "cli-run"
}

func TestWorkflowListAndShow(t *testing.T) {
	dir := t.TempDir()
	id := seedRun(t, dir)
	if code, err := runWorkflowCommand([]string{"list", "-dir", dir}); err != nil || code != 0 {
		t.Fatalf("list: %v %d", err, code)
	}
	if code, err := runWorkflowCommand([]string{"show", "-dir", dir, id}); err != nil || code != 0 {
		t.Fatalf("show: %v %d", err, code)
	}
	if code, err := runWorkflowCommand([]string{"show", "-dir", dir, "missing"}); err == nil || code == 0 {
		t.Fatal("showing a missing run must fail")
	}
	// An empty directory is a normal state, not an error.
	if code, err := runWorkflowCommand([]string{"list", "-dir", t.TempDir()}); err != nil || code != 0 {
		t.Fatalf("empty list: %v %d", err, code)
	}
}

func TestParseWorkflowFlagsAllowsFlagsAfterPositional(t *testing.T) {
	flags, positional, err := parseWorkflowFlags("run", []string{"flow.json", "-dir", "/tmp/state", "-yes", "-max-parallel", "3"})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(positional) != 1 || positional[0] != "flow.json" {
		t.Fatalf("positional = %v", positional)
	}
	if flags.dir != "/tmp/state" || !flags.yes || flags.maxParallel != 3 {
		t.Fatalf("flags = %+v", flags)
	}

	// --flag=value works too.
	flags, _, err = parseWorkflowFlags("run", []string{"-dir=/tmp/x", "-run-id=r1", "--quiet"})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if flags.dir != "/tmp/x" || flags.runID != "r1" || !flags.quiet {
		t.Fatalf("flags = %+v", flags)
	}

	if _, _, err := parseWorkflowFlags("run", []string{"-dir"}); err == nil {
		t.Fatal("a flag without a value must fail")
	}
	if _, _, err := parseWorkflowFlags("run", []string{"-max-parallel", "many"}); err == nil {
		t.Fatal("a non-numeric max-parallel must fail")
	}
	if _, _, err := parseWorkflowFlags("run", []string{"-frobnicate"}); err == nil {
		t.Fatal("an unknown option must fail")
	}
}

func TestWorkflowRunRejectsBadUsage(t *testing.T) {
	if code, err := runWorkflowCommand([]string{"run"}); err == nil || code == 0 {
		t.Fatal("run without a file must fail")
	}
	if code, err := runWorkflowCommand([]string{"frobnicate"}); err == nil || code == 0 {
		t.Fatal("an unknown command must fail")
	}
	if code, err := runWorkflowCommand([]string{"resume"}); err == nil || code == 0 {
		t.Fatal("resume without an id must fail")
	}
}

// TestWorkflowShowPrintsJSON checks the machine-readable form stays valid.
func TestWorkflowShowPrintsJSON(t *testing.T) {
	dir := t.TempDir()
	seedRun(t, dir)
	state, err := workflow.LoadState(dir, "cli-run")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	encoded, err := json.Marshal(state)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(encoded), `"status":"succeeded"`) {
		t.Fatalf("state = %s", encoded)
	}
}
