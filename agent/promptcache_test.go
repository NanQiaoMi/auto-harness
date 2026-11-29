package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/todo"
	"github.com/NanQiaoMi/auto-harness/tools"
)

func TestPromptCacheBoundaryStopsBeforeTheTodoTail(t *testing.T) {
	provider := &fakeProvider{responses: []llm.Message{{Content: "done"}}}
	bus := ext.NewBus()
	reg := tools.NewRegistry()
	ag := New(Config{
		Provider:    provider,
		Model:       "test-model",
		MaxTurns:    5,
		PromptCache: &llm.PromptCacheOptions{Enabled: true, TTL: "1h"},
	}, bus, reg)
	registerTodoTestTool(t, reg)

	sess := todoTestSession(t)
	ag.Session = sess
	ag.SetHistory(sess.Messages)
	if err := sess.SetTodos([]todo.Item{{ID: "t1", Content: "inspect", Status: todo.InProgress}}); err != nil {
		t.Fatal(err)
	}

	if _, err := ag.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if len(provider.requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(provider.requests))
	}
	req := provider.requests[0]
	if req.PromptCache == nil || !req.PromptCache.Enabled {
		t.Fatalf("prompt cache = %#v", req.PromptCache)
	}
	if req.PromptCache.TTL != "1h" {
		t.Errorf("TTL = %q, want 1h", req.PromptCache.TTL)
	}
	if req.PromptCache.StableMessages != len(req.Messages)-1 {
		t.Fatalf("stable messages = %d, want %d", req.PromptCache.StableMessages, len(req.Messages)-1)
	}
	tail := req.Messages[len(req.Messages)-1]
	if !strings.Contains(tail.Content, "<todo_state>") {
		t.Fatalf("the last message is not the todo tail: %+v", tail)
	}
}

func TestPromptCacheWithoutATailCoversTheWholeHistory(t *testing.T) {
	provider := &fakeProvider{responses: []llm.Message{{Content: "done"}}}
	bus := ext.NewBus()
	reg := tools.NewRegistry()
	ag := New(Config{
		Provider:    provider,
		Model:       "test-model",
		MaxTurns:    5,
		PromptCache: &llm.PromptCacheOptions{Enabled: true},
	}, bus, reg)

	sess := todoTestSession(t)
	ag.Session = sess
	ag.SetHistory(sess.Messages)

	if _, err := ag.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	req := provider.requests[0]
	if req.PromptCache == nil {
		t.Fatal("prompt cache is nil")
	}
	if req.PromptCache.StableMessages != len(req.Messages) {
		t.Fatalf("stable messages = %d, want %d", req.PromptCache.StableMessages, len(req.Messages))
	}
}

func TestPromptCacheDisabledByDefault(t *testing.T) {
	provider := &fakeProvider{responses: []llm.Message{{Content: "done"}}}
	ag, _, _ := newTestAgent(t, provider)
	if _, err := ag.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if provider.requests[0].PromptCache != nil {
		t.Fatalf("prompt cache = %#v, want nil", provider.requests[0].PromptCache)
	}
}
