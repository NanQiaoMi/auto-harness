package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/session"
	"github.com/NanQiaoMi/auto-harness/todo"
	"github.com/NanQiaoMi/auto-harness/tools"
)

func registerTodoTestTool(t *testing.T, reg *tools.Registry) {
	t.Helper()
	if err := reg.Register(&tools.Tool{
		Name:      "todo",
		ReadOnly:  true,
		Exclusive: true,
		Parameters: map[string]any{
			"type":       "object",
			"properties": map[string]any{},
		},
		Execute: func(ctx context.Context, callID string, args json.RawMessage, onUpdate func(tools.Update)) (tools.Result, error) {
			return tools.Result{Content: "ok"}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}
}

func todoTestSession(t *testing.T) *session.Session {
	t.Helper()
	sess, err := session.New(t.TempDir(), "test-model")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	if err := sess.Append(llm.Message{Role: llm.RoleUser, Content: "hello"}); err != nil {
		t.Fatal(err)
	}
	return sess
}

func TestAgentInjectsTodoStateWithoutPersistingIt(t *testing.T) {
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

	if _, err := ag.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if len(provider.requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(provider.requests))
	}
	req := provider.requests[0]
	if !strings.Contains(req.System, "## Task planning") {
		t.Errorf("system prompt has no planning rules:\n%s", req.System)
	}
	if len(req.Messages) == 0 {
		t.Fatal("request has no messages")
	}
	tail := req.Messages[len(req.Messages)-1]
	if tail.Role != llm.RoleUser || !strings.Contains(tail.Content, "<todo_state>") {
		t.Fatalf("tail message = %+v", tail)
	}
	if !strings.Contains(tail.Content, "inspect the code") {
		t.Errorf("tail block lost the current item:\n%s", tail.Content)
	}
	if len(tail.Content) > todo.MaxContextBytes {
		t.Errorf("tail block is %d bytes, want <= %d", len(tail.Content), todo.MaxContextBytes)
	}
	for _, msg := range ag.History() {
		if strings.Contains(msg.Content, "<todo_state>") {
			t.Fatalf("the transient block was persisted in history: %+v", msg)
		}
	}
	for _, msg := range sess.Messages {
		if strings.Contains(msg.Content, "<todo_state>") {
			t.Fatalf("the transient block was persisted in the session: %+v", msg)
		}
	}
}

func TestAgentOmitsTodoContextWhenToolInactive(t *testing.T) {
	provider := &fakeProvider{responses: []llm.Message{{Content: "done"}}}
	ag, reg, _ := newTestAgent(t, provider)
	registerTodoTestTool(t, reg)
	if err := reg.SetActiveToolsExact(nil); err != nil {
		t.Fatal(err)
	}

	sess := todoTestSession(t)
	ag.Session = sess
	ag.SetHistory(sess.Messages)
	if err := sess.SetTodos([]todo.Item{
		{ID: "t1", Content: "inspect the code", Status: todo.InProgress},
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := ag.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	req := provider.requests[0]
	if strings.Contains(req.System, "## Task planning") {
		t.Errorf("an inactive todo tool still contributed rules:\n%s", req.System)
	}
	for _, msg := range req.Messages {
		if strings.Contains(msg.Content, "<todo_state>") {
			t.Fatalf("an inactive todo tool still injected state: %+v", msg)
		}
	}
}

// sessionTodoStore is the small adapter the runtime provides in
// production; the test keeps its own so the agent package does not
// depend on runtime.
type sessionTodoStore struct {
	sess *session.Session
}

func (s sessionTodoStore) Todos() ([]todo.Item, error) { return s.sess.Todos(), nil }
func (s sessionTodoStore) SetTodos(items []todo.Item) error {
	return s.sess.SetTodos(items)
}

func TestAgentRunsTodoToolAndSeesPlanNextTurn(t *testing.T) {
	provider := &fakeProvider{responses: []llm.Message{
		{ToolCalls: []llm.ToolCall{{
			ID:        "call-1",
			Name:      "todo",
			Arguments: json.RawMessage(`{"action":"add","content":"inspect the code","status":"in_progress"}`),
		}}},
		{Content: "done"},
	}}
	ag, reg, _ := newTestAgent(t, provider)
	sess := todoTestSession(t)
	ag.Session = sess
	ag.SetHistory(sess.Messages)
	if err := reg.Register(tools.NewTodoTool(sessionTodoStore{sess: sess}, nil)); err != nil {
		t.Fatal(err)
	}

	if _, err := ag.Run(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	plan := sess.Todos()
	if len(plan) != 1 || plan[0].Content != "inspect the code" || plan[0].Status != todo.InProgress {
		t.Fatalf("stored plan = %+v", plan)
	}
	if len(provider.requests) != 2 {
		t.Fatalf("requests = %d, want 2", len(provider.requests))
	}
	second := provider.requests[1]
	if len(second.Messages) == 0 {
		t.Fatal("the second request has no messages")
	}
	tail := second.Messages[len(second.Messages)-1]
	if !strings.Contains(tail.Content, "<todo_state>") || !strings.Contains(tail.Content, "inspect the code") {
		t.Fatalf("the second request lost the plan tail:\n%s", tail.Content)
	}
}

func TestTodoPromptPrefixStaysStableAcrossTurns(t *testing.T) {
	provider := &fakeProvider{responses: []llm.Message{{Content: "one"}, {Content: "two"}}}
	ag, reg, _ := newTestAgent(t, provider)
	registerTodoTestTool(t, reg)

	sess := todoTestSession(t)
	ag.Session = sess
	ag.SetHistory(sess.Messages)
	if err := sess.SetTodos([]todo.Item{
		{ID: "t1", Content: "step", Status: todo.InProgress},
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := ag.Run(context.Background(), "first"); err != nil {
		t.Fatal(err)
	}
	if _, err := ag.Run(context.Background(), "second"); err != nil {
		t.Fatal(err)
	}
	if len(provider.requests) != 2 {
		t.Fatalf("requests = %d, want 2", len(provider.requests))
	}
	if provider.requests[0].System != provider.requests[1].System {
		t.Error("the system prompt changed between turns, which would break prefix caching")
	}
}
