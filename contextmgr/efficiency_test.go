package contextmgr

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/llm"
)

// TestContextEfficiencyScenario is the deterministic acceptance check
// for request-level savings: a multi-turn request that repeats the same
// tool output must cost materially fewer tokens once duplicate results
// are sent as references.
func TestContextEfficiencyScenario(t *testing.T) {
	content := strings.Repeat("func example() { /* unchanged body */ }\n", 150)
	messages := []llm.Message{{Role: llm.RoleUser, Content: "audit the code"}}
	for i := 0; i < 12; i++ {
		id := fmt.Sprintf("call-%d", i)
		messages = append(messages,
			toolCallMessage(llm.ToolCall{ID: id, Name: "read"}),
			toolResult(id, content),
		)
	}
	messages = append(messages, llm.Message{Role: llm.RoleAssistant, Content: "done"})

	opts := testOptions()
	opts.ContextWindow = 200000
	opts.MaxOutputTokens = 1000
	m := NewManager(opts, nil, nil, nil)
	res, err := m.Build(context.Background(), copyInput(messages))
	if err != nil {
		t.Fatal(err)
	}
	if res.Compacted {
		t.Fatal("the scenario must exercise dedupe, not compaction")
	}
	if res.Deduped != 11 {
		t.Fatalf("deduped = %d, want 11", res.Deduped)
	}
	if res.TokensBefore <= 0 {
		t.Fatal("no baseline estimate")
	}
	reduction := 1 - float64(res.TokensAfter)/float64(res.TokensBefore)
	t.Logf("dedupe: %d -> %d estimated tokens (%.1f%% lower), %d result(s) referenced",
		res.TokensBefore, res.TokensAfter, reduction*100, res.Deduped)
	if reduction < 0.20 {
		t.Fatalf("request estimate fell only %.1f%% (%d -> %d), want at least 20%%",
			reduction*100, res.TokensBefore, res.TokensAfter)
	}
}
