package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/tools"
)

const memoryBlock = "<memory_context>\n- [project/decision] Use pnpm.\n</memory_context>"

func TestMemoryRecallInjectsTransientBlock(t *testing.T) {
	provider := &fakeProvider{responses: []llm.Message{{Content: "done"}}}
	ag, _, _ := newTestAgent(t, provider)
	var seenPrompt string
	ag.SetMemoryRecall(func(ctx context.Context, prompt string) string {
		seenPrompt = prompt
		return memoryBlock
	})
	if _, err := ag.Run(context.Background(), "which package manager?"); err != nil {
		t.Fatal(err)
	}
	if seenPrompt != "which package manager?" {
		t.Fatalf("recall prompt = %q", seenPrompt)
	}
	if len(provider.requests) != 1 {
		t.Fatalf("requests = %d", len(provider.requests))
	}
	messages := provider.requests[0].Messages
	if len(messages) == 0 {
		t.Fatal("no messages in the request")
	}
	tail := messages[len(messages)-1]
	if tail.Role != llm.RoleUser || !strings.Contains(tail.Content, "Use pnpm") {
		t.Fatalf("tail = %+v", tail)
	}
	for _, msg := range ag.History() {
		if strings.Contains(msg.Content, "Use pnpm") {
			t.Fatal("the recall block was written to the transcript")
		}
	}
}

func TestMemoryRecallSitsAfterCacheBoundary(t *testing.T) {
	provider := &fakeProvider{responses: []llm.Message{{Content: "done"}}}
	bus := ext.NewBus()
	reg := tools.NewRegistry()
	ag := New(Config{
		Provider:    provider,
		Model:       "test-model",
		MaxTurns:    3,
		PromptCache: &llm.PromptCacheOptions{Enabled: true},
	}, bus, reg)
	ag.SetMemoryRecall(func(context.Context, string) string { return memoryBlock })
	if _, err := ag.Run(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	req := provider.requests[0]
	if req.PromptCache == nil {
		t.Fatal("prompt cache options are missing")
	}
	if req.PromptCache.StableMessages != len(req.Messages)-1 {
		t.Fatalf("stable messages = %d, want %d", req.PromptCache.StableMessages, len(req.Messages)-1)
	}
}

func TestMemoryRecallEmptyAddsNothing(t *testing.T) {
	provider := &fakeProvider{responses: []llm.Message{{Content: "done"}}}
	ag, _, _ := newTestAgent(t, provider)
	calls := 0
	ag.SetMemoryRecall(func(context.Context, string) string {
		calls++
		return ""
	})
	if _, err := ag.Run(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("recall calls = %d", calls)
	}
	if len(provider.requests[0].Messages) != 1 {
		t.Fatalf("messages = %+v", provider.requests[0].Messages)
	}
}
