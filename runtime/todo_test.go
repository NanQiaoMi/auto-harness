package runtime

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/NanQiaoMi/auto-harness/agent"
	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/session"
	"github.com/NanQiaoMi/auto-harness/todo"
	"github.com/NanQiaoMi/auto-harness/tools"
)

func TestTodoStoreFollowsAgentSession(t *testing.T) {
	sess, err := session.New(t.TempDir(), "test-model")
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if err := sess.Append(llm.Message{Role: llm.RoleUser, Content: "hello"}); err != nil {
		t.Fatal(err)
	}

	rt := &Runtime{Agent: &agent.Agent{Session: sess}}
	store := &todoStore{rt: rt}
	items := []todo.Item{{ID: "t1", Content: "step", Status: todo.InProgress, Priority: todo.High}}
	if err := store.SetTodos(items); err != nil {
		t.Fatal(err)
	}
	got, err := store.Todos()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Content != "step" || got[0].Status != todo.InProgress {
		t.Fatalf("todos = %+v", got)
	}
}

func TestTodoStoreWithoutSession(t *testing.T) {
	store := &todoStore{rt: &Runtime{}}
	if _, err := store.Todos(); err == nil {
		t.Error("Todos succeeded without a session")
	}
	if err := store.SetTodos(nil); err == nil {
		t.Error("SetTodos succeeded without a session")
	}
}

func TestInstallTodoEmitsUpdate(t *testing.T) {
	sess, err := session.New(t.TempDir(), "test-model")
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if err := sess.Append(llm.Message{Role: llm.RoleUser, Content: "hello"}); err != nil {
		t.Fatal(err)
	}

	bus := ext.NewBus()
	rt := &Runtime{Bus: bus, Agent: &agent.Agent{Session: sess}}
	reg := tools.NewRegistry()
	if err := rt.installTodo(reg); err != nil {
		t.Fatal(err)
	}
	var states []todo.State
	bus.On(ext.EventTodoUpdate, func(e *ext.Event) error {
		state, ok := e.Data["todo"].(todo.State)
		if !ok {
			t.Errorf("event payload = %#v", e.Data)
			return nil
		}
		states = append(states, state)
		return nil
	})

	tool, ok := reg.Get("todo")
	if !ok {
		t.Fatal("todo was not registered")
	}
	res, err := tool.Execute(context.Background(), "call-1", json.RawMessage(`{"action":"add","content":"step"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("add failed: %s", res.Content)
	}
	if len(states) != 1 || states[0].Counts.Pending != 1 {
		t.Fatalf("event states = %+v", states)
	}
	stored := sess.Todos()
	if len(stored) != 1 || stored[0].Content != "step" {
		t.Fatalf("stored todos = %+v", stored)
	}
}
