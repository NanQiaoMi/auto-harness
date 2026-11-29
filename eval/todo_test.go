package eval

import "testing"

func TestParseStreamCountsTodoUpdates(t *testing.T) {
	stream := `{"type":"todo_update","todo":{"items":[{"id":"t1","content":"step","status":"in_progress"}],"counts":{"total":1,"pending":0,"inProgress":1,"completed":0,"blocked":0}}}` + "\n" +
		`{"type":"agent_settled"}` + "\n"
	stats := parseStream([]byte(stream))
	if stats.TodoUpdates != 1 {
		t.Errorf("todo updates = %d, want 1", stats.TodoUpdates)
	}
	if !stats.Settled {
		t.Error("the settled record was not read")
	}
}
