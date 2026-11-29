package rpc

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/todo"
)

func TestTodoUpdateEventForwarded(t *testing.T) {
	server, bus, _ := newTestServer(t, &fakeProvider{})
	out, ok := server.out.(*bytes.Buffer)
	if !ok {
		t.Fatalf("server output = %T, want *bytes.Buffer", server.out)
	}

	state := todo.StateOf([]todo.Item{
		{ID: "t1", Content: "step", Status: todo.InProgress, Priority: todo.High},
		{ID: "t2", Content: "next", Status: todo.Pending, Priority: todo.Medium},
	})
	if err := bus.Emit(&ext.Event{
		Type: ext.EventTodoUpdate,
		Data: map[string]any{"todo": state},
	}); err != nil {
		t.Fatal(err)
	}

	var event map[string]any
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("record %q: %v", line, err)
		}
		if record["type"] == "todo_update" {
			event = record
		}
	}
	if event == nil {
		t.Fatalf("no todo_update record in %s", out.String())
	}
	data, ok := event["data"].(map[string]any)
	if !ok {
		t.Fatalf("event data = %#v", event["data"])
	}
	payload, ok := data["todo"].(map[string]any)
	if !ok {
		t.Fatalf("todo payload = %#v", data["todo"])
	}
	counts, ok := payload["counts"].(map[string]any)
	if !ok {
		t.Fatalf("counts = %#v", payload["counts"])
	}
	if counts["inProgress"] != float64(1) || counts["pending"] != float64(1) {
		t.Errorf("counts = %#v", counts)
	}
	items, ok := payload["items"].([]any)
	if !ok || len(items) != 2 {
		t.Errorf("items = %#v", payload["items"])
	}
}
