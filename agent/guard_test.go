package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/tools"
)

func guardRegistry(t *testing.T) *tools.Registry {
	t.Helper()
	registry := tools.NewRegistry()
	if err := registry.Register(&tools.Tool{
		Name:       "peek",
		ReadOnly:   true,
		Parameters: map[string]any{"type": "object"},
		Execute: func(ctx context.Context, callID string, args json.RawMessage, onUpdate func(tools.Update)) (tools.Result, error) {
			return tools.Result{Content: "ok"}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(&tools.Tool{
		Name:       "write",
		Parameters: map[string]any{"type": "object"},
		Execute: func(ctx context.Context, callID string, args json.RawMessage, onUpdate func(tools.Update)) (tools.Result, error) {
			return tools.Result{Content: "wrote"}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	return registry
}

func guardCall(name, args string) llm.ToolCall {
	return llm.ToolCall{ID: "call", Name: name, Arguments: json.RawMessage(args)}
}

func guardResult(content string, isError bool) llm.Message {
	return llm.Message{Role: llm.RoleTool, Content: content, IsError: isError}
}

func observeGuard(g *guard, registry *tools.Registry, call llm.ToolCall, content string) guardOutcome {
	return g.observeTurn([]llm.ToolCall{call}, []llm.Message{guardResult(content, false)}, registry)
}

func TestGuardRepeatedCallRemindsThenStops(t *testing.T) {
	registry := guardRegistry(t)
	g := newGuard(GuardOptions{RepeatWindow: 8, RepeatThreshold: 3, StallTurns: 10})
	call := guardCall("peek", `{"q":"x"}`)

	for i := 0; i < 2; i++ {
		if outcome := observeGuard(g, registry, call, "ok"); outcome.Reminder != "" || outcome.Stop != "" {
			t.Fatalf("turn %d acted early: %+v", i+1, outcome)
		}
	}
	third := observeGuard(g, registry, call, "ok")
	if third.Stop != "" || !strings.Contains(third.Reminder, "<guard_reminder>") {
		t.Fatalf("third turn = %+v", third)
	}
	if third.Report == nil || third.Report.Reason != "repeat" || third.Report.Action != "remind" || third.Report.Count != 3 {
		t.Fatalf("third report = %+v", third.Report)
	}

	// Reordering JSON keys is still the same call.
	fourth := observeGuard(g, registry, guardCall("peek", `{ "q" : "x" }`), "ok")
	if fourth.Stop != StopLoop {
		t.Fatalf("fourth turn = %+v", fourth)
	}
	if fourth.Report == nil || fourth.Report.Action != "stop" || fourth.Report.StopReason != "loop" {
		t.Fatalf("fourth report = %+v", fourth.Report)
	}
	if fourth.Reminder != "" {
		t.Error("a stopping turn appended a reminder that would never be read")
	}
}

func TestGuardDifferentResultsDoNotRepeat(t *testing.T) {
	registry := guardRegistry(t)
	g := newGuard(GuardOptions{RepeatWindow: 8, RepeatThreshold: 2, StallTurns: 10})
	call := guardCall("peek", `{"q":"x"}`)

	first := observeGuard(g, registry, call, "first")
	second := observeGuard(g, registry, call, "second")
	if first.Stop != "" || second.Stop != "" || first.Reminder != "" || second.Reminder != "" {
		t.Fatalf("different results triggered: %+v / %+v", first, second)
	}
}

func TestGuardStallRemindsThenStops(t *testing.T) {
	registry := guardRegistry(t)
	g := newGuard(GuardOptions{RepeatWindow: 50, RepeatThreshold: 25, StallTurns: 2})

	first := observeGuard(g, registry, guardCall("peek", `{"n":1}`), "same")
	if first.Reminder != "" || first.Stop != "" {
		t.Fatalf("first turn = %+v", first)
	}
	second := observeGuard(g, registry, guardCall("peek", `{"n":2}`), "same")
	if second.Reminder != "" || second.Stop != "" {
		t.Fatalf("second turn acted too early: %+v", second)
	}
	third := observeGuard(g, registry, guardCall("peek", `{"n":3}`), "same")
	if third.Stop != "" || third.Report == nil || third.Report.Reason != "stall" || third.Report.Action != "remind" {
		t.Fatalf("third turn = %+v (report %+v)", third, third.Report)
	}
	fourth := observeGuard(g, registry, guardCall("peek", `{"n":4}`), "same")
	if fourth.Stop != StopStalled {
		t.Fatalf("fourth turn = %+v", fourth)
	}
	if fourth.Report == nil || fourth.Report.Action != "stop" || fourth.Report.StopReason != "stalled" {
		t.Fatalf("fourth report = %+v", fourth.Report)
	}
}

func TestGuardProgressResetsStall(t *testing.T) {
	registry := guardRegistry(t)
	g := newGuard(GuardOptions{RepeatWindow: 50, RepeatThreshold: 25, StallTurns: 2})

	observeGuard(g, registry, guardCall("peek", `{"n":1}`), "same")
	observeGuard(g, registry, guardCall("peek", `{"n":2}`), "same")
	mutated := observeGuard(g, registry, guardCall("write", `{"n":3}`), "wrote")
	if mutated.Stop != "" || mutated.Reminder != "" {
		t.Fatalf("mutation turn = %+v", mutated)
	}
	after := observeGuard(g, registry, guardCall("peek", `{"n":4}`), "same")
	if after.Stop != "" || after.Reminder != "" {
		t.Fatalf("stall count was not reset by progress: %+v", after)
	}
	if g.unproductive != 1 {
		t.Fatalf("unproductive = %d, want 1", g.unproductive)
	}
}

func TestGuardExternalInputResetsStall(t *testing.T) {
	registry := guardRegistry(t)
	g := newGuard(GuardOptions{RepeatWindow: 50, RepeatThreshold: 25, StallTurns: 2})
	observeGuard(g, registry, guardCall("peek", `{"n":1}`), "same")
	observeGuard(g, registry, guardCall("peek", `{"n":2}`), "same")
	if g.unproductive != 1 {
		t.Fatalf("unproductive = %d, want 1", g.unproductive)
	}
	g.noteExternalInput()
	if g.unproductive != 0 {
		t.Fatalf("external input did not reset the stall count: %d", g.unproductive)
	}
}

func TestAgentStopsRepeatedToolLoop(t *testing.T) {
	responses := make([]llm.Message, 4)
	for i := range responses {
		responses[i] = llm.Message{
			ToolCalls: []llm.ToolCall{guardCall("peek", `{"q":"x"}`)},
		}
	}
	provider := &fakeProvider{responses: responses}
	bus := ext.NewBus()
	registry := guardRegistry(t)
	ag := New(Config{
		Provider: provider,
		Model:    "test-model",
		MaxTurns: 10,
		Guard:    &GuardOptions{RepeatWindow: 8, RepeatThreshold: 3, StallTurns: 10},
	}, bus, registry)

	var reports []ext.GuardReport
	bus.On(ext.EventGuardTriggered, func(e *ext.Event) error {
		if e.Guard != nil {
			reports = append(reports, *e.Guard)
		}
		return nil
	})
	var settled *ext.Event
	bus.On(ext.EventAgentSettled, func(e *ext.Event) error {
		settled = e
		return nil
	})

	res, err := ag.Run(context.Background(), "go")
	if err != nil {
		t.Fatal(err)
	}
	if res.StopReason != StopLoop {
		t.Errorf("stop reason = %q, want loop", res.StopReason)
	}
	if res.Turns != 4 {
		t.Errorf("turns = %d, want 4", res.Turns)
	}
	if len(reports) != 2 || reports[0].Action != "remind" || reports[1].Action != "stop" {
		t.Fatalf("guard reports = %+v", reports)
	}
	if settled == nil || settled.StopReason != "loop" {
		t.Fatalf("settled event = %+v", settled)
	}
	found := false
	for _, message := range ag.History() {
		if strings.Contains(message.Content, "<guard_reminder>") {
			found = true
		}
	}
	if !found {
		t.Error("the guard reminder never reached the conversation history")
	}
}

func TestAgentStopReasons(t *testing.T) {
	t.Run("completed", func(t *testing.T) {
		provider := &fakeProvider{responses: []llm.Message{{Content: "done"}}}
		ag := New(Config{Provider: provider, Model: "m", MaxTurns: 3, Guard: &GuardOptions{}}, ext.NewBus(), tools.NewRegistry())
		res, err := ag.Run(context.Background(), "go")
		if err != nil {
			t.Fatal(err)
		}
		if res.StopReason != StopCompleted {
			t.Errorf("stop reason = %q", res.StopReason)
		}
	})

	t.Run("max turns", func(t *testing.T) {
		provider := &fakeProvider{responses: []llm.Message{
			{ToolCalls: []llm.ToolCall{guardCall("peek", `{}`)}},
		}}
		registry := guardRegistry(t)
		ag := New(Config{Provider: provider, Model: "m", MaxTurns: 1, Guard: &GuardOptions{}}, ext.NewBus(), registry)
		res, err := ag.Run(context.Background(), "go")
		if err != nil {
			t.Fatal(err)
		}
		if res.StopReason != StopMaxTurns {
			t.Errorf("stop reason = %q, want max_turns (turns %d)", res.StopReason, res.Turns)
		}
	})

	t.Run("error", func(t *testing.T) {
		provider := &fakeProvider{}
		ag := New(Config{Provider: provider, Model: "m", MaxTurns: 3}, ext.NewBus(), tools.NewRegistry())
		res, err := ag.Run(context.Background(), "go")
		if err == nil {
			t.Fatal("expected an error")
		}
		if res.StopReason != StopError {
			t.Errorf("stop reason = %q", res.StopReason)
		}
	})

	t.Run("aborted", func(t *testing.T) {
		provider := &fakeProvider{responses: []llm.Message{{Content: "never"}}}
		ag := New(Config{Provider: provider, Model: "m", MaxTurns: 3}, ext.NewBus(), tools.NewRegistry())
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		res, err := ag.Run(ctx, "go")
		if err == nil {
			t.Fatal("expected a cancellation error")
		}
		if res.StopReason != StopAborted {
			t.Errorf("stop reason = %q", res.StopReason)
		}
	})
}
