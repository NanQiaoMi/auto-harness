package contextmgr

import (
	"context"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/llm"
)

func joinContents(messages []llm.Message) string {
	var b strings.Builder
	for _, m := range messages {
		b.WriteString(m.Content)
		b.WriteByte('\n')
	}
	return b.String()
}

func incrementalOptions() Options {
	opts := testOptions()
	opts.CompactAt = 0.4
	opts.KeepRecentMessages = 1
	opts.KeepRecentTokens = 100
	return opts
}

func TestIncrementalSummaryMergesPreviousCapsuleInOneCall(t *testing.T) {
	summarizer := &recordingSummarizer{}
	m := NewManager(incrementalOptions(), nil, summarizer, nil)

	old := "OLD CAPSULE: decision=use Redis, file=internal/cache.go\n" + strings.Repeat("old detail\n", 900)
	state := "<todo_state>\nPlan: 1/2 done\n[x] t1 read\n[ ] t2 fix\n</todo_state>"
	input := copyInput([]llm.Message{
		SummaryMessage(old),
		{Role: llm.RoleAssistant, Content: "new detail: the bug is in the offset calculation"},
		{Role: llm.RoleUser, Content: "continue"},
	})
	input.State = state

	res, err := m.Build(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Compacted {
		t.Fatal("the fixture did not trigger compaction")
	}
	if len(summarizer.calls) != 1 {
		t.Fatalf("summarizer calls = %d, want one incremental merge call", len(summarizer.calls))
	}
	sent := joinContents(summarizer.calls[0])
	if !strings.Contains(sent, "OLD CAPSULE") {
		t.Fatal("the previous capsule was not carried into the merge")
	}
	if !strings.Contains(sent, "offset calculation") {
		t.Fatal("the new transcript was not passed to the summarizer")
	}
	if !strings.Contains(sent, "Current plan state") || !strings.Contains(sent, "t2 fix") {
		t.Fatalf("the plan state was not sent to the summarizer:\n%s", sent)
	}
	if !strings.Contains(res.Summary, "Plan state at compaction") || !strings.Contains(res.Summary, "t2 fix") {
		t.Fatalf("the capsule did not keep the plan state:\n%s", res.Summary)
	}
}

func TestIncrementalSummaryReplacesOldStateSnapshot(t *testing.T) {
	summarizer := &recordingSummarizer{}
	m := NewManager(incrementalOptions(), nil, summarizer, nil)

	old := "OLD CAPSULE: keep this decision" + capsuleStateHeading + "<todo_state>OLD STATE</todo_state>"
	state := "<todo_state>NEW STATE</todo_state>"
	input := copyInput([]llm.Message{
		SummaryMessage(old),
		{Role: llm.RoleAssistant, Content: "more work\n" + strings.Repeat("x", 9000)},
		{Role: llm.RoleUser, Content: "continue"},
	})
	input.State = state

	res, err := m.Build(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Compacted {
		t.Fatal("the fixture did not trigger compaction")
	}
	sent := joinContents(summarizer.calls[0])
	if strings.Contains(sent, "OLD STATE") {
		t.Fatal("the stale state snapshot was sent back to the summarizer")
	}
	if !strings.Contains(sent, "keep this decision") {
		t.Fatal("stripping the state snapshot removed the capsule body")
	}
	if strings.Contains(res.Summary, "OLD STATE") {
		t.Fatalf("the new capsule kept the stale state:\n%s", res.Summary)
	}
	if !strings.Contains(res.Summary, "NEW STATE") {
		t.Fatalf("the new capsule lost the current state:\n%s", res.Summary)
	}
}

func TestSummaryInjectsStateWhenNoPreviousCapsule(t *testing.T) {
	summarizer := &recordingSummarizer{}
	m := NewManager(testOptions(), nil, summarizer, nil)
	input := copyInput(conversation(10, 600))
	input.State = "<todo_state>step 3 of 5</todo_state>"

	res, err := m.Build(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Compacted {
		t.Fatal("the fixture did not trigger compaction")
	}
	if len(summarizer.calls) == 0 {
		t.Fatal("the summarizer did not run")
	}
	found := false
	for _, call := range summarizer.calls {
		if strings.Contains(joinContents(call), "step 3 of 5") {
			found = true
		}
	}
	if !found {
		t.Fatal("no summarizer call carried the plan state")
	}
	if !strings.Contains(res.Summary, "step 3 of 5") {
		t.Fatalf("the capsule did not keep the plan state:\n%s", res.Summary)
	}
}

func TestIncrementalSummaryMergesMultipleNewChunks(t *testing.T) {
	summarizer := &recordingSummarizer{}
	m := NewManager(testOptions(), nil, summarizer, nil)

	old := "OLD CAPSULE: architecture decision stays"
	messages := []llm.Message{SummaryMessage(old)}
	messages = append(messages, conversation(12, 600)...)
	messages = append(messages, llm.Message{Role: llm.RoleUser, Content: "continue"})
	input := copyInput(messages)
	input.State = "<todo_state>keep going</todo_state>"

	res, err := m.Build(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Compacted {
		t.Fatal("the fixture did not trigger compaction")
	}
	if len(summarizer.calls) < 2 {
		t.Fatalf("summarizer calls = %d, want chunk summaries plus a merge", len(summarizer.calls))
	}
	found := false
	for _, call := range summarizer.calls {
		text := joinContents(call)
		if strings.Contains(text, "Partial context summary 1 (older)") && strings.Contains(text, "OLD CAPSULE") {
			found = true
		}
	}
	if !found {
		t.Fatal("the old capsule was not merged with the new chunks")
	}
	if !strings.Contains(res.Summary, "keep going") {
		t.Fatalf("the merged capsule lost the plan state:\n%s", res.Summary)
	}
}
