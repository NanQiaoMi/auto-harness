package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/tools"
)

// rateLimitBody is the shape the real gateway returned during the eval.
const rateLimitBody = `{"error":{"type":"rate_limit_error","message":"Rate limit exceeded. Please try again later."}}`

func writeRateLimited(w http.ResponseWriter, retryAfter string) {
	if retryAfter != "" {
		w.Header().Set("Retry-After", retryAfter)
	}
	w.WriteHeader(http.StatusTooManyRequests)
	io.WriteString(w, rateLimitBody)
}

// writeOpenAIStream answers with a complete one-message SSE stream.
func writeOpenAIStream(w http.ResponseWriter, chunks ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	for _, chunk := range chunks {
		fmt.Fprintf(w, "data: %s\n\n", chunk)
	}
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}

func newRateLimitAgent(t *testing.T, provider llm.Provider, cfg Config) (*Agent, *ext.Bus) {
	t.Helper()
	bus := ext.NewBus()
	cfg.Provider = provider
	cfg.Model = "test-model"
	return New(cfg, bus, tools.NewRegistry()), bus
}

// TestIsRateLimitClassification pins which failures get the patient
// policy, including the two messages the real gateway produced.
func TestIsRateLimitClassification(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"status text", errors.New("429 Too Many Requests"), true},
		{"body message", errors.New("Rate limit exceeded. Please try again later."), true},
		{"concurrency", errors.New("Your workspace has reached the concurrency limit for this model (current limit: 20)"), true},
		{"typed 429", &llm.HTTPError{Provider: "openai", StatusCode: http.StatusTooManyRequests, Status: "429 Too Many Requests"}, true},
		// A non-retryable reason wins over the 429 wording.
		{"quota in a 429", errors.New("429 rate limited: insufficient_quota"), false},
		{"server error", errors.New("503 service unavailable"), false},
		{"cancelled", context.Canceled, false},
	}
	for _, c := range cases {
		if got := isRateLimit(c.err); got != c.want {
			t.Errorf("%s: isRateLimit(%v) = %v, want %v", c.name, c.err, got, c.want)
		}
	}
}

// TestRateLimitRetryHonoursRetryAfter covers the eval failure this change
// exists for: one 429 with Retry-After, then a normal answer.
func TestRateLimitRetryHonoursRetryAfter(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			writeRateLimited(w, "1")
			return
		}
		writeOpenAIStream(w,
			`{"choices":[{"delta":{"content":"done"}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
			"[DONE]",
		)
	}))
	defer srv.Close()

	ag, _ := newRateLimitAgent(t, llm.NewOpenAIProvider("k", srv.URL), Config{
		MaxTurns:                2,
		MaxRetries:              3,
		RetryBaseDelay:          time.Millisecond,
		RetryMaxDelay:           5 * time.Second,
		RateLimitRetries:        3,
		RateLimitRetryBaseDelay: time.Millisecond,
		RateLimitRetryBudget:    10 * time.Second,
	})

	start := time.Now()
	res, err := ag.Run(context.Background(), "hi")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Final != "done" {
		t.Errorf("Final = %q, want done", res.Final)
	}
	if got := calls.Load(); got != 2 {
		t.Errorf("provider calls = %d, want 2", got)
	}
	// The wait must follow Retry-After (1s), not the 1ms ordinary base.
	if elapsed < 900*time.Millisecond {
		t.Errorf("elapsed = %v, want about Retry-After (1s)", elapsed)
	}
	if elapsed > 5*time.Second {
		t.Errorf("elapsed = %v, want the wait capped near Retry-After", elapsed)
	}
}

// TestRateLimitRetryGivesUpAfterConfiguredAttempts pins the attempt count
// and keeps it visible in the error.
func TestRateLimitRetryGivesUpAfterConfiguredAttempts(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeRateLimited(w, "")
	}))
	defer srv.Close()

	ag, bus := newRateLimitAgent(t, llm.NewOpenAIProvider("k", srv.URL), Config{
		MaxTurns:                2,
		MaxRetries:              3,
		RetryBaseDelay:          time.Millisecond,
		RetryMaxDelay:           10 * time.Millisecond,
		RateLimitRetries:        2,
		RateLimitRetryBaseDelay: time.Millisecond,
		RateLimitRetryBudget:    time.Second,
	})

	var retries []*ext.Event
	bus.On(ext.EventRetry, func(e *ext.Event) error {
		retries = append(retries, e)
		return nil
	})

	_, err := ag.Run(context.Background(), "hi")
	if err == nil {
		t.Fatal("Run succeeded, want throttling to surface")
	}
	if got := calls.Load(); got != 3 {
		t.Errorf("provider calls = %d, want 3 (one attempt + two retries)", got)
	}
	if len(retries) != 2 {
		t.Fatalf("retry events = %d, want 2", len(retries))
	}
	for i, e := range retries {
		if e.Data["kind"] != "rate_limit" {
			t.Errorf("retry %d kind = %v, want rate_limit", i, e.Data["kind"])
		}
		if got, _ := e.Data["maxAttempts"].(int); got != 2 {
			t.Errorf("retry %d maxAttempts = %v, want 2", i, e.Data["maxAttempts"])
		}
	}
	if !strings.Contains(err.Error(), "gave up after 3 attempts") {
		t.Errorf("error = %q, want the attempt count", err)
	}
	if !strings.Contains(err.Error(), "429") {
		t.Errorf("error = %q, want the provider status", err)
	}
}

// TestRateLimitRetriesOutlastTransientRetries shows the two budgets are
// separate: a 429 gets all RateLimitRetries while a 500 stops at
// MaxRetries.
func TestRateLimitRetriesOutlastTransientRetries(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		body      string
		wantCalls int32
	}{
		{"rate limit", http.StatusTooManyRequests, rateLimitBody, 4},
		{"server error", http.StatusInternalServerError, "internal server error", 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(c.status)
				io.WriteString(w, c.body)
			}))
			defer srv.Close()

			ag, _ := newRateLimitAgent(t, llm.NewOpenAIProvider("k", srv.URL), Config{
				MaxTurns:                2,
				MaxRetries:              1,
				RetryBaseDelay:          time.Millisecond,
				RetryMaxDelay:           10 * time.Millisecond,
				RateLimitRetries:        3,
				RateLimitRetryBaseDelay: time.Millisecond,
				RateLimitRetryBudget:    time.Second,
			})
			if _, err := ag.Run(context.Background(), "hi"); err == nil {
				t.Fatal("Run succeeded, want the failure to surface")
			}
			if got := calls.Load(); got != c.wantCalls {
				t.Errorf("provider calls = %d, want %d", got, c.wantCalls)
			}
		})
	}
}

// TestRateLimitRetryBudgetBoundsTotalWait checks the total ceiling: with
// a 1s Retry-After and a 1.5s budget the run waits at most 1.5s across
// attempts, then reports the budget instead of sleeping again.
func TestRateLimitRetryBudgetBoundsTotalWait(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeRateLimited(w, "1")
	}))
	defer srv.Close()

	ag, _ := newRateLimitAgent(t, llm.NewOpenAIProvider("k", srv.URL), Config{
		MaxTurns:                2,
		MaxRetries:              3,
		RetryBaseDelay:          time.Millisecond,
		RetryMaxDelay:           5 * time.Second,
		RateLimitRetries:        10,
		RateLimitRetryBaseDelay: time.Millisecond,
		RateLimitRetryBudget:    1500 * time.Millisecond,
	})

	start := time.Now()
	_, err := ag.Run(context.Background(), "hi")
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("Run succeeded, want the budget failure to surface")
	}
	if got := calls.Load(); got != 3 {
		t.Errorf("provider calls = %d, want 3 (1s then 0.5s of waiting)", got)
	}
	if !strings.Contains(err.Error(), "retry budget") {
		t.Errorf("error = %q, want the budget reason", err)
	}
	if elapsed < time.Second || elapsed > 4*time.Second {
		t.Errorf("elapsed = %v, want about the 1.5s budget", elapsed)
	}
}

// TestRateLimitRetryStopsOnContextCancel keeps the context as the final
// word: a long wait ends as soon as the caller cancels.
func TestRateLimitRetryStopsOnContextCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeRateLimited(w, "")
	}))
	defer srv.Close()

	ag, bus := newRateLimitAgent(t, llm.NewOpenAIProvider("k", srv.URL), Config{
		MaxTurns:                2,
		MaxRetries:              3,
		RetryBaseDelay:          time.Millisecond,
		RetryMaxDelay:           time.Hour,
		RateLimitRetries:        5,
		RateLimitRetryBaseDelay: time.Hour,
		RateLimitRetryBudget:    time.Hour,
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bus.On(ext.EventRetry, func(e *ext.Event) error {
		cancel()
		return nil
	})

	done := make(chan error, 1)
	go func() {
		_, err := ag.Run(ctx, "hi")
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Run succeeded, want cancellation")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after the context was cancelled")
	}
}
