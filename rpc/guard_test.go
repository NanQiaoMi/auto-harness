package rpc

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/ext"
)

func TestGuardEventForwarded(t *testing.T) {
	server, bus, _ := newTestServer(t, &fakeProvider{})
	out, ok := server.out.(*bytes.Buffer)
	if !ok {
		t.Fatalf("server output = %T, want *bytes.Buffer", server.out)
	}

	if err := bus.Emit(&ext.Event{
		Type: ext.EventGuardTriggered,
		Guard: &ext.GuardReport{
			Reason: "stall", Action: "stop", Turns: 5, StopReason: "stalled",
			Message: "no progress",
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := bus.Emit(&ext.Event{Type: ext.EventAgentSettled, StopReason: "stalled"}); err != nil {
		t.Fatal(err)
	}

	var guard, settled map[string]any
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("record %q: %v", line, err)
		}
		switch record["type"] {
		case "guard_triggered":
			guard = record
		case "agent_settled":
			settled = record
		}
	}
	if guard == nil {
		t.Fatalf("no guard_triggered record in %s", out.String())
	}
	data, ok := guard["data"].(map[string]any)
	if !ok {
		t.Fatalf("guard data = %#v", guard["data"])
	}
	payload, ok := data["guard"].(map[string]any)
	if !ok {
		t.Fatalf("guard payload = %#v", data["guard"])
	}
	if payload["reason"] != "stall" || payload["action"] != "stop" || payload["turns"] != float64(5) {
		t.Errorf("payload = %#v", payload)
	}
	if settled == nil {
		t.Fatal("no agent_settled record")
	}
	settledData, ok := settled["data"].(map[string]any)
	if !ok || settledData["stopReason"] != "stalled" {
		t.Errorf("settled data = %#v", settled["data"])
	}
}
