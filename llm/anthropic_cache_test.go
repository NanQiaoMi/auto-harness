package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func anthropicCaptureServer(t *testing.T, body *map[string]any) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
}

func TestAnthropicPromptCacheBreakpoints(t *testing.T) {
	var got map[string]any
	srv := anthropicCaptureServer(t, &got)
	defer srv.Close()

	p := NewAnthropicProvider("k", srv.URL)
	stream, err := p.Chat(context.Background(), ChatRequest{
		Model:  "claude-sonnet-5-5",
		System: "stable instructions",
		Messages: []Message{
			{Role: RoleUser, Content: "hello"},
			{Role: RoleAssistant, Content: "answer"},
			{Role: RoleUser, Content: "next"},
		},
		Tools: []ToolDefinition{
			{Name: "read", Parameters: map[string]any{"type": "object"}},
			{Name: "write", Parameters: map[string]any{"type": "object"}},
		},
		PromptCache: &PromptCacheOptions{
			Enabled:        true,
			TTL:            "1h",
			StableMessages: 2,
		},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	stream.Close()

	system, ok := got["system"].([]any)
	if !ok || len(system) != 1 {
		t.Fatalf("system = %#v, want one text block", got["system"])
	}
	systemBlock := system[0].(map[string]any)
	cache := systemBlock["cache_control"].(map[string]any)
	if systemBlock["text"] != "stable instructions" || cache["type"] != "ephemeral" || cache["ttl"] != "1h" {
		t.Fatalf("system block = %#v", systemBlock)
	}

	tools := got["tools"].([]any)
	first := tools[0].(map[string]any)
	if _, has := first["cache_control"]; has {
		t.Errorf("the first tool has a cache breakpoint: %#v", first)
	}
	last := tools[1].(map[string]any)
	if last["cache_control"].(map[string]any)["type"] != "ephemeral" {
		t.Fatalf("last tool = %#v", last)
	}

	messages := got["messages"].([]any)
	stable := messages[1].(map[string]any)
	stableBlocks := stable["content"].([]any)
	if stable["role"] != "assistant" ||
		stableBlocks[len(stableBlocks)-1].(map[string]any)["cache_control"].(map[string]any)["type"] != "ephemeral" {
		t.Fatalf("stable message = %#v", stable)
	}
	volatile := messages[2].(map[string]any)
	for _, block := range volatile["content"].([]any) {
		if _, has := block.(map[string]any)["cache_control"]; has {
			t.Fatalf("the message after the stable boundary was cached: %#v", volatile)
		}
	}
}

// TestAnthropicCacheBreakpointStopsBeforeTheTodoTail checks the one
// boundary that matters for an agent loop: the tool result is stable,
// the todo block appended after it is not, and consecutive user-role
// blocks are merged into one wire message. The marker must stay on the
// tool_result block.
func TestAnthropicCacheBreakpointStopsBeforeTheTodoTail(t *testing.T) {
	var got map[string]any
	srv := anthropicCaptureServer(t, &got)
	defer srv.Close()

	p := NewAnthropicProvider("k", srv.URL)
	stream, err := p.Chat(context.Background(), ChatRequest{
		Model: "claude-sonnet-5-5",
		Messages: []Message{
			{Role: RoleUser, Content: "go"},
			{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "t1", Name: "read", Arguments: json.RawMessage(`{}`)}}},
			{Role: RoleTool, ToolCallID: "t1", Content: "file body"},
			{Role: RoleUser, Content: "<todo_state>volatile</todo_state>"},
		},
		PromptCache: &PromptCacheOptions{Enabled: true, StableMessages: 3},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	stream.Close()

	messages := got["messages"].([]any)
	if len(messages) != 3 {
		t.Fatalf("messages = %d, want 3 after folding the two user-role turns", len(messages))
	}
	blocks := messages[2].(map[string]any)["content"].([]any)
	if len(blocks) != 2 {
		t.Fatalf("merged user blocks = %d, want 2", len(blocks))
	}
	if blocks[0].(map[string]any)["type"] != "tool_result" {
		t.Fatalf("first block = %#v", blocks[0])
	}
	if blocks[0].(map[string]any)["cache_control"].(map[string]any)["type"] != "ephemeral" {
		t.Fatalf("the stable tool result has no cache breakpoint: %#v", blocks[0])
	}
	if _, has := blocks[1].(map[string]any)["cache_control"]; has {
		t.Fatalf("the todo tail was cached: %#v", blocks[1])
	}
}

func TestAnthropicPromptCacheDisabledKeepsStringSystem(t *testing.T) {
	var got map[string]any
	srv := anthropicCaptureServer(t, &got)
	defer srv.Close()

	p := NewAnthropicProvider("k", srv.URL)
	stream, err := p.Chat(context.Background(), ChatRequest{
		Model:    "claude-sonnet-5-5",
		System:   "plain",
		Messages: []Message{{Role: RoleUser, Content: "hi"}},
		Tools:    []ToolDefinition{{Name: "read", Parameters: map[string]any{"type": "object"}}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	stream.Close()

	if got["system"] != "plain" {
		t.Fatalf("system = %#v, want the string form", got["system"])
	}
	for _, tool := range got["tools"].([]any) {
		if _, has := tool.(map[string]any)["cache_control"]; has {
			t.Fatalf("caching is disabled but a tool has a breakpoint: %#v", tool)
		}
	}
	for _, message := range got["messages"].([]any) {
		for _, block := range message.(map[string]any)["content"].([]any) {
			if _, has := block.(map[string]any)["cache_control"]; has {
				t.Fatalf("caching is disabled but a message has a breakpoint: %#v", block)
			}
		}
	}
}

func TestAnthropicUsageCarriesCacheTokens(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "event: message_start\n")
		io.WriteString(w, `data: {"type":"message_start","message":{"usage":{"input_tokens":10,"output_tokens":0,"cache_creation_input_tokens":80,"cache_read_input_tokens":20}}}`+"\n\n")
		io.WriteString(w, "event: message_delta\n")
		io.WriteString(w, `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}`+"\n\n")
		io.WriteString(w, "event: message_stop\n")
		io.WriteString(w, `data: {"type":"message_stop"}`+"\n\n")
	}))
	defer srv.Close()

	p := NewAnthropicProvider("k", srv.URL)
	stream, err := p.Chat(context.Background(), ChatRequest{Model: "m", Messages: []Message{{Role: RoleUser, Content: "hi"}}})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	defer stream.Close()
	_, usage, err := Collect(stream, nil)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	want := Usage{InputTokens: 10, OutputTokens: 4, CacheReadTokens: 20, CacheWriteTokens: 80}
	if usage != want {
		t.Fatalf("usage = %+v, want %+v", usage, want)
	}
}
