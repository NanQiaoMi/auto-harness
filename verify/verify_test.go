package verify

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/tools"
)

type reportLog struct {
	mu      sync.Mutex
	reports []Report
}

func (l *reportLog) handler(e *ext.Event) error {
	if e.Data == nil {
		return nil
	}
	switch report := e.Data["verification"].(type) {
	case Report:
		l.mu.Lock()
		l.reports = append(l.reports, report)
		l.mu.Unlock()
	case *Report:
		if report != nil {
			l.mu.Lock()
			l.reports = append(l.reports, *report)
			l.mu.Unlock()
		}
	}
	return nil
}

func (l *reportLog) snapshot() []Report {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]Report(nil), l.reports...)
}

func newTestVerifier(t *testing.T, cfg *config.VerificationConfig) (*Verifier, *ext.Bus, *reportLog) {
	t.Helper()
	bus := ext.NewBus()
	registry := tools.NewRegistry()
	log := &reportLog{}
	bus.On(ext.EventVerification, log.handler)
	verifier, err := New(Options{
		Config:   cfg,
		Workdir:  t.TempDir(),
		Registry: registry,
		Bus:      bus,
	})
	if err != nil {
		t.Fatal(err)
	}
	if verifier == nil {
		t.Fatal("verifier was not created")
	}
	verifier.Install()
	t.Cleanup(verifier.Close)
	return verifier, bus, log
}

func emit(t *testing.T, bus *ext.Bus, e *ext.Event) *ext.Event {
	t.Helper()
	if err := bus.Emit(e); err != nil {
		t.Fatal(err)
	}
	return e
}

func startRun(t *testing.T, bus *ext.Bus) {
	t.Helper()
	emit(t, bus, &ext.Event{Type: ext.EventBeforeAgentStart})
}

func mutate(t *testing.T, bus *ext.Bus) {
	t.Helper()
	emit(t, bus, &ext.Event{
		Type:     ext.EventToolExecutionEnd,
		ToolCall: &llm.ToolCall{ID: "call-1", Name: "write"},
	})
}

func settle(t *testing.T, bus *ext.Bus) *ext.Event {
	t.Helper()
	e := &ext.Event{Type: ext.EventAgentBeforeSettle, Ctx: context.Background()}
	return emit(t, bus, e)
}

func TestVerifierSkipsWithoutMutation(t *testing.T) {
	_, bus, log := newTestVerifier(t, &config.VerificationConfig{
		Commands: []config.VerificationCommand{{Name: "check", Command: "false", TimeoutSeconds: 5}},
	})
	startRun(t, bus)
	e := settle(t, bus)
	if len(e.Messages) != 0 || e.Continue {
		t.Fatalf("settle = %+v", e)
	}
	if reports := log.snapshot(); len(reports) != 0 {
		t.Fatalf("reports = %#v", reports)
	}
}

func TestVerifierPassesWithoutFeedback(t *testing.T) {
	verifier, bus, log := newTestVerifier(t, &config.VerificationConfig{
		Commands: []config.VerificationCommand{{Name: "check", Command: "true", TimeoutSeconds: 5}},
	})
	startRun(t, bus)
	mutate(t, bus)
	e := settle(t, bus)
	if len(e.Messages) != 0 || e.Continue {
		t.Fatalf("settle = %+v", e)
	}
	reports := log.snapshot()
	if len(reports) != 2 || reports[1].Phase != PhaseEnd || !reports[1].Passed {
		t.Fatalf("reports = %#v", reports)
	}
	if len(verifier.Commands()) != 1 {
		t.Errorf("commands = %#v", verifier.Commands())
	}
}

func TestVerifierFeedsFailureBackAndStopsOnNoProgress(t *testing.T) {
	_, bus, log := newTestVerifier(t, &config.VerificationConfig{
		Commands: []config.VerificationCommand{{
			Name: "check", Command: "test -f fixed.txt", TimeoutSeconds: 5,
		}},
	})
	startRun(t, bus)
	mutate(t, bus)

	first := settle(t, bus)
	if !first.Continue || len(first.Messages) != 1 {
		t.Fatalf("first settle = %+v", first)
	}
	message := first.Messages[0].Content
	for _, want := range []string{"<verification_result>", "Verification failed (attempt 1)", "check: exit 1", "</verification_result>"} {
		if !strings.Contains(message, want) {
			t.Errorf("message missing %q:\n%s", want, message)
		}
	}
	reports := log.snapshot()
	if len(reports) != 2 || reports[1].Passed || reports[1].Final {
		t.Fatalf("reports = %#v", reports)
	}

	// No new change: do not run the same command again. Give the final
	// warning once and stop.
	second := settle(t, bus)
	if !second.Continue || len(second.Messages) != 1 {
		t.Fatalf("second settle = %+v", second)
	}
	if !strings.Contains(second.Messages[0].Content, "still fails") {
		t.Errorf("second message = %q", second.Messages[0].Content)
	}
	reports = log.snapshot()
	if len(reports) != 3 {
		t.Fatalf("a duplicate verification round was reported: %#v", reports)
	}
	final := reports[2]
	if final.Phase != PhaseFinal || !final.Final || final.Passed || final.Trigger != "no_progress" {
		t.Errorf("final report = %+v", final)
	}
	if len(final.Commands) != 1 || final.Commands[0].Name != "check" {
		t.Errorf("final report lost the command results: %+v", final)
	}

	third := settle(t, bus)
	if third.Continue || len(third.Messages) != 0 {
		t.Fatalf("third settle = %+v", third)
	}
}

func TestVerifierStopsAfterMaxAttempts(t *testing.T) {
	_, bus, log := newTestVerifier(t, &config.VerificationConfig{
		Commands:    []config.VerificationCommand{{Name: "check", Command: "false", TimeoutSeconds: 5}},
		MaxAttempts: 1,
	})
	startRun(t, bus)
	mutate(t, bus)
	first := settle(t, bus)
	if !first.Continue || !strings.Contains(first.Messages[0].Content, "Verification failed") {
		t.Fatalf("first settle = %+v", first)
	}

	// A new change earns a new round; the feedback budget is already
	// spent, so this failure gets only the final warning.
	mutate(t, bus)
	second := settle(t, bus)
	if !second.Continue || len(second.Messages) != 1 {
		t.Fatalf("second settle = %+v", second)
	}
	if !strings.Contains(second.Messages[0].Content, "still fails") {
		t.Errorf("second message = %q", second.Messages[0].Content)
	}
	reports := log.snapshot()
	if len(reports) != 4 {
		t.Fatalf("reports = %#v", reports)
	}
	if !reports[3].Final || reports[3].Passed {
		t.Errorf("last report = %+v", reports[3])
	}

	third := settle(t, bus)
	if third.Continue || len(third.Messages) != 0 {
		t.Fatalf("third settle = %+v", third)
	}
}

func TestVerifierReportOnlyDoesNotContinue(t *testing.T) {
	_, bus, log := newTestVerifier(t, &config.VerificationConfig{
		Commands:  []config.VerificationCommand{{Name: "check", Command: "false", TimeoutSeconds: 5}},
		OnFailure: config.VerificationReport,
	})
	startRun(t, bus)
	mutate(t, bus)
	e := settle(t, bus)
	if e.Continue || len(e.Messages) != 0 {
		t.Fatalf("settle = %+v", e)
	}
	reports := log.snapshot()
	if len(reports) != 2 || !reports[1].Final || reports[1].Passed {
		t.Fatalf("reports = %#v", reports)
	}
}

func TestVerifierEachTurn(t *testing.T) {
	_, bus, log := newTestVerifier(t, &config.VerificationConfig{
		Mode:     config.VerificationEachTurn,
		Commands: []config.VerificationCommand{{Name: "check", Command: "false", TimeoutSeconds: 5}},
	})
	startRun(t, bus)
	emit(t, bus, &ext.Event{Type: ext.EventTurnStart})
	mutate(t, bus)
	turn := &ext.Event{Type: ext.EventTurnEnd, Ctx: context.Background()}
	emit(t, bus, turn)
	if !turn.Continue || len(turn.Messages) != 1 {
		t.Fatalf("turn = %+v", turn)
	}
	if !strings.Contains(turn.Messages[0].Content, "<verification_result>") {
		t.Errorf("turn message = %q", turn.Messages[0].Content)
	}

	// The settle boundary has no new generation: it gives the final
	// warning instead of running the same command again.
	settleEvent := settle(t, bus)
	if !settleEvent.Continue || len(settleEvent.Messages) != 1 {
		t.Fatalf("settle = %+v", settleEvent)
	}
	reports := log.snapshot()
	if len(reports) != 3 {
		t.Fatalf("reports = %#v", reports)
	}
	if reports[2].Phase != PhaseFinal || !reports[2].Final {
		t.Errorf("final report = %+v", reports[2])
	}
}

func TestVerifierIgnoresReadOnlyTools(t *testing.T) {
	verifier, bus, log := newTestVerifier(t, &config.VerificationConfig{
		Commands: []config.VerificationCommand{{Name: "check", Command: "false", TimeoutSeconds: 5}},
	})
	if err := verifier.registry.Register(tools.NewReadTool()); err != nil {
		t.Fatal(err)
	}
	startRun(t, bus)
	emit(t, bus, &ext.Event{
		Type:     ext.EventToolExecutionEnd,
		ToolCall: &llm.ToolCall{ID: "call-1", Name: "read"},
	})
	e := settle(t, bus)
	if len(e.Messages) != 0 || e.Continue {
		t.Fatalf("settle = %+v", e)
	}
	if reports := log.snapshot(); len(reports) != 0 {
		t.Fatalf("reports = %#v", reports)
	}
}

func TestVerifierIgnoresDelegatedAgents(t *testing.T) {
	_, bus, log := newTestVerifier(t, &config.VerificationConfig{
		Commands: []config.VerificationCommand{{Name: "check", Command: "false", TimeoutSeconds: 5}},
	})
	startRun(t, bus)
	toolEvent := &ext.Event{
		Type:     ext.EventToolExecutionEnd,
		ToolCall: &llm.ToolCall{ID: "call-1", Name: "write"},
	}
	ext.SetDelegation(toolEvent, "sub-1", "", "/tmp/sub")
	emit(t, bus, toolEvent)
	e := settle(t, bus)
	if len(e.Messages) != 0 || e.Continue {
		t.Fatalf("settle = %+v", e)
	}
	if reports := log.snapshot(); len(reports) != 0 {
		t.Fatalf("reports = %#v", reports)
	}
}

func TestVerifierAutoDetectSkipsEmptyProject(t *testing.T) {
	bus := ext.NewBus()
	var logs []string
	verifier, err := New(Options{
		Config:   &config.VerificationConfig{AutoDetect: true},
		Workdir:  t.TempDir(),
		Registry: tools.NewRegistry(),
		Bus:      bus,
		Logf: func(format string, args ...any) {
			logs = append(logs, format)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if verifier != nil {
		t.Fatal("an empty project produced a verifier")
	}
	if len(logs) == 0 {
		t.Fatal("the skip was not logged")
	}
}

func TestVerifierRejectsInvalidConfig(t *testing.T) {
	_, err := New(Options{
		Config:   &config.VerificationConfig{Mode: "later", AutoDetect: true},
		Workdir:  t.TempDir(),
		Registry: tools.NewRegistry(),
		Bus:      ext.NewBus(),
	})
	if err == nil || !strings.Contains(err.Error(), "mode") {
		t.Fatalf("error = %v", err)
	}
}
