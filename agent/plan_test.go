package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/todo"
)

func TestPlanSeedsEmptyPlanOnce(t *testing.T) {
	provider := &fakeProvider{responses: []llm.Message{{Content: "done"}, {Content: "done again"}}}
	ag, reg, _ := newTestAgent(t, provider)
	registerTodoTestTool(t, reg)

	sess := todoTestSession(t)
	ag.Session = sess
	ag.SetHistory(sess.Messages)

	var prompts []string
	ag.SetPlan(func(ctx context.Context, prompt string) error {
		prompts = append(prompts, prompt)
		return sess.SetTodos([]todo.Item{{ID: "t1", Content: "seeded step", Status: todo.Pending}})
	})

	if _, err := ag.Run(context.Background(), "fix the bug"); err != nil {
		t.Fatal(err)
	}
	if _, err := ag.Run(context.Background(), "keep going"); err != nil {
		t.Fatal(err)
	}
	if len(prompts) != 1 || prompts[0] != "fix the bug" {
		t.Fatalf("plan calls = %v, want one for the first prompt", prompts)
	}
	if len(provider.requests) == 0 {
		t.Fatal("no provider request")
	}
	first := provider.requests[0].Messages
	tail := first[len(first)-1]
	if !strings.Contains(tail.Content, "<todo_state>") || !strings.Contains(tail.Content, "seeded step") {
		t.Fatalf("the seeded plan was not visible to the first turn: %+v", tail)
	}
}

func TestPlanSkippedWhenATodoPlanExists(t *testing.T) {
	provider := &fakeProvider{responses: []llm.Message{{Content: "done"}}}
	ag, reg, _ := newTestAgent(t, provider)
	registerTodoTestTool(t, reg)

	sess := todoTestSession(t)
	ag.Session = sess
	ag.SetHistory(sess.Messages)
	if err := sess.SetTodos([]todo.Item{{ID: "t1", Content: "existing", Status: todo.Pending}}); err != nil {
		t.Fatal(err)
	}
	called := false
	ag.SetPlan(func(ctx context.Context, prompt string) error {
		called = true
		return nil
	})

	if _, err := ag.Run(context.Background(), "continue"); err != nil {
		t.Fatal(err)
	}
	if called {
		t.Fatal("an existing plan must not be overwritten")
	}
}

func TestPlanSkippedWhenTodoToolInactive(t *testing.T) {
	provider := &fakeProvider{responses: []llm.Message{{Content: "done"}}}
	ag, reg, _ := newTestAgent(t, provider)
	registerTodoTestTool(t, reg)
	if err := reg.SetActiveToolsExact(nil); err != nil {
		t.Fatal(err)
	}

	sess := todoTestSession(t)
	ag.Session = sess
	ag.SetHistory(sess.Messages)
	called := false
	ag.SetPlan(func(ctx context.Context, prompt string) error {
		called = true
		return nil
	})

	if _, err := ag.Run(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	if called {
		t.Fatal("planning must follow the todo tool's activation")
	}
}

func TestPlanFailureDoesNotBlockTheRun(t *testing.T) {
	provider := &fakeProvider{responses: []llm.Message{{Content: "done"}}}
	ag, reg, _ := newTestAgent(t, provider)
	registerTodoTestTool(t, reg)

	sess := todoTestSession(t)
	ag.Session = sess
	ag.SetHistory(sess.Messages)
	var logged string
	ag.Logf = func(format string, args ...any) {
		logged = format
	}
	ag.SetPlan(func(ctx context.Context, prompt string) error {
		return errors.New("planner unavailable")
	})

	res, err := ag.Run(context.Background(), "fix the bug")
	if err != nil {
		t.Fatalf("a failed plan must not fail the run: %v", err)
	}
	if res.Final != "done" {
		t.Fatalf("final = %q", res.Final)
	}
	if !strings.Contains(logged, "initial plan") {
		t.Fatalf("the failure was not logged: %q", logged)
	}
}
