package memory

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/contextmgr"
	"github.com/NanQiaoMi/auto-harness/llm"
)

type extractStream struct {
	msg  llm.Message
	sent bool
}

func (s *extractStream) Recv() (llm.StreamEvent, error) {
	if s.sent {
		return llm.StreamEvent{}, io.EOF
	}
	s.sent = true
	msg := s.msg
	return llm.StreamEvent{Type: llm.EventDone, Message: &msg}, nil
}

func (s *extractStream) Close() error { return nil }

type extractProvider struct {
	content  string
	requests []llm.ChatRequest
}

func (p *extractProvider) Name() string { return "fake" }

func (p *extractProvider) Chat(ctx context.Context, req llm.ChatRequest) (llm.Stream, error) {
	p.requests = append(p.requests, req)
	return &extractStream{msg: llm.Message{Content: p.content}}, nil
}

func TestNotesFromItemsFiltersAndCaps(t *testing.T) {
	items := []extractedItem{
		{Scope: "project", Kind: "decision", Text: "Use pnpm, not npm."},
		{Scope: "user", Kind: "preference", Text: "User prefers concise Chinese replies.", Tags: []string{"style"}},
		{Scope: "session", Kind: "fact", Text: "session notes are not extracted"},
		{Scope: "project", Kind: "rumor", Text: "unknown kind"},
		{Scope: "user", Kind: "fact", Text: "api_key = " + strings.Repeat("x", 16)},
		{Scope: "project", Kind: "decision", Text: "  use  PNPM, not npm. "},
		{Scope: "project", Kind: "lesson", Text: "Integration tests need the docker daemon."},
	}
	notes := notesFromItems(items, testNow)
	if len(notes) != 3 {
		t.Fatalf("notes = %+v", notes)
	}
	if notes[0].Text != "Use pnpm, not npm." || notes[0].Scope != ScopeProject {
		t.Fatalf("first note = %+v", notes[0])
	}
	if notes[1].Scope != ScopeUser || notes[1].Kind != KindPreference || len(notes[1].Tags) != 1 {
		t.Fatalf("second note = %+v", notes[1])
	}
	if notes[2].Kind != KindLesson {
		t.Fatalf("third note = %+v", notes[2])
	}
	if notes[0].Source != "extraction" {
		t.Fatalf("source = %q", notes[0].Source)
	}
}

func TestExtractReadsOnlyUserAndAssistantText(t *testing.T) {
	provider := &extractProvider{content: `{"items":[
		{"scope":"project","kind":"decision","text":"Use pnpm, not npm."},
		{"scope":"user","kind":"preference","text":"User prefers concise Chinese replies."}
	]}`}
	messages := []llm.Message{
		{Role: llm.RoleUser, Content: "We settled on pnpm for this repo."},
		{Role: llm.RoleAssistant, Content: "Understood; I will not use npm."},
		{Role: llm.RoleTool, Content: "TOOL OUTPUT SHOULD NOT BE READ"},
	}
	notes, err := Extract(context.Background(), provider, "utility", messages)
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 2 {
		t.Fatalf("notes = %+v", notes)
	}
	if len(provider.requests) != 1 {
		t.Fatalf("requests = %d", len(provider.requests))
	}
	request := provider.requests[0]
	if len(request.Messages) == 0 || !strings.Contains(request.Messages[0].Content, "User: We settled on pnpm") {
		t.Fatalf("transcript = %+v", request.Messages)
	}
	if strings.Contains(request.Messages[0].Content, "TOOL OUTPUT") {
		t.Fatal("tool output was sent to the extractor")
	}
	if request.ResponseSchema == nil || request.ResponseSchema.Name != "memory_notes" {
		t.Fatalf("schema = %+v", request.ResponseSchema)
	}
}

func TestExtractSkipsWithoutUserOrAssistantText(t *testing.T) {
	provider := &extractProvider{content: `{"items":[]}`}
	notes, err := Extract(context.Background(), provider, "utility", []llm.Message{
		{Role: llm.RoleTool, Content: "only tool output"},
		{Role: llm.RoleUser, Content: "   "},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 0 {
		t.Fatalf("notes = %+v", notes)
	}
	if len(provider.requests) != 0 {
		t.Fatal("an empty conversation still called the model")
	}
}

func TestTranscriptSkipsCompactionSummary(t *testing.T) {
	text := Transcript([]llm.Message{
		{Role: llm.RoleUser, Content: contextmgr.SummaryPrefix + "old capsule text"},
		{Role: llm.RoleUser, Content: "new request"},
	}, 0)
	if strings.Contains(text, "old capsule text") {
		t.Fatalf("capsule leaked into transcript: %q", text)
	}
	if !strings.Contains(text, "User: new request") {
		t.Fatalf("transcript = %q", text)
	}
}

func TestTranscriptKeepsTail(t *testing.T) {
	long := strings.Repeat("a", 100) + "TAIL"
	text := Transcript([]llm.Message{
		{Role: llm.RoleUser, Content: long},
	}, 10)
	if text != "aaaaaaTAIL" && !strings.HasSuffix(text, "TAIL") {
		t.Fatalf("transcript = %q", text)
	}
	if len([]rune(text)) > 10 {
		t.Fatalf("transcript length = %d", len([]rune(text)))
	}
}
