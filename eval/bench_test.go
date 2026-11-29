package eval

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/NanQiaoMi/auto-harness/jsonout"
)

// benchmarkStream builds a JSONL event stream shaped like a real run.
func benchmarkStream(turns int) []byte {
	var buf bytes.Buffer
	write := func(record jsonout.Record) {
		data, err := json.Marshal(record)
		if err != nil {
			panic(err)
		}
		buf.Write(data)
		buf.WriteByte('\n')
	}
	write(jsonout.Record{Type: "session"})
	for i := 0; i < turns; i++ {
		write(jsonout.Record{Type: "turn_start"})
		write(jsonout.Record{Type: "request_start", Request: &jsonout.Request{
			Provider: "openai",
			Model:    "benchmark-model",
			Tools:    6,
		}})
		write(jsonout.Record{Type: "message_end", Message: &jsonout.Message{
			Role:    "assistant",
			Content: "a short answer from the model",
		}})
		write(jsonout.Record{Type: "tool_execution_start", ToolCall: &jsonout.ToolCall{
			ID:        "call_1",
			Name:      "bash",
			Arguments: `{"command":"go test ./..."}`,
		}})
		write(jsonout.Record{Type: "tool_execution_end", ToolResult: &jsonout.ToolResult{
			Content: "ok   example.com/project",
		}})
		write(jsonout.Record{Type: "turn_end"})
	}
	write(jsonout.Record{Type: "agent_end", Usage: &jsonout.Usage{
		InputTokens: 1000, OutputTokens: 200, CacheReadTokens: 800,
	}})
	write(jsonout.Record{Type: "agent_settled"})
	return buf.Bytes()
}

func BenchmarkParseStream(b *testing.B) {
	data := benchmarkStream(200)
	b.SetBytes(int64(len(data)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		stats := parseStream(data)
		if stats.Turns != 200 || stats.ToolCalls != 200 || !stats.Settled {
			b.Fatalf("parseStream lost events: %+v", stats)
		}
	}
}
