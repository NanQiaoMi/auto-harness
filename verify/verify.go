package verify

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/tools"
)

// Options configures a verifier.
type Options struct {
	// Config is the verification block. A nil or disabled block means
	// there is nothing to install.
	Config *config.VerificationConfig
	// Workdir is the project root the checks run in.
	Workdir string
	// Registry classifies tool calls as read-only or mutating.
	Registry *tools.Registry
	// Bus carries the lifecycle hooks and the verification reports.
	Bus *ext.Bus
	// Runner confines checks with the same sandbox as the bash tool.
	Runner tools.SandboxRunner
	// Logf receives non-fatal diagnostics. It may be nil.
	Logf func(format string, args ...any)
}

// Verifier watches a run for workspace changes and runs the project's
// checks at the configured boundaries.
type Verifier struct {
	cfg      config.VerificationConfig
	commands []config.VerificationCommand
	workdir  string
	registry *tools.Registry
	bus      *ext.Bus
	runner   tools.SandboxRunner
	logf     func(format string, args ...any)

	mu       sync.Mutex
	unsubs   []func()
	closed   bool
	checking bool

	// Per-run state. It resets on before_agent_start, which fires once
	// per Agent.Run; agent_start fires again for every settle
	// continuation, so it is not a run boundary.
	gen             int
	turnStartGen    int
	lastVerifiedGen int
	attempts        int
	lastPassed      bool
	lastFailed      bool
	finalWarned     bool
	lastReport      Report
}

// New validates the configuration and resolves the commands. It
// returns (nil, nil) when verification is disabled or when auto-detect
// finds no supported project: an unconfigured check must not inject
// prompt rules that promise work the harness will not do.
func New(opts Options) (*Verifier, error) {
	if opts.Config == nil || !opts.Config.IsEnabled() {
		return nil, nil
	}
	normalized := opts.Config.Normalize()
	if err := normalized.Validate(); err != nil {
		return nil, err
	}
	if opts.Bus == nil || opts.Registry == nil {
		return nil, fmt.Errorf("verify: bus and tool registry are required")
	}

	commands := normalized.Commands
	source := "configured"
	if len(commands) == 0 && normalized.AutoDetect {
		commands = Detect(opts.Workdir)
		source = "auto-detected"
		if len(commands) == 0 {
			if opts.Logf != nil {
				opts.Logf("verification: no supported project detected in %s; disabled", opts.Workdir)
			}
			return nil, nil
		}
	}
	if len(commands) == 0 {
		return nil, fmt.Errorf("verify: no commands configured")
	}

	v := &Verifier{
		cfg:      normalized,
		commands: commands,
		workdir:  opts.Workdir,
		registry: opts.Registry,
		bus:      opts.Bus,
		runner:   opts.Runner,
		logf:     opts.Logf,
	}
	if v.logf != nil {
		names := make([]string, 0, len(commands))
		for _, command := range commands {
			names = append(names, command.Name)
		}
		v.logf("verification: %d %s command(s) (%s), mode %s",
			len(commands), source, strings.Join(names, ", "), normalized.Mode)
	}
	return v, nil
}

// Install subscribes the verifier to the agent lifecycle. It is
// idempotent.
func (v *Verifier) Install() {
	if v == nil {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed || len(v.unsubs) > 0 {
		return
	}
	v.unsubs = append(v.unsubs,
		v.bus.On(ext.EventBeforeAgentStart, v.onBeforeAgentStart),
		v.bus.On(ext.EventToolExecutionEnd, v.onToolExecutionEnd),
		v.bus.On(ext.EventTurnStart, v.onTurnStart),
		v.bus.On(ext.EventTurnEnd, v.onTurnEnd),
		v.bus.On(ext.EventAgentBeforeSettle, v.onBeforeSettle),
	)
}

// Close removes the subscriptions. A run in progress keeps its final
// message; only future events stop reaching the verifier.
func (v *Verifier) Close() {
	if v == nil {
		return
	}
	v.mu.Lock()
	unsubs := v.unsubs
	v.unsubs = nil
	v.closed = true
	v.mu.Unlock()
	for _, unsubscribe := range unsubs {
		unsubscribe()
	}
}

// Commands returns the resolved checks, for reporting.
func (v *Verifier) Commands() []config.VerificationCommand {
	if v == nil {
		return nil
	}
	return append([]config.VerificationCommand(nil), v.commands...)
}

// onBeforeAgentStart resets the per-run counters. A subagent's run has
// its own workspace; v1 does not verify delegated work.
func (v *Verifier) onBeforeAgentStart(e *ext.Event) error {
	if ext.AgentID(e) != "" {
		return nil
	}
	v.mu.Lock()
	v.gen = 0
	v.turnStartGen = 0
	v.lastVerifiedGen = 0
	v.attempts = 0
	v.lastPassed = false
	v.lastFailed = false
	v.finalWarned = false
	v.lastReport = Report{}
	v.mu.Unlock()
	return nil
}

// onToolExecutionEnd records that the workspace may have changed. It is
// deliberately conservative: an unknown or failed mutating call still
// marks the workspace dirty, because a partial write is exactly when
// the checks are most valuable.
func (v *Verifier) onToolExecutionEnd(e *ext.Event) error {
	if ext.AgentID(e) != "" || e.ToolCall == nil {
		return nil
	}
	if tool, ok := v.registry.Get(e.ToolCall.Name); ok && tool.ReadOnly {
		return nil
	}
	v.mu.Lock()
	v.gen++
	v.mu.Unlock()
	return nil
}

func (v *Verifier) onTurnStart(e *ext.Event) error {
	if ext.AgentID(e) != "" {
		return nil
	}
	v.mu.Lock()
	v.turnStartGen = v.gen
	v.mu.Unlock()
	return nil
}

func (v *Verifier) onTurnEnd(e *ext.Event) error {
	if ext.AgentID(e) != "" || v.cfg.Mode != config.VerificationEachTurn {
		return nil
	}
	v.mu.Lock()
	mutated := v.gen != v.turnStartGen
	needed := mutated && v.gen != v.lastVerifiedGen
	v.mu.Unlock()
	if needed {
		v.check(e, "turn_end")
	}
	return nil
}

func (v *Verifier) onBeforeSettle(e *ext.Event) error {
	if ext.AgentID(e) != "" {
		return nil
	}
	v.mu.Lock()
	gen := v.gen
	lastVerified := v.lastVerifiedGen
	failed := v.lastFailed
	finalWarned := v.finalWarned
	report := v.lastReport
	v.mu.Unlock()

	// No workspace change in this run means there is nothing to verify.
	if gen == 0 {
		return nil
	}
	if gen == lastVerified {
		// The last check already covered this generation. If it failed
		// and the model changed nothing since, repeating the command
		// would only burn time: give the final warning once and let the
		// run end.
		if failed && !finalWarned && v.cfg.OnFailure == config.VerificationContinue {
			v.injectFinalWarning(e, report)
		}
		return nil
	}
	v.check(e, "settle")
	return nil
}

// check runs one round of checks and decides whether the failure goes
// back to the model.
func (v *Verifier) check(e *ext.Event, trigger string) {
	if v == nil || e == nil {
		return
	}
	ctx := e.Ctx
	if ctx == nil {
		ctx = context.Background()
	}

	v.mu.Lock()
	if v.checking {
		v.mu.Unlock()
		return
	}
	gen := v.gen
	if gen == v.lastVerifiedGen {
		v.mu.Unlock()
		return
	}
	v.checking = true
	attempt := v.attempts + 1
	v.mu.Unlock()
	defer func() {
		v.mu.Lock()
		v.checking = false
		v.mu.Unlock()
	}()

	started := time.Now()
	v.emit(Report{
		Phase:    PhaseStart,
		Trigger:  trigger,
		Attempt:  attempt,
		Commands: commandSummaries(v.commands),
	})
	if v.logf != nil {
		v.logf("verification: running %s", commandNames(v.commands))
	}

	results, passed := runCommands(ctx, v.commands, v.workdir, v.runner)
	report := Report{
		Phase:      PhaseEnd,
		Trigger:    trigger,
		Attempt:    attempt,
		Passed:     passed,
		Commands:   results,
		DurationMS: time.Since(started).Milliseconds(),
	}

	v.mu.Lock()
	v.lastVerifiedGen = gen
	v.lastPassed = passed
	v.lastFailed = !passed
	if passed {
		v.attempts = 0
		v.finalWarned = false
	} else {
		v.attempts++
	}
	attempts := v.attempts
	alreadyFinal := v.finalWarned
	v.mu.Unlock()

	feedback := false
	final := false
	if !passed && ctx.Err() == nil {
		switch {
		case v.cfg.OnFailure == config.VerificationReport:
			final = true
		case alreadyFinal:
			final = true
		case attempts <= v.cfg.MaxAttempts:
			feedback = true
		default:
			feedback = true
			final = true
			v.mu.Lock()
			v.finalWarned = true
			v.mu.Unlock()
		}
	}
	report.Final = final && !passed

	v.mu.Lock()
	v.lastReport = report
	v.mu.Unlock()
	v.emit(report)
	if v.logf != nil {
		if passed {
			v.logf("verification: passed in %dms", report.DurationMS)
		} else {
			v.logf("verification: failed (%s)", failingNames(report))
		}
	}

	if !feedback {
		return
	}
	text := failureBlock(report)
	if final {
		text = finalWarningBlock(report)
	}
	e.Messages = append(e.Messages, llm.Message{Role: llm.RoleUser, Content: text})
	e.Continue = true
}

func (v *Verifier) injectFinalWarning(e *ext.Event, report Report) {
	v.mu.Lock()
	if v.finalWarned {
		v.mu.Unlock()
		return
	}
	v.finalWarned = true
	v.mu.Unlock()

	// Report the stop explicitly. Without this event the last report would
	// still say final=false, and a consumer could not tell a run that ended
	// unverified from one that was still waiting for the model to retry.
	final := report
	final.Phase = PhaseFinal
	final.Trigger = "no_progress"
	final.Final = true
	final.Passed = false
	final.DurationMS = 0
	v.emit(final)
	if v.logf != nil {
		v.logf("verification: still failing (%s); final warning", failingNames(report))
	}

	e.Messages = append(e.Messages, llm.Message{Role: llm.RoleUser, Content: finalWarningBlock(report)})
	e.Continue = true
}

func (v *Verifier) emit(report Report) {
	if v.bus == nil {
		return
	}
	if err := v.bus.Emit(&ext.Event{
		Type: ext.EventVerification,
		Data: map[string]any{"verification": report},
	}); err != nil && v.logf != nil {
		v.logf("verification event: %v", err)
	}
}

func commandNames(commands []config.VerificationCommand) string {
	names := make([]string, 0, len(commands))
	for _, command := range commands {
		names = append(names, command.Name)
	}
	return strings.Join(names, ", ")
}

func failingNames(report Report) string {
	var names []string
	for _, result := range report.Commands {
		if !result.Passed {
			names = append(names, fmt.Sprintf("%s exit %d", result.Name, result.ExitCode))
		}
	}
	if len(names) == 0 {
		return "no command results"
	}
	return strings.Join(names, ", ")
}
