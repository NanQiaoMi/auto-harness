package jsonout

import (
	"bytes"
	"testing"

	"github.com/NanQiaoMi/auto-harness/ext"
)

func TestGuardTriggeredRecord(t *testing.T) {
	var out bytes.Buffer
	writer := NewWriter(&out)
	writer.emit(&ext.Event{
		Type: ext.EventGuardTriggered,
		Guard: &ext.GuardReport{
			Reason: "repeat", Action: "remind", Tool: "read", Count: 3,
			Message: "repeated the read call 3 times",
		},
	})

	parsed := records(t, &out)
	if len(parsed) != 1 || parsed[0]["type"] != EventGuardTriggered {
		t.Fatalf("records = %#v", parsed)
	}
	guard, ok := parsed[0]["guard"].(map[string]any)
	if !ok {
		t.Fatalf("guard = %#v", parsed[0]["guard"])
	}
	if guard["reason"] != "repeat" || guard["action"] != "remind" || guard["tool"] != "read" || guard["count"] != float64(3) {
		t.Errorf("guard = %#v", guard)
	}
}

func TestSettledRecordCarriesStopReason(t *testing.T) {
	var out bytes.Buffer
	writer := NewWriter(&out)
	writer.emit(&ext.Event{Type: ext.EventAgentSettled, StopReason: "stalled"})

	parsed := records(t, &out)
	if len(parsed) != 1 {
		t.Fatalf("records = %#v", parsed)
	}
	if parsed[0]["stopReason"] != "stalled" {
		t.Errorf("stopReason = %v", parsed[0]["stopReason"])
	}
}
