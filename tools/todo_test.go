package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/todo"
)

type memTodoStore struct {
	items []todo.Item
	sets  int
}

func (m *memTodoStore) Todos() ([]todo.Item, error) {
	return append([]todo.Item(nil), m.items...), nil
}

func (m *memTodoStore) SetTodos(items []todo.Item) error {
	m.items = append([]todo.Item(nil), items...)
	m.sets++
	return nil
}

func execTodo(t *testing.T, tool *Tool, args string) Result {
	t.Helper()
	res, err := tool.Execute(context.Background(), "call-1", json.RawMessage(args), nil)
	if err != nil {
		t.Fatalf("Execute(%s): %v", args, err)
	}
	return res
}

func TestTodoAddBatch(t *testing.T) {
	store := &memTodoStore{}
	var states []todo.State
	tool := NewTodoTool(store, func(state todo.State) { states = append(states, state) })

	res := execTodo(t, tool, `{"action":"add","items":[{"content":"read","priority":"high"},{"content":"write"}]}`)
	if res.IsError {
		t.Fatalf("add failed: %s", res.Content)
	}
	if len(store.items) != 2 {
		t.Fatalf("stored items = %+v", store.items)
	}
	if store.items[0].ID != "t1" || store.items[1].ID != "t2" {
		t.Errorf("ids = %q, %q", store.items[0].ID, store.items[1].ID)
	}
	if store.items[0].Priority != todo.High || store.items[1].Priority != todo.Medium {
		t.Errorf("priorities = %q, %q", store.items[0].Priority, store.items[1].Priority)
	}
	if store.sets != 1 {
		t.Errorf("SetTodos calls = %d, want 1", store.sets)
	}
	if len(states) != 1 || states[0].Counts.Pending != 2 {
		t.Errorf("event states = %+v", states)
	}
	if !strings.Contains(res.Content, "Added t1: read") {
		t.Errorf("result = %q", res.Content)
	}
}

func TestTodoUpdateDemotesOtherInProgress(t *testing.T) {
	store := &memTodoStore{items: []todo.Item{
		{ID: "t1", Content: "one", Status: todo.InProgress, Priority: todo.Medium},
		{ID: "t2", Content: "two", Status: todo.Pending, Priority: todo.Medium},
	}}
	tool := NewTodoTool(store, nil)
	res := execTodo(t, tool, `{"action":"update","id":"t2","status":"in_progress"}`)
	if res.IsError {
		t.Fatalf("update failed: %s", res.Content)
	}
	if store.items[0].Status != todo.Pending || store.items[1].Status != todo.InProgress {
		t.Fatalf("items = %+v", store.items)
	}
	if !strings.Contains(res.Content, "Demoted to pending: t1") {
		t.Errorf("result = %q", res.Content)
	}
}

func TestTodoCompleteRemoveClear(t *testing.T) {
	store := &memTodoStore{items: []todo.Item{
		{ID: "t1", Content: "one", Status: todo.InProgress, Priority: todo.Medium},
		{ID: "t2", Content: "two", Status: todo.Pending, Priority: todo.Low},
	}}
	tool := NewTodoTool(store, nil)

	res := execTodo(t, tool, `{"action":"complete","id":"t1","evidence":"go test ./... passed"}`)
	if res.IsError {
		t.Fatalf("complete failed: %s", res.Content)
	}
	if store.items[0].Status != todo.Completed || store.items[0].Evidence != "go test ./... passed" {
		t.Fatalf("completed item = %+v", store.items[0])
	}

	res = execTodo(t, tool, `{"action":"remove","id":"t2"}`)
	if res.IsError {
		t.Fatalf("remove failed: %s", res.Content)
	}
	if len(store.items) != 1 || store.items[0].ID != "t1" {
		t.Fatalf("items after remove = %+v", store.items)
	}

	res = execTodo(t, tool, `{"action":"clear"}`)
	if res.IsError {
		t.Fatalf("clear failed: %s", res.Content)
	}
	if len(store.items) != 0 {
		t.Fatalf("items after clear = %+v", store.items)
	}
}

func TestTodoListDoesNotWrite(t *testing.T) {
	store := &memTodoStore{items: []todo.Item{
		{ID: "t1", Content: "one", Status: todo.Pending, Priority: todo.Medium},
	}}
	tool := NewTodoTool(store, nil)
	res := execTodo(t, tool, `{"action":"list"}`)
	if res.IsError {
		t.Fatalf("list failed: %s", res.Content)
	}
	if store.sets != 0 {
		t.Errorf("list wrote the plan")
	}
	if !strings.Contains(res.Content, "[ ] t1 one") {
		t.Errorf("list = %q", res.Content)
	}
}

func TestTodoBlockedRequiresEvidence(t *testing.T) {
	store := &memTodoStore{}
	tool := NewTodoTool(store, nil)
	res := execTodo(t, tool, `{"action":"add","content":"wait","status":"blocked"}`)
	if !res.IsError {
		t.Fatalf("blocked item without evidence was accepted: %s", res.Content)
	}
	if store.sets != 0 || len(store.items) != 0 {
		t.Errorf("a rejected plan was written: %+v", store.items)
	}
	if !strings.Contains(res.Content, "must explain the blocker") {
		t.Errorf("error = %q", res.Content)
	}
}

func TestTodoRejectsUnknownID(t *testing.T) {
	store := &memTodoStore{items: []todo.Item{
		{ID: "t1", Content: "one", Status: todo.Pending, Priority: todo.Medium},
	}}
	tool := NewTodoTool(store, nil)
	res := execTodo(t, tool, `{"action":"update","id":"t9","status":"completed"}`)
	if !res.IsError || !strings.Contains(res.Content, "known: t1") {
		t.Fatalf("result = %q", res.Content)
	}
	if store.sets != 0 {
		t.Error("an unknown id wrote the plan")
	}
}

func TestTodoRejectsTooManyItems(t *testing.T) {
	items := make([]map[string]string, 0, todo.MaxItems+1)
	for i := 0; i < todo.MaxItems+1; i++ {
		items = append(items, map[string]string{"content": fmt.Sprintf("step %d", i+1)})
	}
	raw, err := json.Marshal(map[string]any{"action": "add", "items": items})
	if err != nil {
		t.Fatal(err)
	}
	store := &memTodoStore{}
	tool := NewTodoTool(store, nil)
	res := execTodo(t, tool, string(raw))
	if !res.IsError || !strings.Contains(res.Content, "at most") {
		t.Fatalf("result = %q", res.Content)
	}
	if store.sets != 0 {
		t.Error("an oversized plan was written")
	}
}

func TestTodoUpdateNeedsAField(t *testing.T) {
	store := &memTodoStore{items: []todo.Item{
		{ID: "t1", Content: "one", Status: todo.Pending, Priority: todo.Medium},
	}}
	tool := NewTodoTool(store, nil)
	res := execTodo(t, tool, `{"action":"update","id":"t1"}`)
	if !res.IsError || !strings.Contains(res.Content, "at least one") {
		t.Fatalf("result = %q", res.Content)
	}
	if store.sets != 0 {
		t.Error("an empty update wrote the plan")
	}
}

func TestTodoAddRejectsMixedFields(t *testing.T) {
	store := &memTodoStore{}
	tool := NewTodoTool(store, nil)
	res := execTodo(t, tool, `{"action":"add","content":"one","items":[{"content":"two"}]}`)
	if !res.IsError || !strings.Contains(res.Content, "either content or items") {
		t.Fatalf("result = %q", res.Content)
	}
}

func TestTodoClearOnEmptyDoesNotWrite(t *testing.T) {
	store := &memTodoStore{}
	tool := NewTodoTool(store, nil)
	res := execTodo(t, tool, `{"action":"clear"}`)
	if res.IsError {
		t.Fatalf("clear failed: %s", res.Content)
	}
	if store.sets != 0 {
		t.Error("clearing an empty plan wrote a snapshot")
	}
}

func TestTodoToolContract(t *testing.T) {
	tool := NewTodoTool(&memTodoStore{}, nil)
	if tool.Name != "todo" {
		t.Errorf("name = %q", tool.Name)
	}
	if !tool.ReadOnly {
		t.Error("todo should not trigger a workspace checkpoint")
	}
	if !tool.Exclusive {
		t.Error("todo must not run in parallel with another todo call")
	}
	if tool.Renderers == nil {
		t.Fatal("todo has no renderers")
	}
	lines, err := tool.Renderers.RenderCall(map[string]any{"action": "add"}, RenderContext{})
	if err != nil || len(lines) != 1 || !strings.Contains(lines[0], "plan add") {
		t.Errorf("call render = %v, %v", lines, err)
	}
	lines, err = tool.Renderers.RenderResult(Result{Content: "Added t1: one\nPlan: 0/1 done"}, RenderResultOptions{}, RenderContext{})
	if err != nil || len(lines) != 1 || !strings.Contains(lines[0], "Added t1") {
		t.Errorf("result render = %v, %v", lines, err)
	}
}
