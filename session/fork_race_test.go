package session

import (
	"testing"

	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/todo"
)

// TestForkWhileAppending forks a session while another goroutine keeps
// appending to it. Fork used to release the source lock before walking
// the tree, so it read the tree's maps while Append wrote them: the race
// detector flags it, and without it the runtime may die with
// "concurrent map read and map write".
func TestForkWhileAppending(t *testing.T) {
	dir := t.TempDir()
	src, err := New(dir, "test-model")
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	if err := src.Append(llm.Message{Role: llm.RoleUser, Content: "first"}); err != nil {
		t.Fatal(err)
	}
	if err := src.SetTodos([]todo.Item{{ID: "t1", Content: "plan", Status: todo.Pending}}); err != nil {
		t.Fatal(err)
	}

	// The appender writes a bounded number of entries so the tree, and
	// the cost of each Fork's walk over it, stays small.
	const appends = 400
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < appends; i++ {
			if err := src.Append(llm.Message{Role: llm.RoleAssistant, Content: "more"}); err != nil {
				t.Errorf("Append: %v", err)
				return
			}
		}
	}()

	forkDir := t.TempDir()
	for forks := 0; ; forks++ {
		select {
		case <-done:
			if forks > 0 {
				return
			}
		default:
		}
		dst, err := Fork(src, ForkOptions{Dir: forkDir})
		if err != nil {
			<-done
			t.Fatalf("Fork: %v", err)
		}
		if len(dst.Messages) == 0 || dst.Messages[0].Content != "first" {
			t.Errorf("fork %d: messages = %+v, want the source branch", forks, dst.Messages)
		}
		if got := dst.Todos(); len(got) != 1 || got[0].Content != "plan" {
			t.Errorf("fork %d: todos = %+v, want the source plan", forks, got)
		}
		if err := dst.Close(); err != nil {
			<-done
			t.Fatal(err)
		}
	}
}
