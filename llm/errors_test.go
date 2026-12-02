package llm

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestParseRetryAfterDelaySeconds(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	cases := []struct {
		value string
		want  time.Duration
	}{
		{"120", 120 * time.Second},
		{" 3 ", 3 * time.Second},
		{"1.5", 1500 * time.Millisecond},
		// A zero or negative delay says "retry now", which is no hint.
		{"0", 0},
		{"-5", 0},
		{"", 0},
		{"not a delay or a date", 0},
	}
	for _, c := range cases {
		if got := ParseRetryAfter(c.value, now); got != c.want {
			t.Errorf("ParseRetryAfter(%q) = %v, want %v", c.value, got, c.want)
		}
	}
}

func TestParseRetryAfterHTTPDate(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	future := now.Add(90 * time.Second).Format(http.TimeFormat)
	if got := ParseRetryAfter(future, now); got != 90*time.Second {
		t.Errorf("ParseRetryAfter(%q) = %v, want 90s", future, got)
	}
	// A date that has already passed is no hint at all.
	past := now.Add(-time.Minute).Format(http.TimeFormat)
	if got := ParseRetryAfter(past, now); got != 0 {
		t.Errorf("ParseRetryAfter(%q) = %v, want 0", past, got)
	}
}

func TestOpenAIHTTPErrorCarriesRetryAfter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "2")
		http.Error(w, `{"error":{"type":"rate_limit_error","message":"Rate limit exceeded."}}`, http.StatusTooManyRequests)
	}))
	defer srv.Close()

	p := NewOpenAIProvider("k", srv.URL)
	_, err := p.Chat(context.Background(), ChatRequest{Model: "m"})
	if err == nil {
		t.Fatal("Chat succeeded, want a 429")
	}
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) {
		t.Fatalf("err = %T %v, want *HTTPError", err, err)
	}
	if httpErr.StatusCode != http.StatusTooManyRequests || !httpErr.IsRateLimit() {
		t.Errorf("status = %d, IsRateLimit = %v", httpErr.StatusCode, httpErr.IsRateLimit())
	}
	if httpErr.RetryAfter != 2*time.Second {
		t.Errorf("RetryAfter = %v, want 2s", httpErr.RetryAfter)
	}
	if !strings.Contains(err.Error(), "openai: 429") || !strings.Contains(err.Error(), "Rate limit exceeded") {
		t.Errorf("error = %q, want provider, status and body", err)
	}
}

func TestAnthropicHTTPErrorCarriesRetryAfterDate(t *testing.T) {
	wait := 3 * time.Second
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", time.Now().Add(wait).UTC().Format(http.TimeFormat))
		w.WriteHeader(http.StatusTooManyRequests)
		w.Write([]byte(`{"type":"error","error":{"type":"rate_limit_error"}}`))
	}))
	defer srv.Close()

	p := NewAnthropicProvider("k", srv.URL)
	_, err := p.Chat(context.Background(), ChatRequest{Model: "m"})
	if err == nil {
		t.Fatal("Chat succeeded, want a 429")
	}
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) {
		t.Fatalf("err = %T %v, want *HTTPError", err, err)
	}
	// The date has one-second resolution, so allow for the rounding.
	if httpErr.RetryAfter <= time.Second || httpErr.RetryAfter > wait {
		t.Errorf("RetryAfter = %v, want about %v", httpErr.RetryAfter, wait)
	}
	if !strings.Contains(err.Error(), "anthropic: 429") {
		t.Errorf("error = %q, want the anthropic status", err)
	}
}

func TestHTTPErrorWithoutRetryAfter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	p := NewOpenAIProvider("k", srv.URL)
	_, err := p.Chat(context.Background(), ChatRequest{Model: "m"})
	if err == nil {
		t.Fatal("Chat succeeded, want a 500")
	}
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) {
		t.Fatalf("err = %T %v, want *HTTPError", err, err)
	}
	if httpErr.RetryAfter != 0 {
		t.Errorf("RetryAfter = %v, want 0 without a header", httpErr.RetryAfter)
	}
	if httpErr.IsRateLimit() {
		t.Error("a 500 reported as a rate limit")
	}
}
