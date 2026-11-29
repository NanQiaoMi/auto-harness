package session

import (
	"testing"

	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/todo"
)

func TestSessionTodosRoundtrip(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir, "test-model")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Append(llm.Message{Role: llm.RoleUser, Content: "hello"}); err != nil {
		t.Fatal(err)
	}
	items := []todo.Item{
		{ID: "t1", Content: "read", Status: todo.Completed, Priority: todo.High, Evidence: "tests pass"},
		{ID: "t2", Content: "write", Status: todo.InProgress, Priority: todo.Medium},
	}
	if err := s.SetTodos(items); err != nil {
		t.Fatal(err)
	}
	id := s.Meta.ID
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	loaded, err := Load(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	defer loaded.Close()
	got := loaded.Todos()
	if len(got) != 2 {
		t.Fatalf("todos = %+v", got)
	}
	if got[0].ID != "t1" || got[0].Status != todo.Completed || got[0].Evidence != "tests pass" {
		t.Errorf("first item = %+v", got[0])
	}
	if got[1].ID != "t2" || got[1].Status != todo.InProgress {
		t.Errorf("second item = %+v", got[1])
	}
	if block := loaded.TodoContext(); block == "" {
		t.Error("the restored plan has no context block")
	}
}

func TestSessionTodosFollowBranch(t *testing.T) {
	s, err := New(t.TempDir(), "test-model")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if err := s.Append(llm.Message{Role: llm.RoleUser, Content: "root"}); err != nil {
		t.Fatal(err)
	}
	root := s.CurrentLeaf()
	if err := s.Append(llm.Message{Role: llm.RoleAssistant, Content: "answer A"}); err != nil {
		t.Fatal(err)
	}
	branchA := s.CurrentLeaf()
	if err := s.SetTodos([]todo.Item{{ID: "t1", Content: "plan A", Status: todo.Pending}}); err != nil {
		t.Fatal(err)
	}

	// Branch from the root and write a different plan.
	if err := s.SetLeaf(root); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(llm.Message{Role: llm.RoleAssistant, Content: "answer B"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTodos([]todo.Item{{ID: "t1", Content: "plan B", Status: todo.Pending}}); err != nil {
		t.Fatal(err)
	}
	if got := s.Todos(); len(got) != 1 || got[0].Content != "plan B" {
		t.Fatalf("plan on branch B = %+v", got)
	}

	// Going back to the first branch restores its plan.
	if err := s.SetLeaf(branchA); err != nil {
		t.Fatal(err)
	}
	if got := s.Todos(); len(got) != 1 || got[0].Content != "plan A" {
		t.Fatalf("plan on branch A = %+v", got)
	}
}

func TestSessionTodoDoesNotBecomeABranchTip(t *testing.T) {
	s, err := New(t.TempDir(), "test-model")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Append(llm.Message{Role: llm.RoleUser, Content: "hello"}); err != nil {
		t.Fatal(err)
	}
	before := len(s.Tree().Branches())
	if err := s.SetTodos([]todo.Item{{ID: "t1", Content: "step", Status: todo.Pending}}); err != nil {
		t.Fatal(err)
	}
	if after := len(s.Tree().Branches()); after != before {
		t.Errorf("branches = %d before, %d after a todo snapshot; the todo should be metadata", before, after)
	}
	if leaf := s.CurrentLeaf(); leaf == "" {
		t.Error("the todo snapshot cleared the leaf")
	}
}

func TestForkCarriesTodos(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir, "test-model")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Append(llm.Message{Role: llm.RoleUser, Content: "root"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(llm.Message{Role: llm.RoleAssistant, Content: "answer"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTodos([]todo.Item{
		{ID: "t1", Content: "step one", Status: todo.InProgress},
		{ID: "t2", Content: "step two", Status: todo.Pending},
	}); err != nil {
		t.Fatal(err)
	}

	forked, err := Fork(s, ForkOptions{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	got := forked.Todos()
	if len(got) != 2 || got[0].Content != "step one" {
		t.Fatalf("forked todos = %+v", got)
	}
	id := forked.Meta.ID
	if err := forked.Close(); err != nil {
		t.Fatal(err)
	}

	loaded, err := Load(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	defer loaded.Close()
	if got := loaded.Todos(); len(got) != 2 || got[1].Content != "step two" {
		t.Fatalf("reloaded fork todos = %+v", got)
	}
}

func TestForkBeforeTodoHasNoPlan(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir, "test-model")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Append(llm.Message{Role: llm.RoleUser, Content: "root"}); err != nil {
		t.Fatal(err)
	}
	root := s.CurrentLeaf()
	if err := s.Append(llm.Message{Role: llm.RoleAssistant, Content: "answer"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTodos([]todo.Item{{ID: "t1", Content: "later plan", Status: todo.Pending}}); err != nil {
		t.Fatal(err)
	}

	forked, err := Fork(s, ForkOptions{Dir: dir, AtEntryID: root})
	if err != nil {
		t.Fatal(err)
	}
	defer forked.Close()
	if got := forked.Todos(); len(got) != 0 {
		t.Fatalf("a fork before the plan carries %+v", got)
	}
}
