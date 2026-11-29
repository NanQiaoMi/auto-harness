package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/tools"
)

// errorProvider fails every request before any content is streamed.
type errorProvider struct {
	name  string
	err   error
	calls int
}

func (p *errorProvider) Name() string { return p.name }

func (p *errorProvider) Chat(ctx context.Context, req llm.ChatRequest) (llm.Stream, error) {
	p.calls++
	return nil, p.err
}

func fallbackAgent(t *testing.T, cfg Config, providers map[string]llm.Provider) (*Agent, *ext.Bus) {
	t.Helper()
	bus := ext.NewBus()
	registry := tools.NewRegistry()
	cfg.Resolver = func(model string) (llm.Provider, error) {
		if provider, ok := providers[model]; ok {
			return provider, nil
		}
		return nil, errors.New("no provider for " + model)
	}
	cfg.MaxTurns = 4
	return New(cfg, bus, registry), bus
}

func collectEvents(bus *ext.Bus, eventType ext.EventType) *[]*ext.Event {
	var events []*ext.Event
	bus.On(eventType, func(e *ext.Event) error {
		events = append(events, e)
		return nil
	})
	return &events
}

func TestFallbackCompletesAfterQuotaError(t *testing.T) {
	primary := &errorProvider{name: "primary", err: errors.New("insufficient_quota: quota exceeded")}
	backup := &fakeProvider{responses: []llm.Message{{Content: "from backup"}}}
	ag, bus := fallbackAgent(t, Config{
		Model:      "primary-model",
		Fallbacks:  []string{"backup-model"},
		MaxRetries: -1,
		Health:     llm.NewHealth(),
	}, map[string]llm.Provider{
		"primary-model": primary,
		"backup-model":  backup,
	})
	fallbacks := collectEvents(bus, ext.EventFallback)

	result, err := ag.Run(context.Background(), "hello")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.Final != "from backup" {
		t.Fatalf("final = %q", result.Final)
	}
	if primary.calls != 1 || len(backup.requests) != 1 {
		t.Fatalf("calls: primary=%d backup=%d", primary.calls, len(backup.requests))
	}
	if len(*fallbacks) != 1 {
		t.Fatalf("fallback events = %d, want 1", len(*fallbacks))
	}
	event := (*fallbacks)[0]
	if event.Data["from"] != "primary-model" || event.Data["to"] != "backup-model" {
		t.Fatalf("fallback data = %v", event.Data)
	}
	if event.Data["skipped"] != false {
		t.Fatalf("quota fallback reported as skipped: %v", event.Data)
	}
}

func TestFallbackAfterRunRetryExhausted(t *testing.T) {
	primary := &errorProvider{name: "primary", err: errors.New("503 service unavailable")}
	backup := &fakeProvider{responses: []llm.Message{{Content: "from backup"}}}
	ag, bus := fallbackAgent(t, Config{
		Model:          "primary-model",
		Fallbacks:      []string{"backup-model"},
		MaxRetries:     1,
		RetryBaseDelay: time.Millisecond,
		Health:         llm.NewHealth(),
	}, map[string]llm.Provider{
		"primary-model": primary,
		"backup-model":  backup,
	})
	retries := collectEvents(bus, ext.EventRetry)

	result, err := ag.Run(context.Background(), "hello")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.Final != "from backup" {
		t.Fatalf("final = %q", result.Final)
	}
	if primary.calls != 2 {
		t.Fatalf("primary calls = %d, want one attempt and one retry", primary.calls)
	}
	if len(*retries) != 1 {
		t.Fatalf("retry events = %d, want 1", len(*retries))
	}
}

func TestFallbackRejectsRequestErrors(t *testing.T) {
	primary := &errorProvider{name: "primary", err: errors.New("400 invalid request: bad field")}
	backup := &fakeProvider{responses: []llm.Message{{Content: "should not run"}}}
	ag, _ := fallbackAgent(t, Config{
		Model:      "primary-model",
		Fallbacks:  []string{"backup-model"},
		MaxRetries: -1,
		Health:     llm.NewHealth(),
	}, map[string]llm.Provider{
		"primary-model": primary,
		"backup-model":  backup,
	})

	_, err := ag.Run(context.Background(), "hello")
	if err == nil || !strings.Contains(err.Error(), "invalid request") {
		t.Fatalf("err = %v, want the request error", err)
	}
	if len(backup.requests) != 0 {
		t.Fatalf("backup ran %d time(s) for a request error", len(backup.requests))
	}
}

func TestFallbackSkipsCoolingModel(t *testing.T) {
	primary := &errorProvider{name: "primary", err: errors.New("insufficient_quota")}
	backup := &fakeProvider{responses: []llm.Message{
		{Content: "first"},
		{Content: "second"},
	}}
	health := llm.NewHealth()
	health.SetThreshold(1)
	health.SetCooldown(time.Minute)
	ag, bus := fallbackAgent(t, Config{
		Model:      "primary-model",
		Fallbacks:  []string{"backup-model"},
		MaxRetries: -1,
		Health:     health,
	}, map[string]llm.Provider{
		"primary-model": primary,
		"backup-model":  backup,
	})
	fallbacks := collectEvents(bus, ext.EventFallback)

	if _, err := ag.Run(context.Background(), "one"); err != nil {
		t.Fatal(err)
	}
	if _, err := ag.Run(context.Background(), "two"); err != nil {
		t.Fatal(err)
	}
	if primary.calls != 1 {
		t.Fatalf("primary calls = %d, want 1 (it is cooling down)", primary.calls)
	}
	if len(*fallbacks) != 2 {
		t.Fatalf("fallback events = %d, want 2", len(*fallbacks))
	}
	if skipped, _ := (*fallbacks)[1].Data["skipped"].(bool); !skipped {
		t.Fatalf("second event = %v, want a skip", (*fallbacks)[1].Data)
	}
}

func TestRunStopsAtUSDBudget(t *testing.T) {
	provider := &fakeProvider{responses: []llm.Message{
		{ToolCalls: []llm.ToolCall{{ID: "c1", Name: "echo", Arguments: []byte(`{}`)}}},
		{Content: "done"},
	}}
	ag, _, _ := newTestAgent(t, provider)
	if err := ag.Tools.Register(&tools.Tool{
		Name:       "echo",
		Parameters: map[string]any{"type": "object"},
		Execute: func(ctx context.Context, callID string, args json.RawMessage, onUpdate func(tools.Update)) (tools.Result, error) {
			return tools.Result{Content: "ok"}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	a := ag.Config()
	a.MaxRunUSD = 0.5
	a.CostOf = func(model string, usage llm.Usage) (float64, bool) { return 1.0, true }
	ag.mu.Lock()
	ag.cfg = a
	ag.mu.Unlock()

	result, err := ag.Run(context.Background(), "go")
	if err == nil || !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("err = %v, want ErrBudgetExceeded", err)
	}
	if !result.BudgetExceeded || result.StopReason != StopBudget {
		t.Fatalf("result = %+v", result)
	}
	if result.Turns != 1 {
		t.Fatalf("turns = %d, want the second turn refused", result.Turns)
	}
	if !result.CostKnown || result.CostUSD != 1.0 {
		t.Fatalf("cost = %v known=%v", result.CostUSD, result.CostKnown)
	}
}

func TestCandidateProblemFiltersCapabilities(t *testing.T) {
	no := false
	cfg := Config{
		Model: "m",
		ModelLookup: func(id string) (llm.Model, bool) {
			return llm.Model{ID: id, Tools: &no, StructuredOutput: &no, Input: []string{"text"}, ContextWindow: 1000}, true
		},
	}
	if problem := candidateProblem(cfg, "m", llm.ChatRequest{
		Tools: []llm.ToolDefinition{{Name: "x"}},
	}); !strings.Contains(problem, "tool") {
		t.Fatalf("tools problem = %q", problem)
	}
	if problem := candidateProblem(cfg, "m", llm.ChatRequest{
		Messages: []llm.Message{{Role: llm.RoleUser, Content: "look", Images: []llm.Image{{}}}},
	}); !strings.Contains(problem, "image") {
		t.Fatalf("image problem = %q", problem)
	}
	if problem := candidateProblem(cfg, "m", llm.ChatRequest{Thinking: true}); !strings.Contains(problem, "thinking") {
		t.Fatalf("thinking problem = %q", problem)
	}
	if problem := candidateProblem(cfg, "m", llm.ChatRequest{
		ResponseSchema: &llm.ResponseSchema{Schema: map[string]any{"type": "object"}},
	}); !strings.Contains(problem, "structured output") {
		t.Fatalf("structured output problem = %q", problem)
	}
	if problem := candidateProblem(cfg, "m", llm.ChatRequest{
		System:    strings.Repeat("x", 8000),
		MaxTokens: 1000,
	}); !strings.Contains(problem, "window") {
		t.Fatalf("window problem = %q", problem)
	}
	if problem := candidateProblem(Config{Model: "m"}, "unknown", llm.ChatRequest{}); problem != "" {
		t.Fatalf("unknown model problem = %q, want none", problem)
	}
}

func TestFallbackWorthyClassification(t *testing.T) {
	fallback := []error{
		errors.New("insufficient_quota"),
		errors.New("model not found"),
		errors.New("invalid api key"),
	}
	for _, err := range fallback {
		if !fallbackWorthy(err) {
			t.Errorf("fallbackWorthy(%q) = false", err)
		}
	}
	noFallback := []error{
		nil,
		context.Canceled,
		errors.New("503 service unavailable"),
		errors.New("400 invalid request"),
		errors.New("context length exceeded"),
	}
	for _, err := range noFallback {
		if fallbackWorthy(err) {
			t.Errorf("fallbackWorthy(%q) = true", err)
		}
	}
}
