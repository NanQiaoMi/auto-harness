package runtime

import (
	"fmt"

	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/session"
	"github.com/NanQiaoMi/auto-harness/todo"
	"github.com/NanQiaoMi/auto-harness/tools"
)

// todoStore binds the todo tool to the session the agent is currently
// on.
//
// The indirection is deliberate: RPC's new_session replaces
// Agent.Session without rebuilding the tool registry, and a fork or a
// branch switch moves the plan that should be visible. Resolving the
// session on every call keeps the tool pointed at the live one.
type todoStore struct {
	rt *Runtime
}

func (s *todoStore) session() (*session.Session, error) {
	if s == nil || s.rt == nil || s.rt.Agent == nil || s.rt.Agent.Session == nil {
		return nil, fmt.Errorf("no active session")
	}
	return s.rt.Agent.Session, nil
}

// Todos returns the current branch's plan.
func (s *todoStore) Todos() ([]todo.Item, error) {
	sess, err := s.session()
	if err != nil {
		return nil, err
	}
	return sess.Todos(), nil
}

// SetTodos persists a plan snapshot on the current branch.
func (s *todoStore) SetTodos(items []todo.Item) error {
	sess, err := s.session()
	if err != nil {
		return err
	}
	return sess.SetTodos(items)
}

// installTodo registers the task-plan tool.
//
// It is a built-in and is registered with the other built-ins before
// the agent exists; the store resolves the agent's session on every
// call. The event is emitted on the runtime's bus, so TUI, RPC and eval
// consumers all see the same todo_update.
func (r *Runtime) installTodo(registry *tools.Registry) error {
	tool := tools.NewTodoTool(&todoStore{rt: r}, func(state todo.State) {
		if r.Bus == nil {
			return
		}
		_ = r.Bus.Emit(&ext.Event{
			Type: ext.EventTodoUpdate,
			Data: map[string]any{"todo": state},
		})
	})
	return registry.Register(tool)
}
