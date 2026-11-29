package eval

import (
	"strings"
	"testing"
)

func TestParseStreamCountsGuardAndStopReason(t *testing.T) {
	stats := parseStream([]byte(strings.Join([]string{
		`{"type":"guard_triggered","guard":{"reason":"repeat","action":"remind","tool":"read","count":3}}`,
		`{"type":"guard_triggered","guard":{"reason":"repeat","action":"stop","tool":"read","count":4,"stopReason":"loop"}}`,
		`{"type":"agent_settled","stopReason":"loop"}`,
	}, "\n")))
	if stats.GuardReminders != 1 || stats.GuardStops != 1 {
		t.Fatalf("guard counts = %d/%d", stats.GuardReminders, stats.GuardStops)
	}
	if stats.StopReason != "loop" {
		t.Fatalf("stop reason = %q", stats.StopReason)
	}
	if !stats.Settled {
		t.Error("the settled record was not seen")
	}
}
