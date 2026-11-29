package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/NanQiaoMi/auto-harness/contextmgr"
	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/todo"
	"github.com/NanQiaoMi/auto-harness/tools"
)

func registerCountedTool(t *testing.T, reg *tools.Registry, resets *int) {
	t.Helper()
	if err := reg.Register(&tools.Tool{
		Name:       "cached",
		Parameters: map[string]any{"type": "object"},
		Execute: func(ctx context.Context, callID string, args json.RawMessage, onUpdate func(tools.Update)) (tools.Result, error) {
			return tools.Result{Content: "ok"}, nil
		},
		ResetRetained: func() { *resets = *resets + 1 },
	}); err != nil {
		t.Fatal(err)
	}
}

// compactingBuilder reports a compaction on every request, which is the
// signal that the model may no longer hold earlier tool results.
type compactingBuilder struct{}

func (compactingBuilder) Build(_ context.Context, in contextmgr.Input) (contextmgr.Result, error) {
	return contextmgr.Result{
		Messages:     in.Messages,
		NewHistory:   append([]llm.Message(nil), in.Messages...),
		Compacted:    true,
		TokensBefore: 100,
		TokensAfter:  10,
		PromptBudget: 100,
	}, nil
}

func TestRunResetsRetainedToolState(t *testing.T) {
	provider := &fakeProvider{responses: []llm.Message{{Content: "done"}}}
	ag, reg, _ := newTestAgent(t, provider)
	resets := 0
	registerCountedTool(t, reg, &resets)

	if _, err := ag.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if resets != 1 {
		t.Fatalf("resets = %d, want one at run start", resets)
	}
}

func TestCompactionResetsRetainedToolState(t *testing.T) {
	provider := &fakeProvider{responses: []llm.Message{{Content: "done"}}}
	ag, reg, _ := newTestAgent(t, provider)
	resets := 0
	registerCountedTool(t, reg, &resets)
	ag.SetContextManager(compactingBuilder{})

	if _, err := ag.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if resets != 2 {
		t.Fatalf("resets = %d, want run start plus compaction", resets)
	}
}

type recordingBuilder struct {
	mu       sync.Mutex
	input    contextmgr.Input
	observed []int
}

func (b *recordingBuilder) Build(_ context.Context, in contextmgr.Input) (contextmgr.Result, error) {
	b.mu.Lock()
	b.input = in
	b.mu.Unlock()
	return contextmgr.Result{
		Messages:     in.Messages,
		TokensAfter:  100,
		PromptBudget: 1000,
	}, nil
}

func (b *recordingBuilder) ObserveUsage(promptTokens int) {
	b.mu.Lock()
	b.observed = append(b.observed, promptTokens)
	b.mu.Unlock()
}

func TestAgentReadCacheReturnsUnchangedWithinRun(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	content := strings.Repeat("same line\n", 100)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	args := json.RawMessage(`{"path":"a.txt"}`)
	provider := &fakeProvider{responses: []llm.Message{
		{ToolCalls: []llm.ToolCall{{ID: "r1", Name: "read", Arguments: args}}},
		{ToolCalls: []llm.ToolCall{{ID: "r2", Name: "read", Arguments: args}}},
		{Content: "done"},
	}}
	ag, reg, _ := newTestAgent(t, provider)
	if err := reg.Register(tools.NewReadToolAt(dir)); err != nil {
		t.Fatal(err)
	}

	if _, err := ag.Run(context.Background(), "read it twice"); err != nil {
		t.Fatal(err)
	}
	var first, second string
	for _, m := range ag.History() {
		if m.Role != llm.RoleTool {
			continue
		}
		switch m.ToolCallID {
		case "r1":
			first = m.Content
		case "r2":
			second = m.Content
		}
	}
	if !strings.Contains(first, "same line") {
		t.Fatalf("first read has no content: %q", first)
	}
	if !strings.HasPrefix(second, "unchanged:") {
		t.Fatalf("second read = %q, want unchanged", second)
	}
}

func TestAgentPassesPlanStateToContextAndCalibrates(t *testing.T) {
	provider := &fakeProvider{responses: []llm.Message{{Content: "done"}}}
	ag, reg, _ := newTestAgent(t, provider)
	registerTodoTestTool(t, reg)

	sess := todoTestSession(t)
	ag.Session = sess
	ag.SetHistory(sess.Messages)
	if err := sess.SetTodos([]todo.Item{
		{ID: "t1", Content: "inspect the code", Status: todo.InProgress, Priority: todo.High},
		{ID: "t2", Content: "write the fix", Status: todo.Pending, Priority: todo.Medium},
	}); err != nil {
		t.Fatal(err)
	}
	builder := &recordingBuilder{}
	ag.SetContextManager(builder)

	if _, err := ag.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}

	builder.mu.Lock()
	state := builder.input.State
	observed := append([]int(nil), builder.observed...)
	builder.mu.Unlock()
	if !strings.Contains(state, "inspect the code") || !strings.Contains(state, "write the fix") {
		t.Fatalf("builder state = %q, want the current plan", state)
	}
	if len(observed) != 1 || observed[0] != 10 {
		t.Fatalf("observed usage = %v, want the provider's 10 prompt tokens", observed)
	}
	if len(provider.requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(provider.requests))
	}
	last := provider.requests[0].Messages[len(provider.requests[0].Messages)-1]
	if !strings.Contains(last.Content, "<todo_state>") {
		t.Fatalf("the live plan block is missing from the request tail: %q", last.Content)
	}
}
