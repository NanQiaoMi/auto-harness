package jsonout

import (
	"bytes"
	"testing"

	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/todo"
)

func TestTodoUpdateRecord(t *testing.T) {
	var out bytes.Buffer
	writer := NewWriter(&out)
	state := todo.StateOf([]todo.Item{
		{ID: "t1", Content: "step", Status: todo.InProgress, Priority: todo.High},
		{ID: "t2", Content: "next", Status: todo.Blocked, Priority: todo.Low, Evidence: "missing key"},
	})
	writer.emit(&ext.Event{
		Type: ext.EventTodoUpdate,
		Data: map[string]any{"todo": state},
	})

	parsed := records(t, &out)
	if len(parsed) != 1 {
		t.Fatalf("records = %#v", parsed)
	}
	record := parsed[0]
	if record["type"] != EventTodoUpdate {
		t.Errorf("type = %v", record["type"])
	}
	payload, ok := record["todo"].(map[string]any)
	if !ok {
		t.Fatalf("todo = %#v", record["todo"])
	}
	counts, ok := payload["counts"].(map[string]any)
	if !ok {
		t.Fatalf("counts = %#v", payload["counts"])
	}
	if counts["inProgress"] != float64(1) || counts["blocked"] != float64(1) {
		t.Errorf("counts = %#v", counts)
	}
	items, ok := payload["items"].([]any)
	if !ok || len(items) != 2 {
		t.Errorf("items = %#v", payload["items"])
	}
}
