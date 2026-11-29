package contextmgr

import (
	"context"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/llm"
)

func toolResult(id, content string) llm.Message {
	return llm.Message{Role: llm.RoleTool, ToolCallID: id, Content: content}
}

func toolCallMessage(calls ...llm.ToolCall) llm.Message {
	return llm.Message{Role: llm.RoleAssistant, ToolCalls: calls}
}

func TestDedupeToolResultsReplacesRepeats(t *testing.T) {
	content := strings.Repeat("all tests passed\n", 40)
	messages := []llm.Message{
		{Role: llm.RoleUser, Content: "run the tests"},
		toolCallMessage(
			llm.ToolCall{ID: "a", Name: "bash"},
			llm.ToolCall{ID: "b", Name: "bash"},
			llm.ToolCall{ID: "c", Name: "bash"},
		),
		toolResult("a", content),
		toolResult("b", content),
		toolResult("c", content),
		{Role: llm.RoleAssistant, Content: "done"},
	}

	out, replaced := dedupeToolResults(messages)
	if replaced != 2 {
		t.Fatalf("replaced = %d, want 2", replaced)
	}
	if out[2].Content != content {
		t.Fatal("the first result must stay in full")
	}
	for _, i := range []int{3, 4} {
		if out[i].Content == content {
			t.Fatalf("message %d repeated the full content", i)
		}
		if !strings.Contains(out[i].Content, "duplicate of tool result id=a") {
			t.Fatalf("message %d reference = %q", i, out[i].Content)
		}
		if out[i].ToolCallID != messages[i].ToolCallID {
			t.Fatalf("message %d lost its tool call id", i)
		}
	}
	// The input is the transcript; it must never be rewritten.
	if messages[3].Content != content || messages[4].Content != content {
		t.Fatal("dedupe mutated the input messages")
	}
}

func TestDedupeToolResultsKeepsShortErrorsAndOtherTools(t *testing.T) {
	long := strings.Repeat("payload\n", 60)
	messages := []llm.Message{
		toolCallMessage(
			llm.ToolCall{ID: "a", Name: "bash"},
			llm.ToolCall{ID: "b", Name: "bash"},
			llm.ToolCall{ID: "c", Name: "grep"},
			llm.ToolCall{ID: "d", Name: "bash"},
		),
		toolResult("a", long),
		toolResult("b", long),
		toolResult("c", long),
		{Role: llm.RoleTool, ToolCallID: "d", Content: "error: boom", IsError: true},
	}
	out, replaced := dedupeToolResults(messages)
	if replaced != 1 {
		t.Fatalf("replaced = %d, want only the same-tool duplicate", replaced)
	}
	if out[1].Content != long {
		t.Fatal("the first result must stay in full")
	}
	if !strings.Contains(out[2].Content, "duplicate of tool result id=a (bash)") {
		t.Fatalf("same-tool duplicate = %q", out[2].Content)
	}
	if out[3].Content != long {
		t.Fatal("a different tool name must not be treated as a duplicate")
	}
	if out[4].Content != "error: boom" {
		t.Fatal("an error result must not be replaced")
	}
	if short := dedupeShort(); short != 0 {
		t.Fatalf("short results replaced = %d", short)
	}
}

func dedupeShort() int {
	small := strings.Repeat("x", dedupMinContentBytes-1)
	_, replaced := dedupeToolResults([]llm.Message{
		toolCallMessage(llm.ToolCall{ID: "a", Name: "bash"}, llm.ToolCall{ID: "b", Name: "bash"}),
		toolResult("a", small),
		toolResult("b", small),
	})
	return replaced
}

func TestBuildDedupesOutgoingButKeepsHistoryFull(t *testing.T) {
	content := strings.Repeat("same tool output\n", 100)
	// Old, unique history crosses the compaction threshold; the repeated
	// results sit after the latest user message, so they are kept and
	// deduplicated in the outgoing request.
	messages := conversation(30, 600)
	messages = append(messages, llm.Message{Role: llm.RoleUser, Content: "run the tests"})
	for i := 0; i < 4; i++ {
		id := "call-" + string(rune('a'+i))
		messages = append(messages,
			toolCallMessage(llm.ToolCall{ID: id, Name: "bash"}),
			toolResult(id, content),
		)
	}
	messages = append(messages, llm.Message{Role: llm.RoleAssistant, Content: "done"})

	opts := testOptions()
	opts.KeepRecentMessages = 20
	opts.KeepRecentTokens = 100000
	m := NewManager(opts, nil, &recordingSummarizer{}, nil)
	res, err := m.Build(context.Background(), copyInput(messages))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Compacted {
		t.Fatal("the fixture did not trigger compaction")
	}
	if res.Deduped != 3 {
		t.Fatalf("deduped = %d, want 3", res.Deduped)
	}
	if res.NewHistory == nil {
		t.Fatal("compaction produced no history")
	}
	full := 0
	for _, m := range res.NewHistory {
		if strings.Contains(m.Content, "duplicate of tool result") {
			t.Fatalf("a dedupe reference was persisted into history: %q", m.Content)
		}
		if m.Content == content {
			full++
		}
	}
	if full != 4 {
		t.Fatalf("history kept %d full duplicate results, want 4", full)
	}
}
