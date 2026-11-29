package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/tools"
)

type fakeArtifactStore struct {
	name    string
	content string
	path    string
	err     error
}

func (s *fakeArtifactStore) Put(ctx context.Context, name, content string) (string, error) {
	s.name = name
	s.content = content
	return s.path, s.err
}

func lastToolMessage(t *testing.T, ag *Agent) llm.Message {
	t.Helper()
	var found llm.Message
	for _, message := range ag.History() {
		if message.Role == llm.RoleTool {
			found = message
		}
	}
	if found.Role == "" {
		t.Fatalf("no tool message in history: %#v", ag.History())
	}
	return found
}

func TestInvalidArgumentsBecomeAModelError(t *testing.T) {
	provider := &fakeProvider{responses: []llm.Message{
		{ToolCalls: []llm.ToolCall{{
			ID:        "c1",
			Name:      "configure",
			Arguments: json.RawMessage(`{"mode":"slow"}`),
		}}},
		{Content: "recovered"},
	}}
	ag, reg, _ := newTestAgent(t, provider)
	checkpoint := &recordingCheckpointer{}
	ag.Checkpointer = checkpoint

	calls := 0
	if err := reg.Register(&tools.Tool{
		Name: "configure",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"mode": map[string]any{"type": "string", "enum": []string{"fast", "safe"}},
			},
			"required": []string{"mode"},
		},
		Execute: func(ctx context.Context, callID string, args json.RawMessage, onUpdate func(tools.Update)) (tools.Result, error) {
			calls++
			return tools.Result{Content: "ran"}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}

	res, err := ag.Run(context.Background(), "go")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if calls != 0 {
		t.Errorf("the tool ran %d time(s), want 0", calls)
	}
	if len(checkpoint.names) != 0 {
		t.Errorf("a checkpoint was taken for invalid arguments: %v", checkpoint.names)
	}
	if res.StopReason != StopCompleted {
		t.Errorf("stop reason = %q, want completed", res.StopReason)
	}
	message := lastToolMessage(t, ag)
	if !message.IsError {
		t.Error("the invalid-arguments result is not marked as an error")
	}
	for _, want := range []string{"invalid arguments for configure", "arguments.mode", "is not one of"} {
		if !strings.Contains(message.Content, want) {
			t.Errorf("tool message %q does not contain %q", message.Content, want)
		}
	}
}

func TestToolCallHookCanFixArgumentsBeforeValidation(t *testing.T) {
	provider := &fakeProvider{responses: []llm.Message{
		{ToolCalls: []llm.ToolCall{{
			ID:        "c1",
			Name:      "configure",
			Arguments: json.RawMessage(`{}`),
		}}},
		{Content: "done"},
	}}
	ag, reg, bus := newTestAgent(t, provider)
	bus.On(ext.EventToolCall, func(e *ext.Event) error {
		if e.ToolCall != nil && e.ToolCall.Name == "configure" {
			e.ToolCall.Arguments = json.RawMessage(`{"mode":"fast"}`)
		}
		return nil
	})

	calls := 0
	if err := reg.Register(&tools.Tool{
		Name: "configure",
		Parameters: map[string]any{
			"type":       "object",
			"properties": map[string]any{"mode": map[string]any{"type": "string"}},
			"required":   []string{"mode"},
		},
		Execute: func(ctx context.Context, callID string, args json.RawMessage, onUpdate func(tools.Update)) (tools.Result, error) {
			calls++
			return tools.Result{Content: "ran"}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := ag.Run(context.Background(), "go"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if calls != 1 {
		t.Errorf("the patched tool ran %d time(s), want 1", calls)
	}
}

func TestToolTimeoutIsBoundedAndNotRetried(t *testing.T) {
	provider := &fakeProvider{responses: []llm.Message{
		{ToolCalls: []llm.ToolCall{{ID: "c1", Name: "slow", Arguments: json.RawMessage(`{}`)}}},
		{Content: "recovered"},
	}}
	ag, reg, bus := newTestAgent(t, provider)

	var ended *ext.Event
	bus.On(ext.EventToolExecutionEnd, func(e *ext.Event) error {
		ended = e
		return nil
	})

	calls := 0
	if err := reg.Register(&tools.Tool{
		Name:      "slow",
		Retryable: true,
		Timeout:   30 * time.Millisecond,
		Execute: func(ctx context.Context, callID string, args json.RawMessage, onUpdate func(tools.Update)) (tools.Result, error) {
			calls++
			<-ctx.Done()
			return tools.Result{Content: "partial output"}, ctx.Err()
		},
	}); err != nil {
		t.Fatal(err)
	}

	res, err := ag.Run(context.Background(), "go")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if calls != 1 {
		t.Errorf("the timed-out tool ran %d time(s), want 1 (no retry)", calls)
	}
	if res.StopReason != StopCompleted {
		t.Errorf("stop reason = %q, want completed", res.StopReason)
	}
	message := lastToolMessage(t, ag)
	if !message.IsError || !strings.Contains(message.Content, "timed out after") {
		t.Errorf("tool message = %q", message.Content)
	}
	if ended == nil || ended.ToolResult == nil {
		t.Fatal("no tool execution end event")
	}
	if !ended.ToolResult.IsError {
		t.Error("the timeout result is not marked as an error")
	}
	if ended.ToolResult.DurationMS <= 0 {
		t.Errorf("duration = %dms, want > 0", ended.ToolResult.DurationMS)
	}
}

func TestToolResultIsCappedAndArtifactKeepsTheFullOutput(t *testing.T) {
	provider := &fakeProvider{responses: []llm.Message{
		{ToolCalls: []llm.ToolCall{{ID: "c1", Name: "big", Arguments: json.RawMessage(`{}`)}}},
		{Content: "done"},
	}}
	ag, reg, bus := newTestAgent(t, provider)
	store := &fakeArtifactStore{path: "/tmp/tool-artifact.txt"}
	ag.cfg.Artifacts = store

	var ended *ext.Event
	bus.On(ext.EventToolExecutionEnd, func(e *ext.Event) error {
		ended = e
		return nil
	})

	// About 1 MiB: the cap has to hold under a genuinely large result,
	// not just a short string over a tiny test limit.
	content := strings.Repeat("你", 350000)
	if err := reg.Register(&tools.Tool{
		Name:           "big",
		MaxResultBytes: 64,
		Execute: func(ctx context.Context, callID string, args json.RawMessage, onUpdate func(tools.Update)) (tools.Result, error) {
			return tools.Result{Content: content}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := ag.Run(context.Background(), "go"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if store.content != content {
		t.Error("the artifact does not hold the full output")
	}
	if store.name == "" {
		t.Error("the artifact has no name")
	}

	message := lastToolMessage(t, ag)
	if !utf8.ValidString(message.Content) {
		t.Fatalf("the capped result is invalid UTF-8: %q", message.Content)
	}
	for _, want := range []string{"tool output truncated", "/tmp/tool-artifact.txt"} {
		if !strings.Contains(message.Content, want) {
			t.Errorf("tool message %q does not contain %q", message.Content, want)
		}
	}

	if ended == nil || ended.ToolResult == nil {
		t.Fatal("no tool execution end event")
	}
	result := ended.ToolResult
	if !result.Truncated {
		t.Error("the result is not marked as truncated")
	}
	if result.OriginalBytes != len(content) {
		t.Errorf("original bytes = %d, want %d", result.OriginalBytes, len(content))
	}
	if result.ArtifactPath != store.path {
		t.Errorf("artifact path = %q, want %q", result.ArtifactPath, store.path)
	}
}

func TestStructuredToolResultReachesTheEvent(t *testing.T) {
	provider := &fakeProvider{responses: []llm.Message{
		{ToolCalls: []llm.ToolCall{{ID: "c1", Name: "structured", Arguments: json.RawMessage(`{}`)}}},
		{Content: "done"},
	}}
	ag, reg, bus := newTestAgent(t, provider)

	var ended *ext.Event
	bus.On(ext.EventToolExecutionEnd, func(e *ext.Event) error {
		ended = e
		return nil
	})
	if err := reg.Register(&tools.Tool{
		Name: "structured",
		Execute: func(ctx context.Context, callID string, args json.RawMessage, onUpdate func(tools.Update)) (tools.Result, error) {
			return tools.Result{
				Content:    "42",
				Structured: json.RawMessage(`{"value":42}`),
			}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := ag.Run(context.Background(), "go"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if ended == nil || ended.ToolResult == nil {
		t.Fatal("no tool execution end event")
	}
	if string(ended.ToolResult.Structured) != `{"value":42}` {
		t.Errorf("structured = %s", ended.ToolResult.Structured)
	}
}
