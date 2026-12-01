package traceview

import (
	"strings"
	"testing"
)

const fixture = `{"type":"session","timestamp":"2026-12-01T03:00:00.000Z","id":"s1","cwd":"/work"}
{"type":"agent_start"}
{"type":"tool_execution_start","tool":"read"}
{"type":"tool_execution_end","tool":"read","result":{"is_error":false}}
{"type":"message_update","delta":"hello world"}
{"type":"agent_settled","aborted":false}
`

func TestParseRecords(t *testing.T) {
	records, err := Parse(strings.NewReader(fixture))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(records) != 6 {
		t.Fatalf("records = %d", len(records))
	}
	if records[0].Type != "session" || records[0].At == "" {
		t.Fatalf("first = %+v", records[0])
	}
	if !strings.Contains(records[0].Summary, "cwd=/work") {
		t.Fatalf("session summary = %q", records[0].Summary)
	}
	if records[2].Type != "tool_execution_start" || records[2].Summary != "read" {
		t.Fatalf("tool = %+v", records[2])
	}
	if !strings.Contains(records[4].Summary, "hello world") {
		t.Fatalf("delta summary = %q", records[4].Summary)
	}
	if records[5].Summary != "run settled" {
		t.Fatalf("settle summary = %q", records[5].Summary)
	}
}

func TestParseKeepsUnparsedLines(t *testing.T) {
	records, err := Parse(strings.NewReader("{\"type\":\"agent_start\"}\nnot json\n"))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(records) != 2 || records[1].Type != "unparsed" {
		t.Fatalf("records = %+v", records)
	}
	if !strings.Contains(records[1].Summary, "not json") {
		t.Fatalf("summary = %q", records[1].Summary)
	}
}

func TestRenderContainsTheTimeline(t *testing.T) {
	records, err := Parse(strings.NewReader(fixture))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	page, err := RenderBytes(records, Options{Title: "run 1", Source: "trace.jsonl"})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	text := string(page)
	for _, want := range []string{
		"<!doctype html>", "<title>run 1</title>", "trace.jsonl",
		`data-type="tool_execution_start"`, "6 records", `id="records"`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("page lacks %q", want)
		}
	}
	// The summary is not pre-rendered server side; the JSON is.
	if !strings.Contains(text, `"summary":"run settled"`) {
		t.Fatalf("the records payload is missing")
	}
}

// TestRenderEscapesThePayload is the injection test: an event can carry model
// output, and the page embeds the records in a script block.
func TestRenderEscapesThePayload(t *testing.T) {
	records, err := Parse(strings.NewReader(
		`{"type":"message_end","message":{"text":"</script><script>alert(1)</script>"}}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	page, err := RenderBytes(records, Options{})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	text := string(page)
	if strings.Contains(text, "</script><script>alert(1)") {
		t.Fatal("the payload can break out of the script block")
	}
	if strings.Count(text, "<script") != 2 {
		t.Fatalf("unexpected script blocks: %d", strings.Count(text, "<script"))
	}
}

func TestRenderEmptyTrace(t *testing.T) {
	page, err := RenderBytes(nil, Options{})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if !strings.Contains(string(page), "0 records") {
		t.Fatalf("page = %s", page)
	}
}

func TestSummariesCoverTheCommonRecords(t *testing.T) {
	cases := map[string]map[string]any{
		"agent_start":        {},
		"agent_end":          {},
		"tool_execution_end": {"tool": "bash", "result": map[string]any{"is_error": true}},
		"compaction":         {},
		"todo_update":        {},
		"verification":       {"status": "failed"},
		"message_end":        {"message": map[string]any{"text": "answer"}},
		"something_else":     {"reason": "why"},
	}
	for recordType, fields := range cases {
		if summary := summarise(recordType, fields); summary == "" {
			t.Fatalf("%s has no summary", recordType)
		}
	}
}
