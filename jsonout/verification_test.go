package jsonout

import (
	"bytes"
	"testing"

	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/verify"
)

func TestVerificationRecord(t *testing.T) {
	var out bytes.Buffer
	writer := NewWriter(&out)
	report := verify.Report{
		Phase:   verify.PhaseEnd,
		Trigger: "settle",
		Attempt: 1,
		Passed:  false,
		Final:   true,
		Commands: []verify.CommandResult{{
			Name: "go test", Command: "go test ./...", ExitCode: 1, DurationMS: 120,
			Output: "FAIL example.test",
		}},
		DurationMS: 130,
	}
	writer.emit(&ext.Event{
		Type: ext.EventVerification,
		Data: map[string]any{"verification": report},
	})

	parsed := records(t, &out)
	if len(parsed) != 1 {
		t.Fatalf("records = %#v", parsed)
	}
	record := parsed[0]
	if record["type"] != EventVerification {
		t.Errorf("type = %v", record["type"])
	}
	payload, ok := record["verification"].(map[string]any)
	if !ok {
		t.Fatalf("verification = %#v", record["verification"])
	}
	if payload["phase"] != "end" || payload["passed"] != false || payload["final"] != true {
		t.Errorf("payload = %#v", payload)
	}
	if payload["trigger"] != "settle" || payload["attempt"] != float64(1) {
		t.Errorf("payload = %#v", payload)
	}
	commands, ok := payload["commands"].([]any)
	if !ok || len(commands) != 1 {
		t.Fatalf("commands = %#v", payload["commands"])
	}
	command, ok := commands[0].(map[string]any)
	if !ok {
		t.Fatalf("command = %#v", commands[0])
	}
	if command["name"] != "go test" || command["exit_code"] != float64(1) {
		t.Errorf("command = %#v", command)
	}
}
