package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func openAIUsageServer(t *testing.T, usage string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, `data: {"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`+"\n\n")
		io.WriteString(w, `data: {"choices":[],"usage":`+usage+`}`+"\n\n")
		io.WriteString(w, "data: [DONE]\n\n")
	}))
}

func collectOpenAIUsage(t *testing.T, srv *httptest.Server, req ChatRequest) Usage {
	t.Helper()
	p := NewOpenAIProvider("k", srv.URL)
	stream, err := p.Chat(context.Background(), req)
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	defer stream.Close()
	_, usage, err := Collect(stream, nil)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	return usage
}

func TestOpenAIPromptCacheKey(t *testing.T) {
	var got openAIRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	p := NewOpenAIProvider("k", srv.URL)
	stream, err := p.Chat(context.Background(), ChatRequest{
		Model:       "gpt-5.2",
		PromptCache: &PromptCacheOptions{Enabled: true, Key: "session-42"},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	stream.Close()
	if got.PromptCacheKey != "session-42" {
		t.Fatalf("prompt_cache_key = %q", got.PromptCacheKey)
	}
}

func TestOpenAICachedTokensAreExcludedFromInput(t *testing.T) {
	srv := openAIUsageServer(t,
		`{"prompt_tokens":100,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":60}}`)
	defer srv.Close()

	usage := collectOpenAIUsage(t, srv, ChatRequest{Model: "gpt-5.2"})
	want := Usage{InputTokens: 40, OutputTokens: 5, CacheReadTokens: 60}
	if usage != want {
		t.Fatalf("usage = %+v, want %+v", usage, want)
	}
}

func TestOpenAIDeepSeekCacheFields(t *testing.T) {
	srv := openAIUsageServer(t,
		`{"prompt_tokens":100,"completion_tokens":5,"prompt_cache_hit_tokens":70,"prompt_cache_miss_tokens":30}`)
	defer srv.Close()

	usage := collectOpenAIUsage(t, srv, ChatRequest{Model: "deepseek-chat"})
	want := Usage{InputTokens: 30, OutputTokens: 5, CacheReadTokens: 70}
	if usage != want {
		t.Fatalf("usage = %+v, want %+v", usage, want)
	}
}

func TestOpenAICacheAllHitWithZeroMiss(t *testing.T) {
	srv := openAIUsageServer(t,
		`{"prompt_tokens":100,"completion_tokens":5,"prompt_cache_hit_tokens":100,"prompt_cache_miss_tokens":0}`)
	defer srv.Close()

	usage := collectOpenAIUsage(t, srv, ChatRequest{Model: "deepseek-chat"})
	if usage.InputTokens != 0 || usage.CacheReadTokens != 100 {
		t.Fatalf("usage = %+v, want all 100 tokens cached", usage)
	}
}
