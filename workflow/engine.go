package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// CommandResult is the outcome of a command step.
type CommandResult struct {
	Output   string
	ExitCode int
}

// Runner carries out the two kinds of work a workflow needs.
type Runner interface {
	// Agent runs one prompt and returns the final text.
	Agent(ctx context.Context, prompt string) (string, error)
	// Command runs one shell command. A non-zero exit is a normal result;
	// the engine turns it into a failed step.
	Command(ctx context.Context, command string) (CommandResult, error)
}

// ProfileRunner is a runner that can run one step as a different agent
// profile.
//
// A workflow whose steps name roles needs this: a checker step running as the
// maker would not be a second opinion. A runner that does not implement it
// cannot honour a step's profile, and the engine says so instead of quietly
// running the step as the default agent.
type ProfileRunner interface {
	AgentWithProfile(ctx context.Context, prompt, profile string) (string, error)
}

// Approver answers an approval step.
type Approver interface {
	Approve(ctx context.Context, step Step, message string) (bool, error)
}

// Event is one thing that happened.
type Event struct {
	At     string `json:"at"`
	RunID  string `json:"run_id"`
	Type   string `json:"type"`
	Step   string `json:"step,omitempty"`
	Status string `json:"status,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// StepState is the persisted state of one step.
type StepState struct {
	ID         string `json:"id"`
	Status     string `json:"status"`
	Attempts   int    `json:"attempts"`
	Output     string `json:"output,omitempty"`
	Error      string `json:"error,omitempty"`
	StartedAt  string `json:"started_at,omitempty"`
	FinishedAt string `json:"finished_at,omitempty"`
}

// RunState is the persisted state of one run.
type RunState struct {
	SchemaVersion int         `json:"schema_version"`
	RunID         string      `json:"run_id"`
	Workflow      string      `json:"workflow"`
	Status        string      `json:"status"`
	StartedAt     string      `json:"started_at,omitempty"`
	FinishedAt    string      `json:"finished_at,omitempty"`
	Error         string      `json:"error,omitempty"`
	Steps         []StepState `json:"steps"`
}

// Step returns one step's state.
func (s *RunState) Step(id string) (StepState, bool) {
	for _, step := range s.Steps {
		if step.ID == id {
			return step, true
		}
	}
	return StepState{}, false
}

// Finished reports whether the run reached a terminal status.
func (s *RunState) Finished() bool {
	switch s.Status {
	case RunSucceeded, RunFailed, RunCancelled:
		return true
	}
	return false
}

// Output returns one step's output.
func (s *RunState) Output(id string) string {
	if step, ok := s.Step(id); ok {
		return step.Output
	}
	return ""
}

// Options configures one engine.
type Options struct {
	Definition Definition
	Runner     Runner
	Approvals  Approver
	// Dir is the state root; each run lives in Dir/<run_id>.
	Dir string
	// RunID identifies the run. Empty generates one.
	RunID string
	// Now is injectable for tests.
	Now func() time.Time
	// OnEvent observes events as they happen (the HTTP/CLI layer).
	OnEvent func(Event)
}

// Engine executes a definition with persistence.
type Engine struct {
	opts Options

	mu        sync.Mutex
	state     *RunState
	cancel    context.CancelFunc
	cancelled bool
	// cancelledReason is reported in the final state.
	cancelledReason string
}

// New builds an engine. An existing state file for RunID is loaded and the
// steps that were running are reset to pending, which is what makes Resume
// work.
func New(opts Options) (*Engine, error) {
	if err := opts.Definition.Validate(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(opts.Dir) == "" {
		return nil, fmt.Errorf("workflow: a state directory is required")
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if strings.TrimSpace(opts.RunID) == "" {
		opts.RunID = "wf-" + opts.Now().UTC().Format("20060102T150405") + "-" + shortID()
	}
	engine := &Engine{opts: opts}
	state, err := loadState(opts.Dir, opts.RunID)
	if err != nil {
		return nil, err
	}
	if state == nil {
		state = &RunState{
			SchemaVersion: SchemaVersion,
			RunID:         opts.RunID,
			Workflow:      opts.Definition.Name,
			Status:        RunPending,
		}
		for _, step := range opts.Definition.Steps {
			state.Steps = append(state.Steps, StepState{ID: step.ID, Status: StatusPending})
		}
	} else {
		// Resuming re-runs everything that did not succeed. A step that
		// was running when the process died has an unknown outcome, a
		// failed step deserves another attempt with the same inputs, and
		// a skipped step was skipped because a dependency had failed.
		// Succeeded steps are never re-run: they are the checkpoint.
		for index := range state.Steps {
			if state.Steps[index].Status == StatusSucceeded {
				continue
			}
			state.Steps[index].Status = StatusPending
			state.Steps[index].Error = ""
			state.Steps[index].FinishedAt = ""
		}
		if state.Status != RunSucceeded {
			state.Status = RunPending
		}
	}
	// The definition travels with the run: a resume must not depend on the
	// file (or the version of it) that started the run.
	if err := SaveDefinition(opts.Dir, opts.RunID, opts.Definition); err != nil {
		return nil, err
	}
	engine.state = state
	return engine, nil
}

// RunID is the run's identifier.
func (e *Engine) RunID() string { return e.opts.RunID }

// State returns a copy of the current state.
func (e *Engine) State() *RunState {
	e.mu.Lock()
	defer e.mu.Unlock()
	copied := *e.state
	copied.Steps = append([]StepState(nil), e.state.Steps...)
	return &copied
}

// Cancel stops the run. Running steps observe the cancelled context.
func (e *Engine) Cancel(reason string) {
	e.mu.Lock()
	if e.cancel != nil {
		e.cancel()
	}
	e.cancelled = true
	if reason != "" {
		e.cancelledReason = reason
	}
	e.mu.Unlock()
}

// Run executes every step that is not terminal yet.
func (e *Engine) Run(ctx context.Context) (*RunState, error) {
	if e.opts.Runner == nil {
		return nil, fmt.Errorf("workflow: no runner")
	}
	// The run always gets its own cancellable context: Cancel must work
	// even when the definition sets no overall timeout.
	var runCtx context.Context
	var cancel context.CancelFunc
	if e.opts.Definition.Limits.TimeoutSeconds > 0 {
		runCtx, cancel = context.WithTimeout(ctx, time.Duration(e.opts.Definition.Limits.TimeoutSeconds)*time.Second)
	} else {
		runCtx, cancel = context.WithCancel(ctx)
	}
	e.mu.Lock()
	e.cancel = cancel
	started := e.state.StartedAt == ""
	if started {
		e.state.StartedAt = e.opts.Now().UTC().Format(time.RFC3339)
	}
	e.state.Status = RunRunning
	e.mu.Unlock()
	defer cancel()
	e.persist()
	if started {
		e.emit(Event{Type: "run_started", Detail: e.opts.Definition.Name})
	} else {
		e.emit(Event{Type: "run_resumed", Detail: e.opts.Definition.Name})
	}

	for {
		if err := runCtx.Err(); err != nil {
			break
		}
		e.skipBlocked()
		ready := e.readySteps()
		if len(ready) == 0 {
			break
		}
		e.runBatch(runCtx, ready)
	}

	return e.finish(runCtx)
}

// runBatch runs one set of ready steps, at most MaxParallel at a time.
func (e *Engine) runBatch(ctx context.Context, steps []Step) {
	limit := e.opts.Definition.MaxParallel()
	if limit > len(steps) {
		limit = len(steps)
	}
	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup
	for _, step := range steps {
		step := step
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			e.execute(ctx, step)
		}()
	}
	wg.Wait()
}

// execute runs one step with retries and its own timeout.
func (e *Engine) execute(ctx context.Context, step Step) {
	e.setStep(step.ID, func(state *StepState) {
		state.Status = StatusRunning
		state.StartedAt = e.opts.Now().UTC().Format(time.RFC3339)
	})
	e.persist()
	e.emit(Event{Type: "step_started", Step: step.ID, Status: StatusRunning})

	attempts := step.Retries + 1
	var lastErr error
	var output string
	for attempt := 1; attempt <= attempts; attempt++ {
		e.setStep(step.ID, func(state *StepState) { state.Attempts++ })
		stepCtx := ctx
		var cancel context.CancelFunc
		if step.TimeoutSeconds > 0 {
			stepCtx, cancel = context.WithTimeout(ctx, time.Duration(step.TimeoutSeconds)*time.Second)
		}
		output, lastErr = e.runOnce(stepCtx, step)
		if cancel != nil {
			cancel()
		}
		if lastErr == nil {
			break
		}
		if ctx.Err() != nil {
			// The run was cancelled: retrying a cancelled step would
			// ignore the user.
			break
		}
	}
	now := e.opts.Now().UTC().Format(time.RFC3339)
	if lastErr == nil {
		e.setStep(step.ID, func(state *StepState) {
			state.Status = StatusSucceeded
			state.Output = output
			state.Error = ""
			state.FinishedAt = now
		})
		e.persist()
		e.emit(Event{Type: "step_finished", Step: step.ID, Status: StatusSucceeded})
		return
	}
	e.setStep(step.ID, func(state *StepState) {
		state.Status = StatusFailed
		state.Error = lastErr.Error()
		state.FinishedAt = now
	})
	e.persist()
	e.emit(Event{Type: "step_finished", Step: step.ID, Status: StatusFailed, Detail: lastErr.Error()})
}

// runOnce performs one attempt of a step.
func (e *Engine) runOnce(ctx context.Context, step Step) (string, error) {
	switch step.Kind {
	case KindAgent:
		if profile := strings.TrimSpace(step.Profile); profile != "" {
			switcher, ok := e.opts.Runner.(ProfileRunner)
			if !ok {
				return "", fmt.Errorf("step %q: this runner cannot run a step as profile %q", step.ID, profile)
			}
			return switcher.AgentWithProfile(ctx, step.Prompt, profile)
		}
		return e.opts.Runner.Agent(ctx, step.Prompt)
	case KindCommand:
		result, err := e.opts.Runner.Command(ctx, step.Command)
		if err != nil {
			return result.Output, err
		}
		if result.ExitCode != 0 {
			return result.Output, fmt.Errorf("command exited %d: %s", result.ExitCode, firstLine(result.Output))
		}
		return result.Output, nil
	case KindApproval:
		if e.opts.Approvals == nil {
			return "", fmt.Errorf("no approver is configured; the gate cannot be answered")
		}
		message := strings.TrimSpace(step.Message)
		if message == "" {
			message = "Approve step " + step.ID + "?"
		}
		allowed, err := e.opts.Approvals.Approve(ctx, step, message)
		if err != nil {
			return "", fmt.Errorf("approval failed: %w", err)
		}
		if !allowed {
			return "", fmt.Errorf("step %q was not approved", step.ID)
		}
		return "approved", nil
	}
	return "", fmt.Errorf("step %q has unknown kind %q", step.ID, step.Kind)
}

// readySteps returns the pending steps whose dependencies all succeeded, in
// topological order.
func (e *Engine) readySteps() []Step {
	e.mu.Lock()
	defer e.mu.Unlock()
	var ready []Step
	for _, step := range e.opts.Definition.Steps {
		state, ok := e.state.Step(step.ID)
		if !ok || state.Status != StatusPending {
			continue
		}
		if e.dependenciesMet(step) {
			ready = append(ready, step)
		}
	}
	// Keep the definition's order: the map above is already ordered, and
	// stable scheduling makes events comparable across runs.
	sort.SliceStable(ready, func(i, j int) bool {
		return e.definitionIndex(ready[i].ID) < e.definitionIndex(ready[j].ID)
	})
	return ready
}

// dependenciesMet reports whether every dependency succeeded.
func (e *Engine) dependenciesMet(step Step) bool {
	for _, id := range step.DependsOn {
		state, ok := e.state.Step(id)
		if !ok || state.Status != StatusSucceeded {
			return false
		}
	}
	return true
}

// skipBlocked marks pending steps whose dependencies can no longer succeed.
func (e *Engine) skipBlocked() {
	for {
		changed := false
		e.mu.Lock()
		for index := range e.state.Steps {
			state := &e.state.Steps[index]
			if state.Status != StatusPending {
				continue
			}
			step, ok := e.opts.Definition.Step(state.ID)
			if !ok {
				continue
			}
			blocked := false
			for _, id := range step.DependsOn {
				dependency, ok := e.state.Step(id)
				if !ok {
					blocked = true
					break
				}
				if dependency.Status == StatusFailed || dependency.Status == StatusSkipped {
					blocked = true
					break
				}
			}
			if blocked {
				state.Status = StatusSkipped
				state.FinishedAt = e.opts.Now().UTC().Format(time.RFC3339)
				state.Error = "a dependency did not succeed"
				changed = true
			}
		}
		e.mu.Unlock()
		if changed {
			e.persist()
		} else {
			return
		}
	}
}

// finish computes the final state.
func (e *Engine) finish(ctx context.Context) (*RunState, error) {
	e.skipBlocked()
	e.mu.Lock()
	failed := ""
	for _, state := range e.state.Steps {
		if state.Status == StatusFailed {
			step, _ := e.opts.Definition.Step(state.ID)
			if !step.ContinueOnError {
				failed = state.ID
				break
			}
		}
	}
	e.state.FinishedAt = e.opts.Now().UTC().Format(time.RFC3339)
	switch {
	case e.cancelled:
		e.state.Status = RunCancelled
		e.state.Error = e.cancelledReason
	case failed != "":
		e.state.Status = RunFailed
		e.state.Error = "step " + failed + " failed"
	case ctx.Err() != nil:
		e.state.Status = RunCancelled
		e.state.Error = ctx.Err().Error()
	default:
		e.state.Status = RunSucceeded
	}
	for index := range e.state.Steps {
		state := &e.state.Steps[index]
		if state.Status == StatusPending || state.Status == StatusRunning {
			state.Status = StatusSkipped
			state.Error = "the run ended before this step ran"
			state.FinishedAt = e.state.FinishedAt
		}
	}
	final := *e.state
	final.Steps = append([]StepState(nil), e.state.Steps...)
	status := e.state.Status
	errorText := e.state.Error
	e.mu.Unlock()

	e.persist()
	e.emit(Event{Type: "run_finished", Status: status, Detail: errorText})
	return &final, nil
}

// setStep mutates one step's state.
func (e *Engine) setStep(id string, mutate func(*StepState)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if index := e.stepIndex(id); index >= 0 {
		mutate(&e.state.Steps[index])
	}
}

// stepIndex finds a step by id; the caller holds the lock.
func (e *Engine) stepIndex(id string) int {
	for index, state := range e.state.Steps {
		if state.ID == id {
			return index
		}
	}
	return -1
}

// definitionIndex is a step's declaration position.
func (e *Engine) definitionIndex(id string) int {
	for index, step := range e.opts.Definition.Steps {
		if step.ID == id {
			return index
		}
	}
	return len(e.opts.Definition.Steps)
}

// emit records one event and forwards it.
func (e *Engine) emit(event Event) {
	event.At = e.opts.Now().UTC().Format(time.RFC3339)
	event.RunID = e.opts.RunID
	if e.opts.OnEvent != nil {
		e.opts.OnEvent(event)
	}
	path := EventPath(e.opts.Dir, e.opts.RunID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer file.Close()
	encoded, err := json.Marshal(event)
	if err != nil {
		return
	}
	_, _ = file.Write(append(encoded, '\n'))
}

// persist writes the state atomically.
func (e *Engine) persist() {
	e.mu.Lock()
	encoded, err := json.MarshalIndent(e.state, "", "  ")
	dir := e.opts.Dir
	runID := e.opts.RunID
	e.mu.Unlock()
	if err != nil {
		return
	}
	path := StatePath(dir, runID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".state-*")
	if err != nil {
		return
	}
	name := temp.Name()
	defer os.Remove(name)
	if _, err := temp.Write(encoded); err != nil {
		temp.Close()
		return
	}
	if err := temp.Chmod(0o600); err != nil {
		temp.Close()
		return
	}
	if err := temp.Close(); err != nil {
		return
	}
	_ = os.Rename(name, path)
}

// loadState reads a run's state, or nil when it does not exist.
func loadState(dir, runID string) (*RunState, error) {
	data, err := os.ReadFile(StatePath(dir, runID))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("workflow: %w", err)
	}
	var state RunState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, fmt.Errorf("workflow: %s: %w", StatePath(dir, runID), err)
	}
	if state.SchemaVersion != SchemaVersion {
		return nil, fmt.Errorf("workflow: state schema %d is not supported", state.SchemaVersion)
	}
	return &state, nil
}

// LoadState reads one run's persisted state.
func LoadState(dir, runID string) (*RunState, error) {
	return loadState(dir, runID)
}

// Runs lists the run ids under a state root, newest first.
func Runs(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var ids []string
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		if _, err := os.Stat(StatePath(dir, entry.Name())); err != nil {
			continue
		}
		ids = append(ids, entry.Name())
	}
	sort.Sort(sort.Reverse(sort.StringSlice(ids)))
	return ids, nil
}

// firstLine trims a command's output to one line.
func firstLine(text string) string {
	line := text
	if index := strings.IndexByte(line, '\n'); index >= 0 {
		line = line[:index]
	}
	line = strings.TrimSpace(line)
	if len(line) > 200 {
		line = line[:200]
	}
	if line == "" {
		return "(no output)"
	}
	return line
}

// shortID is a short random suffix for generated run ids.
func shortID() string {
	const alphabet = "0123456789abcdef"
	now := time.Now().UnixNano()
	out := make([]byte, 6)
	for index := range out {
		out[index] = alphabet[(now>>(uint(index)*4))&0xf]
	}
	return string(out)
}

// DefinitionPath is where a run keeps its definition copy.
func DefinitionPath(dir, runID string) string {
	return filepath.Join(dir, runID, "definition.json")
}

// SaveDefinition stores the definition beside the state so a run can be
// resumed without the file that started it.
func SaveDefinition(dir, runID string, definition Definition) error {
	encoded, err := json.MarshalIndent(definition, "", "  ")
	if err != nil {
		return err
	}
	path := DefinitionPath(dir, runID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".definition-*")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer os.Remove(name)
	if _, err := temp.Write(encoded); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Chmod(0o600); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// LoadDefinition reads a run's stored definition.
func LoadDefinition(dir, runID string) (Definition, error) {
	data, err := os.ReadFile(DefinitionPath(dir, runID))
	if err != nil {
		return Definition{}, fmt.Errorf("workflow: %w", err)
	}
	return Parse(data)
}
