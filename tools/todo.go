package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/NanQiaoMi/auto-harness/todo"
)

// TodoPromptRules is the static system-prompt section the agent adds
// when the todo tool is active. It is a constant so the prompt prefix
// stays cacheable.
const TodoPromptRules = `## Task planning
Use the todo tool for any task that needs more than two steps.
- Write the plan before you start changing files; one item per concrete step.
- Keep at most one item in_progress. Mark an item completed only after the work is done.
- If an item is blocked, set its status to blocked and explain the concrete blocker in evidence.
- Update the list as soon as a step finishes; do not batch updates to the end.
- Do not repeat the full plan in your reply; the harness shows the current plan to you each turn.`

// TodoStore is the session state the todo tool reads and writes.
//
// The interface lives here, not in the session package, so the tool
// package does not depend on the conversation store. The runtime binds
// it to the agent's current session, which means a session switch is
// followed automatically.
type TodoStore interface {
	Todos() ([]todo.Item, error)
	SetTodos([]todo.Item) error
}

// todoArgs is the tool's argument object.
//
// Evidence is a pointer so update can tell "not provided" from
// "clear it". The other update fields use the zero value as "not
// provided", which is safe because none of them may be empty.
type todoArgs struct {
	Action   string      `json:"action"`
	ID       string      `json:"id"`
	Content  string      `json:"content"`
	Status   string      `json:"status"`
	Priority string      `json:"priority"`
	Evidence *string     `json:"evidence"`
	Items    []todo.Item `json:"items"`
}

// NewTodoTool builds the plan tool. onChange, when non-nil, receives
// the full state after every successful mutation; the runtime uses it
// to emit the todo_update event.
func NewTodoTool(store TodoStore, onChange func(todo.State)) *Tool {
	return &Tool{
		Name:     "todo",
		Label:    "Task plan",
		ReadOnly: true,
		// The plan is session state, not workspace state: it does not
		// need a checkpoint, but two updates in one turn must not race.
		Exclusive:     true,
		Description:   "Maintain the task plan for multi-step work. Call add once to write the plan, then update or complete items as the work progresses. At most one item may be in_progress; a blocked item must explain the blocker in evidence.",
		PromptSnippet: "todo: maintain the task plan for multi-step work (add/update/complete/remove/list/clear)",
		PromptGuidelines: []string{
			"Create the plan before starting a task that needs more than two steps.",
			"Keep exactly one item in_progress and update it as soon as the step finishes.",
			"Use evidence for the blocker on blocked items; later phases use it for verification.",
		},
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action": map[string]any{
					"type":        "string",
					"enum":        []string{"add", "update", "complete", "remove", "list", "clear"},
					"description": "add creates items; update/complete/remove act on one id; list returns the full plan; clear removes every item",
				},
				"id": map[string]any{
					"type":        "string",
					"description": "Item id (t1, t2, ...), required by update, complete and remove",
				},
				"content": map[string]any{
					"type":        "string",
					"description": "Item text for add, or the replacement text for update",
				},
				"status": map[string]any{
					"type":        "string",
					"enum":        []string{"pending", "in_progress", "completed", "blocked"},
					"description": "New status (update) or initial status (add); defaults to pending",
				},
				"priority": map[string]any{
					"type":        "string",
					"enum":        []string{"high", "medium", "low"},
					"description": "Item priority; defaults to medium",
				},
				"evidence": map[string]any{
					"type":        "string",
					"description": "Why the item is blocked, or how completion was verified",
				},
				"items": map[string]any{
					"type":        "array",
					"maxItems":    todo.MaxItems,
					"description": "Batch add: create these items in order (add only; do not combine with the single-item fields)",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"content": map[string]any{"type": "string"},
							"status": map[string]any{
								"type": "string",
								"enum": []string{"pending", "in_progress", "completed", "blocked"},
							},
							"priority": map[string]any{
								"type": "string",
								"enum": []string{"high", "medium", "low"},
							},
							"evidence": map[string]any{"type": "string"},
						},
						"required": []string{"content"},
					},
				},
			},
			"required": []string{"action"},
		},
		Execute: func(ctx context.Context, callID string, raw json.RawMessage, onUpdate func(Update)) (Result, error) {
			var args todoArgs
			if err := decodeArgs(raw, &args); err != nil {
				return todoError("%v", err), nil
			}
			items, err := store.Todos()
			if err != nil {
				return todoError("could not read the plan: %v", err), nil
			}
			items = todo.Normalize(items)
			original := append([]todo.Item(nil), items...)

			action := strings.ToLower(strings.TrimSpace(args.Action))
			if action == "list" {
				return Result{Content: todo.FormatList(items)}, nil
			}
			if action == "clear" && len(items) == 0 {
				return Result{Content: "The plan is already empty."}, nil
			}

			var message string
			switch action {
			case "add":
				items, message, err = todoAdd(items, args)
			case "update":
				items, message, err = todoUpdate(items, args)
			case "complete":
				items, message, err = todoComplete(items, args)
			case "remove":
				items, message, err = todoRemove(items, args)
			case "clear":
				items, message, err = todoClear(items)
			default:
				err = fmt.Errorf("unknown action %q (use add, update, complete, remove, list or clear)", args.Action)
			}
			if err != nil {
				return Result{
					Content: "todo: " + err.Error() + "\n" + todo.FormatList(original),
					IsError: true,
				}, nil
			}

			items = todo.Normalize(items)
			if err := todo.Validate(items); err != nil {
				return Result{
					Content: "todo: " + err.Error() + "\n" + todo.FormatList(original),
					IsError: true,
				}, nil
			}
			if err := store.SetTodos(items); err != nil {
				return todoError("could not save the plan: %v", err), nil
			}
			if onChange != nil {
				onChange(todo.StateOf(items))
			}
			return Result{Content: message + "\n" + todoStatusLine(items)}, nil
		},
		Renderers: &Renderers{
			RenderCall: func(args map[string]any, ctx RenderContext) ([]string, error) {
				action := strings.TrimSpace(ArgString(args, "action"))
				if action == "" {
					action = "update"
				}
				if id := strings.TrimSpace(ArgString(args, "id")); id != "" {
					return []string{fmt.Sprintf("• plan %s %s", action, id)}, nil
				}
				return []string{"• plan " + action}, nil
			},
			RenderResult: func(result Result, opts RenderResultOptions, ctx RenderContext) ([]string, error) {
				if opts.Expanded {
					return strings.Split(strings.TrimRight(result.Content, "\n"), "\n"), nil
				}
				line := result.Content
				if i := strings.IndexByte(line, '\n'); i >= 0 {
					line = line[:i]
				}
				if strings.TrimSpace(line) == "" {
					return nil, nil
				}
				return []string{"  " + line}, nil
			},
		},
	}
}

// todoAdd appends one item or a batch, assigning ids in order.
func todoAdd(items []todo.Item, args todoArgs) ([]todo.Item, string, error) {
	if len(args.Items) > 0 {
		if args.Content != "" || args.ID != "" || args.Status != "" || args.Priority != "" || args.Evidence != nil {
			return items, "", fmt.Errorf("add uses either content or items, not both")
		}
	} else {
		if strings.TrimSpace(args.Content) == "" {
			return items, "", fmt.Errorf("add needs content or a non-empty items list")
		}
		item := todo.Item{
			Content:  args.Content,
			Status:   todo.Status(args.Status),
			Priority: todo.Priority(args.Priority),
		}
		if args.Evidence != nil {
			item.Evidence = *args.Evidence
		}
		args.Items = []todo.Item{item}
	}
	if len(items)+len(args.Items) > todo.MaxItems {
		return items, "", fmt.Errorf("a plan may hold at most %d items (would add %d to %d)", todo.MaxItems, len(args.Items), len(items))
	}

	first := len(items)
	added := make([]string, 0, len(args.Items))
	for _, candidate := range args.Items {
		item := todo.Item{
			ID:       todo.NextID(items),
			Content:  candidate.Content,
			Status:   candidate.Status,
			Priority: candidate.Priority,
			Evidence: candidate.Evidence,
		}
		if item.Status == "" {
			item.Status = todo.Pending
		}
		if item.Priority == "" {
			item.Priority = todo.Medium
		}
		items = append(items, item)
		added = append(added, fmt.Sprintf("%s: %s", item.ID, firstLine(item.Content)))
	}

	demoted := make([]string, 0)
	// If the new batch contains an in_progress item, it becomes the
	// focus and every older one is demoted. If it contains several,
	// the last one wins; the earlier ones were probably the model
	// listing steps without deciding the order.
	lastNew := -1
	for i := first; i < len(items); i++ {
		if items[i].Status == todo.InProgress {
			lastNew = i
		}
	}
	if lastNew >= 0 {
		for i := 0; i < lastNew; i++ {
			if items[i].Status == todo.InProgress {
				items[i].Status = todo.Pending
				demoted = append(demoted, items[i].ID)
			}
		}
		for i := lastNew + 1; i < len(items); i++ {
			if items[i].Status == todo.InProgress {
				items[i].Status = todo.Pending
				demoted = append(demoted, items[i].ID)
			}
		}
	}

	message := "Added " + strings.Join(added, ", ")
	if len(demoted) > 0 {
		message += "\nDemoted to pending: " + strings.Join(demoted, ", ") + " (only one item may be in progress)."
	}
	return items, message, nil
}

// todoUpdate changes the provided fields of one item.
func todoUpdate(items []todo.Item, args todoArgs) ([]todo.Item, string, error) {
	id := strings.TrimSpace(args.ID)
	if id == "" {
		return items, "", fmt.Errorf("update needs an id")
	}
	idx, ok := todo.Find(items, id)
	if !ok {
		return items, "", todoNotFound(id, items)
	}
	if args.Content == "" && args.Status == "" && args.Priority == "" && args.Evidence == nil {
		return items, "", fmt.Errorf("update needs at least one of content, status, priority or evidence")
	}

	changed := make([]string, 0, 4)
	if args.Content != "" {
		items[idx].Content = args.Content
		changed = append(changed, "content")
	}
	if args.Priority != "" {
		items[idx].Priority = todo.Priority(args.Priority)
		changed = append(changed, "priority="+args.Priority)
	}
	if args.Evidence != nil {
		items[idx].Evidence = *args.Evidence
		changed = append(changed, "evidence")
	}
	demoted := make([]string, 0)
	if args.Status != "" {
		status := todo.Status(args.Status)
		if status == todo.Blocked && strings.TrimSpace(items[idx].Evidence) == "" {
			return items, "", fmt.Errorf("item %s: a blocked item must explain the blocker in evidence", id)
		}
		if status == todo.InProgress {
			for i := range items {
				if i != idx && items[i].Status == todo.InProgress {
					items[i].Status = todo.Pending
					demoted = append(demoted, items[i].ID)
				}
			}
		}
		items[idx].Status = status
		changed = append(changed, "status="+args.Status)
	}
	if len(changed) == 0 {
		return items, "", fmt.Errorf("update changed nothing")
	}
	message := fmt.Sprintf("Updated %s: %s", id, strings.Join(changed, ", "))
	if len(demoted) > 0 {
		message += "\nDemoted to pending: " + strings.Join(demoted, ", ") + " (only one item may be in progress)."
	}
	return items, message, nil
}

// todoComplete marks one item completed.
func todoComplete(items []todo.Item, args todoArgs) ([]todo.Item, string, error) {
	id := strings.TrimSpace(args.ID)
	if id == "" {
		return items, "", fmt.Errorf("complete needs an id")
	}
	idx, ok := todo.Find(items, id)
	if !ok {
		return items, "", todoNotFound(id, items)
	}
	items[idx].Status = todo.Completed
	if args.Evidence != nil {
		items[idx].Evidence = *args.Evidence
	}
	return items, fmt.Sprintf("Completed %s: %s", id, firstLine(items[idx].Content)), nil
}

// todoRemove deletes one item.
func todoRemove(items []todo.Item, args todoArgs) ([]todo.Item, string, error) {
	id := strings.TrimSpace(args.ID)
	if id == "" {
		return items, "", fmt.Errorf("remove needs an id")
	}
	idx, ok := todo.Find(items, id)
	if !ok {
		return items, "", todoNotFound(id, items)
	}
	removed := items[idx]
	items = append(items[:idx], items[idx+1:]...)
	return items, fmt.Sprintf("Removed %s: %s", id, firstLine(removed.Content)), nil
}

// todoClear removes every item. The empty snapshot is persisted, so a
// reload knows the plan was deliberately cleared rather than lost.
func todoClear(items []todo.Item) ([]todo.Item, string, error) {
	if len(items) == 0 {
		return items, "The plan is already empty.", nil
	}
	return nil, "Cleared the plan.", nil
}

// todoStatusLine is the compact feedback after a mutation: the plan
// counts and the item that should be next.
func todoStatusLine(items []todo.Item) string {
	var b strings.Builder
	b.WriteString("Plan: ")
	b.WriteString(todo.Summary(items))
	if next, ok := todoNext(items); ok {
		b.WriteString("\nNext: ")
		b.WriteString(todoMarkerLine(next))
	} else if len(items) > 0 {
		b.WriteString("\nAll items are completed. Clear the plan or settle with a short summary.")
	}
	return b.String()
}

// todoNext picks the item that deserves attention: the one in
// progress, then a blocked one, then the first pending one.
func todoNext(items []todo.Item) (todo.Item, bool) {
	for _, status := range []todo.Status{todo.InProgress, todo.Blocked, todo.Pending} {
		for _, it := range items {
			if it.Status == status {
				return it, true
			}
		}
	}
	return todo.Item{}, false
}

// todoMarkerLine renders one item compactly for the tool result.
func todoMarkerLine(it todo.Item) string {
	line := todo.Marker(it.Status) + " " + it.ID + " " + firstLine(it.Content)
	if it.Priority != "" && it.Priority != todo.Medium {
		line += " (" + string(it.Priority) + ")"
	}
	return line
}

// todoNotFound reports an unknown id with the ids that do exist.
func todoNotFound(id string, items []todo.Item) error {
	if len(items) == 0 {
		return fmt.Errorf("no item %q: the plan is empty", id)
	}
	ids := make([]string, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	return fmt.Errorf("no item %q (known: %s)", id, strings.Join(ids, ", "))
}

// todoError is an error the model can read and correct.
func todoError(format string, args ...any) Result {
	return Result{Content: "todo: " + fmt.Sprintf(format, args...), IsError: true}
}

// firstLine returns the first line of text, truncated for a notice.
func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	const limit = 80
	if len([]rune(s)) <= limit {
		return s
	}
	return string([]rune(s)[:limit-1]) + "…"
}
