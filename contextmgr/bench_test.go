package contextmgr

import (
	"context"
	"testing"

	"github.com/NanQiaoMi/auto-harness/llm"
)

func benchmarkTools(n int) []llm.ToolDefinition {
	tools := make([]llm.ToolDefinition, 0, n)
	for i := 0; i < n; i++ {
		tools = append(tools, llm.ToolDefinition{
			Name:        "tool_" + string(rune('a'+i)),
			Description: "A tool with a nested schema, so the estimate walks a realistic payload.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path": map[string]any{"type": "string", "description": "the file to act on"},
					"options": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"recursive": map[string]any{"type": "boolean"},
							"depth":     map[string]any{"type": "integer", "minimum": 1},
						},
					},
				},
				"required": []string{"path"},
			},
		})
	}
	return tools
}

func BenchmarkHeuristicEstimatorMessages(b *testing.B) {
	estimator := HeuristicEstimator{}
	messages := conversation(50, 2048)
	b.SetBytes(int64(50 * 2048 * 2))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = estimator.EstimateMessages(messages)
	}
}

func BenchmarkHeuristicEstimatorTools(b *testing.B) {
	estimator := HeuristicEstimator{}
	tools := benchmarkTools(12)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = estimator.EstimateTools(tools)
	}
}

func BenchmarkBuildUnchanged(b *testing.B) {
	summarizer := SummarizerFunc(func(context.Context, []llm.Message, int) (string, error) {
		return "CAPSULE", nil
	})
	manager := NewManager(testOptions(), HeuristicEstimator{}, summarizer, nil)
	in := copyInput(conversation(2, 200))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := manager.Build(context.Background(), in); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkBuildCompaction(b *testing.B) {
	summarizer := SummarizerFunc(func(context.Context, []llm.Message, int) (string, error) {
		return "CAPSULE", nil
	})
	manager := NewManager(testOptions(), HeuristicEstimator{}, summarizer, nil)
	in := copyInput(conversation(20, 2000))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := manager.Build(context.Background(), in); err != nil {
			b.Fatal(err)
		}
	}
}
