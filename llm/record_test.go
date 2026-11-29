package llm

import (
	"context"
	"io"
	"path/filepath"
	"testing"
)

type fakeStream struct {
	events []StreamEvent
	index  int
}

func (s *fakeStream) Recv() (StreamEvent, error) {
	if s.index >= len(s.events) {
		return StreamEvent{}, io.EOF
	}
	event := s.events[s.index]
	s.index++
	return event, nil
}

func (s *fakeStream) Close() error { return nil }

type fakeProvider struct {
	events []StreamEvent
	reqs   []ChatRequest
}

func (p *fakeProvider) Name() string { return "fake" }

func (p *fakeProvider) Chat(ctx context.Context, req ChatRequest) (Stream, error) {
	p.reqs = append(p.reqs, req)
	return &fakeStream{events: append([]StreamEvent(nil), p.events...)}, nil
}

func testRequest() ChatRequest {
	return ChatRequest{
		Model:  "test-model",
		System: "be useful",
		Messages: []Message{
			{Role: RoleUser, Content: "hello"},
		},
		Tools: []ToolDefinition{{
			Name:        "echo",
			Description: "echo text",
			Parameters: map[string]any{
				"type":       "object",
				"properties": map[string]any{"text": map[string]any{"type": "string"}},
			},
		}},
	}
}

func testEvents() []StreamEvent {
	return []StreamEvent{
		{Type: EventTextDelta, Text: "hel"},
		{Type: EventTextDelta, Text: "lo"},
		{
			Type:       EventDone,
			Message:    &Message{Role: RoleAssistant, Content: "hello"},
			StopReason: "end_turn",
			Usage:      Usage{InputTokens: 11, OutputTokens: 2, CacheReadTokens: 3, CacheWriteTokens: 4},
		},
	}
}

func TestRecordReplayRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "record.jsonl")
	recorder, err := NewRecorder(path)
	if err != nil {
		t.Fatal(err)
	}
	provider := &fakeProvider{events: testEvents()}
	stream, err := recorder.Wrap(provider).Chat(context.Background(), testRequest())
	if err != nil {
		t.Fatal(err)
	}
	message, usage, err := Collect(stream, nil)
	if err != nil {
		t.Fatal(err)
	}
	if message == nil || message.Content != "hello" {
		t.Fatalf("recorded message = %+v", message)
	}
	if err := recorder.Close(); err != nil {
		t.Fatal(err)
	}

	replay, err := LoadReplay(path)
	if err != nil {
		t.Fatal(err)
	}
	if replay.Records() != 1 {
		t.Fatalf("records = %d, want 1", replay.Records())
	}
	replayed, err := replay.Chat(context.Background(), testRequest())
	if err != nil {
		t.Fatal(err)
	}
	message2, usage2, err := Collect(replayed, nil)
	if err != nil {
		t.Fatal(err)
	}
	if message2 == nil || message2.Content != message.Content {
		t.Fatalf("replayed message = %+v, want %+v", message2, message)
	}
	if usage2 != usage {
		t.Fatalf("replayed usage = %+v, want %+v", usage2, usage)
	}
}

func TestReplayServesRepeatedExchangesInOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "record.jsonl")
	recorder, err := NewRecorder(path)
	if err != nil {
		t.Fatal(err)
	}
	wrapped := recorder.Wrap(&fakeProvider{events: testEvents()})
	for i := 0; i < 2; i++ {
		stream, err := wrapped.Chat(context.Background(), testRequest())
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := Collect(stream, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := recorder.Close(); err != nil {
		t.Fatal(err)
	}

	replay, err := LoadReplay(path)
	if err != nil {
		t.Fatal(err)
	}
	// The first two calls succeed; the third has no recording left.
	for i := 0; i < 2; i++ {
		stream, err := replay.Chat(context.Background(), testRequest())
		if err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
		if _, _, err := Collect(stream, nil); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	if _, err := replay.Chat(context.Background(), testRequest()); err == nil {
		t.Fatal("want an error when the recording is exhausted")
	}
}

func TestReplayRejectsUnknownRequest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "record.jsonl")
	recorder, err := NewRecorder(path)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := recorder.Wrap(&fakeProvider{events: testEvents()}).Chat(context.Background(), testRequest())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := Collect(stream, nil); err != nil {
		t.Fatal(err)
	}
	if err := recorder.Close(); err != nil {
		t.Fatal(err)
	}
	replay, err := LoadReplay(path)
	if err != nil {
		t.Fatal(err)
	}
	other := testRequest()
	other.Messages[0].Content = "different"
	if _, err := replay.Chat(context.Background(), other); err == nil {
		t.Fatal("want an error for an unrecorded request")
	}
}

func TestHashRequestIsStableAcrossMapOrder(t *testing.T) {
	first := testRequest()
	second := testRequest()
	// Rebuild the map in a different insertion order.
	second.Tools[0].Parameters = map[string]any{
		"properties": map[string]any{"text": map[string]any{"type": "string"}},
		"type":       "object",
	}
	if HashRequest(first) != HashRequest(second) {
		t.Fatal("hash depends on map order")
	}
}

func TestRegistryProviderWrapperCoversBuilds(t *testing.T) {
	registry := NewRegistry()
	if err := registry.RegisterProvider(ProviderConfig{Name: "openai", Protocol: "openai", APIKey: "k"}); err != nil {
		t.Fatal(err)
	}
	registry.SetFactory(func(c ProviderConfig) (Provider, error) {
		return &fakeProvider{}, nil
	})
	wrapped := 0
	registry.SetProviderWrapper(func(p Provider) Provider {
		wrapped++
		return p
	})
	if _, err := registry.ProviderFor("some-model", "openai"); err != nil {
		t.Fatal(err)
	}
	if wrapped != 1 {
		t.Fatalf("wrapper calls = %d, want 1", wrapped)
	}
}
