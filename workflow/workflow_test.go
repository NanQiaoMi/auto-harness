package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeRunner records calls and returns scripted results.
type fakeRunner struct {
	mu       sync.Mutex
	prompts  []string
	commands []string
	// agentFn and commandFn decide the result; nil means success.
	agentFn   func(prompt string, call int) (string, error)
	commandFn func(command string, call int) (CommandResult, error)
	// block makes an agent call wait for ctx, for timeout and cancel tests.
	block bool
}

func (f *fakeRunner) Agent(ctx context.Context, prompt string) (string, error) {
	f.mu.Lock()
	f.prompts = append(f.prompts, prompt)
	call := len(f.prompts)
	block := f.block
	fn := f.agentFn
	f.mu.Unlock()
	if block {
		<-ctx.Done()
		return "", ctx.Err()
	}
	if fn != nil {
		return fn(prompt, call)
	}
	return "ok: " + firstLine(prompt), nil
}

func (f *fakeRunner) Command(ctx context.Context, command string) (CommandResult, error) {
	f.mu.Lock()
	f.commands = append(f.commands, command)
	call := len(f.commands)
	fn := f.commandFn
	f.mu.Unlock()
	if fn != nil {
		return fn(command, call)
	}
	return CommandResult{Output: "passed"}, nil
}

func (f *fakeRunner) snapshot() ([]string, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.prompts...), append([]string(nil), f.commands...)
}

// fakeApprover answers approval steps.
type fakeApprover struct {
	allow bool
	err   error
	asked int
}

func (f *fakeApprover) Approve(ctx context.Context, step Step, message string) (bool, error) {
	f.asked++
	return f.allow, f.err
}

// definition builds a three-step chain: plan → implement → verify.
func definition(t *testing.T) Definition {
	t.Helper()
	value, err := Parse([]byte(`{
	  "schema_version": 1,
	  "name": "test-flow",
	  "steps": [
	    {"id": "plan", "kind": "agent", "prompt": "plan it"},
	    {"id": "implement", "kind": "agent", "prompt": "do it", "depends_on": ["plan"]},
	    {"id": "verify", "kind": "command", "command": "go test ./...", "depends_on": ["implement"]}
	  ]
	}`))
	if err != nil {
		t.Fatalf("definition: %v", err)
	}
	return value
}

func TestValidateRejectsBrokenDefinitions(t *testing.T) {
	base := func() map[string]any {
		return map[string]any{
			"schema_version": 1,
			"name":           "flow",
			"steps": []any{
				map[string]any{"id": "a", "kind": "agent", "prompt": "x"},
			},
		}
	}
	cases := map[string]func(map[string]any){
		"schema":   func(m map[string]any) { m["schema_version"] = 2 },
		"name":     func(m map[string]any) { m["name"] = "Bad Name" },
		"no steps": func(m map[string]any) { m["steps"] = []any{} },
		"dup id": func(m map[string]any) {
			m["steps"] = []any{map[string]any{"id": "a", "kind": "agent", "prompt": "x"}, map[string]any{"id": "a", "kind": "agent", "prompt": "y"}}
		},
		"bad kind":        func(m map[string]any) { m["steps"] = []any{map[string]any{"id": "a", "kind": "shell", "command": "x"}} },
		"missing prompt":  func(m map[string]any) { m["steps"] = []any{map[string]any{"id": "a", "kind": "agent"}} },
		"missing command": func(m map[string]any) { m["steps"] = []any{map[string]any{"id": "a", "kind": "command"}} },
		"unknown dep": func(m map[string]any) {
			m["steps"] = []any{map[string]any{"id": "a", "kind": "agent", "prompt": "x", "depends_on": []any{"ghost"}}}
		},
		"self dep": func(m map[string]any) {
			m["steps"] = []any{map[string]any{"id": "a", "kind": "agent", "prompt": "x", "depends_on": []any{"a"}}}
		},
		"cycle": func(m map[string]any) {
			m["steps"] = []any{
				map[string]any{"id": "a", "kind": "agent", "prompt": "x", "depends_on": []any{"b"}},
				map[string]any{"id": "b", "kind": "agent", "prompt": "y", "depends_on": []any{"a"}},
			}
		},
		"retries": func(m map[string]any) {
			m["steps"] = []any{map[string]any{"id": "a", "kind": "agent", "prompt": "x", "retries": 99}}
		},
		"parallel": func(m map[string]any) { m["limits"] = map[string]any{"max_parallel": 99} },
		"unknown field": func(m map[string]any) {
			m["steps"] = []any{map[string]any{"id": "a", "kind": "agent", "prompt": "x", "skip": true}}
		},
	}
	for name, mutate := range cases {
		payload := base()
		mutate(payload)
		encoded, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Parse(encoded); err == nil {
			t.Fatalf("%s: expected an error", name)
		}
	}
}

func TestOrderIsTopologicalAndStable(t *testing.T) {
	value, err := Parse([]byte(`{
	  "schema_version": 1,
	  "name": "diamond",
	  "steps": [
	    {"id": "last", "kind": "agent", "prompt": "x", "depends_on": ["left", "right"]},
	    {"id": "left", "kind": "agent", "prompt": "x", "depends_on": ["first"]},
	    {"id": "first", "kind": "agent", "prompt": "x"},
	    {"id": "right", "kind": "agent", "prompt": "x", "depends_on": ["first"]}
	  ]
	}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	ordered, err := value.Order()
	if err != nil {
		t.Fatalf("order: %v", err)
	}
	var ids []string
	for _, step := range ordered {
		ids = append(ids, step.ID)
	}
	if ids[0] != "first" || ids[len(ids)-1] != "last" {
		t.Fatalf("order = %v", ids)
	}
	again, _ := value.Order()
	if len(again) != len(ordered) || again[1].ID != ordered[1].ID {
		t.Fatalf("order is not stable: %v vs %v", ids, again)
	}
}

func TestRunExecutesInDependencyOrder(t *testing.T) {
	runner := &fakeRunner{}
	dir := t.TempDir()
	engine, err := New(Options{Definition: definition(t), Runner: runner, Dir: dir, RunID: "run-1"})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	state, err := engine.Run(context.Background())
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if state.Status != RunSucceeded {
		t.Fatalf("state = %+v", state)
	}
	prompts, commands := runner.snapshot()
	if len(prompts) != 2 || !strings.Contains(prompts[0], "plan it") || !strings.Contains(prompts[1], "do it") {
		t.Fatalf("prompts = %v", prompts)
	}
	if len(commands) != 1 || commands[0] != "go test ./..." {
		t.Fatalf("commands = %v", commands)
	}
	for _, step := range state.Steps {
		if step.Status != StatusSucceeded {
			t.Fatalf("step %s = %s", step.ID, step.Status)
		}
	}
	if state.Output("plan") == "" {
		t.Fatal("the plan output should be recorded")
	}

	// The state and events are on disk.
	data, err := os.ReadFile(StatePath(dir, "run-1"))
	if err != nil {
		t.Fatalf("state file: %v", err)
	}
	if !strings.Contains(string(data), `"status": "succeeded"`) {
		t.Fatalf("state file = %s", data)
	}
	info, err := os.Stat(StatePath(dir, "run-1"))
	if err != nil {
		t.Fatal(err)
	}
	// Windows has no POSIX mode: Go reports 0666 whatever was asked for, so the
	// bits are checked only where they exist (docs/security.md §7).
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("state mode = %o", info.Mode().Perm())
	}
	events, err := os.ReadFile(EventPath(dir, "run-1"))
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	text := string(events)
	for _, want := range []string{`"type":"run_started"`, `"type":"step_finished"`, `"type":"run_finished"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("events lack %s:\n%s", want, text)
		}
	}
}

func TestFailedStepSkipsDependents(t *testing.T) {
	runner := &fakeRunner{commandFn: func(command string, call int) (CommandResult, error) {
		return CommandResult{Output: "boom", ExitCode: 2}, nil
	}}
	engine, err := New(Options{Definition: definition(t), Runner: runner, Dir: t.TempDir(), RunID: "run"})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	state, err := engine.Run(context.Background())
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if state.Status != RunFailed {
		t.Fatalf("status = %s", state.Status)
	}
	verify, _ := state.Step("verify")
	if verify.Status != StatusFailed || !strings.Contains(verify.Error, "exited 2") {
		t.Fatalf("verify = %+v", verify)
	}
}

func TestSkippedDependencySkipsDependents(t *testing.T) {
	value, err := Parse([]byte(`{
	  "schema_version": 1,
	  "name": "cascade",
	  "steps": [
	    {"id": "first", "kind": "command", "command": "exit 1"},
	    {"id": "second", "kind": "agent", "prompt": "x", "depends_on": ["first"]},
	    {"id": "third", "kind": "agent", "prompt": "y", "depends_on": ["second"]}
	  ]
	}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	runner := &fakeRunner{commandFn: func(command string, call int) (CommandResult, error) {
		return CommandResult{ExitCode: 1}, nil
	}}
	engine, err := New(Options{Definition: value, Runner: runner, Dir: t.TempDir(), RunID: "run"})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	state, _ := engine.Run(context.Background())
	second, _ := state.Step("second")
	third, _ := state.Step("third")
	if second.Status != StatusSkipped || third.Status != StatusSkipped {
		t.Fatalf("second = %s third = %s", second.Status, third.Status)
	}
	if prompts, _ := runner.snapshot(); len(prompts) != 0 {
		t.Fatalf("a skipped step must not run: %v", prompts)
	}
}

func TestContinueOnErrorKeepsTheRun(t *testing.T) {
	value, err := Parse([]byte(`{
	  "schema_version": 1,
	  "name": "tolerant",
	  "steps": [
	    {"id": "check", "kind": "command", "command": "false", "continue_on_error": true},
	    {"id": "after", "kind": "agent", "prompt": "x", "depends_on": ["check"]}
	  ]
	}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	runner := &fakeRunner{commandFn: func(string, int) (CommandResult, error) {
		return CommandResult{ExitCode: 1}, nil
	}}
	engine, err := New(Options{Definition: value, Runner: runner, Dir: t.TempDir(), RunID: "run"})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	state, _ := engine.Run(context.Background())
	if state.Status != RunSucceeded {
		t.Fatalf("status = %s", state.Status)
	}
	after, _ := state.Step("after")
	if after.Status != StatusSkipped {
		t.Fatalf("after = %s", after.Status)
	}
}

func TestRetriesUntilSuccess(t *testing.T) {
	value, err := Parse([]byte(`{
	  "schema_version": 1,
	  "name": "retry",
	  "steps": [{"id": "flaky", "kind": "command", "command": "build", "retries": 2}]
	}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	runner := &fakeRunner{commandFn: func(command string, call int) (CommandResult, error) {
		if call < 3 {
			return CommandResult{ExitCode: 1}, nil
		}
		return CommandResult{Output: "green"}, nil
	}}
	engine, err := New(Options{Definition: value, Runner: runner, Dir: t.TempDir(), RunID: "run"})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	state, _ := engine.Run(context.Background())
	if state.Status != RunSucceeded {
		t.Fatalf("status = %s", state.Status)
	}
	flaky, _ := state.Step("flaky")
	if flaky.Attempts != 3 {
		t.Fatalf("attempts = %d", flaky.Attempts)
	}
}

func TestStepTimeout(t *testing.T) {
	value, err := Parse([]byte(`{
	  "schema_version": 1,
	  "name": "slow",
	  "steps": [{"id": "wait", "kind": "agent", "prompt": "x", "timeout_seconds": 1}]
	}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	runner := &fakeRunner{block: true}
	engine, err := New(Options{Definition: value, Runner: runner, Dir: t.TempDir(), RunID: "run"})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	started := time.Now()
	state, _ := engine.Run(context.Background())
	if state.Status != RunFailed {
		t.Fatalf("status = %s", state.Status)
	}
	if time.Since(started) > 5*time.Second {
		t.Fatal("the step timeout did not fire")
	}
	wait, _ := state.Step("wait")
	if !strings.Contains(wait.Error, "deadline") {
		t.Fatalf("error = %q", wait.Error)
	}
}

func TestApprovalGate(t *testing.T) {
	value, err := Parse([]byte(`{
	  "schema_version": 1,
	  "name": "gate",
	  "steps": [
	    {"id": "check", "kind": "command", "command": "true"},
	    {"id": "ship", "kind": "approval", "depends_on": ["check"], "message": "Ship?"}
	  ]
	}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	denied := &fakeApprover{allow: false}
	engine, err := New(Options{Definition: value, Runner: &fakeRunner{}, Approvals: denied, Dir: t.TempDir(), RunID: "deny"})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	state, _ := engine.Run(context.Background())
	if state.Status != RunFailed {
		t.Fatalf("status = %s", state.Status)
	}
	if denied.asked != 1 {
		t.Fatalf("asked = %d", denied.asked)
	}

	allowed := &fakeApprover{allow: true}
	engine, err = New(Options{Definition: value, Runner: &fakeRunner{}, Approvals: allowed, Dir: t.TempDir(), RunID: "allow"})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	state, _ = engine.Run(context.Background())
	if state.Status != RunSucceeded {
		t.Fatalf("status = %s", state.Status)
	}

	// No approver at all is a failure, not a silent pass.
	engine, err = New(Options{Definition: value, Runner: &fakeRunner{}, Dir: t.TempDir(), RunID: "none"})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	state, _ = engine.Run(context.Background())
	ship, _ := state.Step("ship")
	if ship.Status != StatusFailed || !strings.Contains(ship.Error, "approver") {
		t.Fatalf("ship = %+v", ship)
	}
}

// TestResumeReRunsOnlyWhatFailed is the persistence promise: a run that died
// after step two does not repeat step one.
func TestResumeReRunsOnlyWhatFailed(t *testing.T) {
	dir := t.TempDir()
	// The first run gets a plan, then fails while implementing: the resume
	// must keep the plan and redo everything after it.
	runner := &fakeRunner{agentFn: func(prompt string, call int) (string, error) {
		if strings.Contains(prompt, "do it") {
			return "", errors.New("model unavailable")
		}
		return "planned", nil
	}}
	engine, err := New(Options{Definition: definition(t), Runner: runner, Dir: dir, RunID: "run"})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if state, _ := engine.Run(context.Background()); state.Status != RunFailed {
		t.Fatalf("status = %s", state.Status)
	}

	// Second attempt with a fixed environment.
	fixed := &fakeRunner{}
	resumed, err := New(Options{Definition: definition(t), Runner: fixed, Dir: dir, RunID: "run"})
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	state, err := resumed.Run(context.Background())
	if err != nil {
		t.Fatalf("resume run: %v", err)
	}
	if state.Status != RunSucceeded {
		t.Fatalf("status = %s error = %s", state.Status, state.Error)
	}
	prompts, commands := fixed.snapshot()
	// plan succeeded before, so only implement runs again.
	if len(prompts) != 1 || !strings.Contains(prompts[0], "do it") {
		t.Fatalf("prompts = %v", prompts)
	}
	if len(commands) != 1 {
		t.Fatalf("commands = %v", commands)
	}
	plan, _ := state.Step("plan")
	if plan.Attempts != 1 {
		t.Fatalf("the succeeded step ran again: %+v", plan)
	}
}

func TestCancelStopsTheRun(t *testing.T) {
	value, err := Parse([]byte(`{
	  "schema_version": 1,
	  "name": "cancel",
	  "steps": [{"id": "wait", "kind": "agent", "prompt": "x", "timeout_seconds": 30}]
	}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	engine, err := New(Options{Definition: value, Runner: &fakeRunner{block: true}, Dir: t.TempDir(), RunID: "run"})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	done := make(chan struct{})
	go func() {
		time.Sleep(50 * time.Millisecond)
		engine.Cancel("user asked")
		close(done)
	}()
	started := time.Now()
	state, _ := engine.Run(context.Background())
	<-done
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("cancel took %s: the run context was not cancelled", elapsed)
	}
	if state.Status != RunCancelled {
		t.Fatalf("status = %s", state.Status)
	}
	if state.Error != "user asked" {
		t.Fatalf("error = %q", state.Error)
	}
}

func TestConcurrencyLimit(t *testing.T) {
	value, err := Parse([]byte(`{
	  "schema_version": 1,
	  "name": "parallel",
	  "steps": [
	    {"id": "a", "kind": "command", "command": "a"},
	    {"id": "b", "kind": "command", "command": "b"},
	    {"id": "c", "kind": "command", "command": "c"}
	  ],
	  "limits": {"max_parallel": 2}
	}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	var mu sync.Mutex
	active, peak := 0, 0
	runner := &fakeRunner{commandFn: func(command string, call int) (CommandResult, error) {
		mu.Lock()
		active++
		if active > peak {
			peak = active
		}
		mu.Unlock()
		time.Sleep(30 * time.Millisecond)
		mu.Lock()
		active--
		mu.Unlock()
		return CommandResult{}, nil
	}}
	engine, err := New(Options{Definition: value, Runner: runner, Dir: t.TempDir(), RunID: "run"})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	state, _ := engine.Run(context.Background())
	if state.Status != RunSucceeded {
		t.Fatalf("status = %s", state.Status)
	}
	mu.Lock()
	defer mu.Unlock()
	if peak > 2 {
		t.Fatalf("peak concurrency = %d", peak)
	}
	if peak < 2 {
		t.Fatalf("the limit was not used: peak = %d", peak)
	}
}

func TestRunsAndLoadState(t *testing.T) {
	dir := t.TempDir()
	engine, err := New(Options{Definition: definition(t), Runner: &fakeRunner{}, Dir: dir, RunID: "run-a"})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if _, err := engine.Run(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	ids, err := Runs(dir)
	if err != nil {
		t.Fatalf("runs: %v", err)
	}
	if len(ids) != 1 || ids[0] != "run-a" {
		t.Fatalf("ids = %v", ids)
	}
	state, err := LoadState(dir, "run-a")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if state.Status != RunSucceeded || len(state.Steps) != 3 {
		t.Fatalf("state = %+v", state)
	}
	if _, err := LoadState(dir, "missing"); err != nil {
		t.Fatalf("a missing run should not be an error: %v", err)
	}
}

func TestNewValidatesInputs(t *testing.T) {
	if _, err := New(Options{Definition: Definition{}}); err == nil {
		t.Fatal("an invalid definition must be rejected")
	}
	if _, err := New(Options{Definition: definition(t), Dir: ""}); err == nil {
		t.Fatal("a state directory is required")
	}
	engine, err := New(Options{Definition: definition(t), Dir: t.TempDir()})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if !strings.HasPrefix(engine.RunID(), "wf-") {
		t.Fatalf("generated id = %q", engine.RunID())
	}
	if _, err := engine.Run(context.Background()); err == nil {
		t.Fatal("a run without a runner must fail")
	}
}

func TestTemplatesAreValid(t *testing.T) {
	templates := Templates()
	if len(templates) < 3 {
		t.Fatalf("templates = %d", len(templates))
	}
	for _, template := range templates {
		if err := template.Validate(); err != nil {
			t.Fatalf("%s: %v", template.Name, err)
		}
		if _, ok := Template(template.Name); !ok {
			t.Fatalf("%s not found by name", template.Name)
		}
	}
	if _, ok := Template("missing"); ok {
		t.Fatal("an unknown template must not resolve")
	}
}

func TestDefinitionTravelsWithTheRun(t *testing.T) {
	dir := t.TempDir()
	engine, err := New(Options{Definition: definition(t), Runner: &fakeRunner{}, Dir: dir, RunID: "run"})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if _, err := engine.Run(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	loaded, err := LoadDefinition(dir, "run")
	if err != nil {
		t.Fatalf("load definition: %v", err)
	}
	if loaded.Name != "test-flow" || len(loaded.Steps) != 3 {
		t.Fatalf("definition = %+v", loaded)
	}
	if _, err := LoadDefinition(dir, "missing"); err == nil {
		t.Fatal("a missing definition must be an error")
	}
}

// roleRunner implements both Runner and ProfileRunner, recording the profile
// each step ran as.
type roleRunner struct {
	fakeRunner
	profiles []string
	mu       sync.Mutex
}

func (r *roleRunner) AgentWithProfile(ctx context.Context, prompt, profile string) (string, error) {
	r.mu.Lock()
	r.profiles = append(r.profiles, profile)
	r.mu.Unlock()
	return r.Agent(ctx, prompt)
}

// TestStepsCanRunAsDifferentProfiles is the maker-checker shape: two agent
// steps, two roles, one workflow.
func TestStepsCanRunAsDifferentProfiles(t *testing.T) {
	value, err := Parse([]byte(`{
	  "schema_version": 1,
	  "name": "maker-checker",
	  "steps": [
	    {"id": "make", "kind": "agent", "prompt": "write it", "profile": "maker"},
	    {"id": "check", "kind": "agent", "prompt": "review it", "profile": "checker", "depends_on": ["make"]}
	  ]
	}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	runner := &roleRunner{}
	engine, err := New(Options{Definition: value, Runner: runner, Dir: t.TempDir(), RunID: "run"})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	state, err := engine.Run(context.Background())
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if state.Status != RunSucceeded {
		t.Fatalf("state = %+v", state)
	}
	if strings.Join(runner.profiles, ",") != "maker,checker" {
		t.Fatalf("profiles = %v", runner.profiles)
	}
}

// TestProfileStepNeedsASwitcher keeps a role from silently degrading to the
// default agent.
func TestProfileStepNeedsASwitcher(t *testing.T) {
	value, err := Parse([]byte(`{
	  "schema_version": 1,
	  "name": "role-without-runner",
	  "steps": [{"id": "make", "kind": "agent", "prompt": "x", "profile": "maker"}]
	}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	engine, err := New(Options{Definition: value, Runner: &fakeRunner{}, Dir: t.TempDir(), RunID: "run"})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	state, _ := engine.Run(context.Background())
	make, _ := state.Step("make")
	if make.Status != StatusFailed || !strings.Contains(make.Error, "cannot run a step as profile") {
		t.Fatalf("make = %+v", make)
	}
}

func TestProfileNameIsValidated(t *testing.T) {
	_, err := Parse([]byte(`{
	  "schema_version": 1,
	  "name": "bad-profile",
	  "steps": [{"id": "a", "kind": "agent", "prompt": "x", "profile": "not a name!"}]
	}`))
	if err == nil {
		t.Fatal("an invalid profile name must be rejected")
	}
}
