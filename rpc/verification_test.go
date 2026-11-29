package rpc

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/verify"
)

func TestVerificationEventForwarded(t *testing.T) {
	server, bus, _ := newTestServer(t, &fakeProvider{})
	out, ok := server.out.(*bytes.Buffer)
	if !ok {
		t.Fatalf("server output = %T, want *bytes.Buffer", server.out)
	}

	report := verify.Report{
		Phase:   verify.PhaseEnd,
		Trigger: "settle",
		Attempt: 2,
		Passed:  true,
		Commands: []verify.CommandResult{{
			Name: "go test", Command: "go test ./...", Passed: true, DurationMS: 90,
		}},
		DurationMS: 95,
	}
	if err := bus.Emit(&ext.Event{
		Type: ext.EventVerification,
		Data: map[string]any{"verification": report},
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
		if record["type"] == "verification" {
			event = record
		}
	}
	if event == nil {
		t.Fatalf("no verification record in %s", out.String())
	}
	data, ok := event["data"].(map[string]any)
	if !ok {
		t.Fatalf("event data = %#v", event["data"])
	}
	payload, ok := data["verification"].(map[string]any)
	if !ok {
		t.Fatalf("verification payload = %#v", data["verification"])
	}
	if payload["phase"] != "end" || payload["passed"] != true || payload["attempt"] != float64(2) {
		t.Errorf("payload = %#v", payload)
	}
	if payload["trigger"] != "settle" {
		t.Errorf("trigger = %v", payload["trigger"])
	}
}
