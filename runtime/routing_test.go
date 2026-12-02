package runtime

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/llm"
)

func TestLoadRoutingDefaults(t *testing.T) {
	routing, err := loadRouting(&config.Config{Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if routing == nil || routing.Health == nil {
		t.Fatal("a default routing policy must still create a health tracker")
	}
	if len(routing.Fallbacks) != 0 || routing.UtilityModel != "" || routing.MaxUSDPerRun != 0 {
		t.Fatalf("defaults = %+v", routing)
	}
}

func TestLoadRoutingResolvesFallbacks(t *testing.T) {
	limit := 1.25
	routing, err := loadRouting(&config.Config{
		Model: "primary",
		Routing: &config.RoutingConfig{
			Primary:      "primary",
			Fallbacks:    []string{"backup", "third"},
			UtilityModel: "utility",
			MaxUSDPerRun: &limit,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"backup", "third"}
	if len(routing.Fallbacks) != len(want) {
		t.Fatalf("fallbacks = %v, want %v", routing.Fallbacks, want)
	}
	for i := range want {
		if routing.Fallbacks[i] != want[i] {
			t.Fatalf("fallbacks = %v, want %v", routing.Fallbacks, want)
		}
	}
	if routing.UtilityModel != "utility" || routing.MaxUSDPerRun != 1.25 {
		t.Fatalf("routing = %+v", routing)
	}
}

func TestLoadRoutingRejectsInvalidPolicy(t *testing.T) {
	_, err := loadRouting(&config.Config{
		Model: "m",
		Routing: &config.RoutingConfig{
			Primary:   "m",
			Fallbacks: []string{"m"},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "duplicates") {
		t.Fatalf("err = %v, want a duplicate-model error", err)
	}
}

func TestLoadRoutingRejectsFallbackOutsideAllowlist(t *testing.T) {
	_, err := loadRouting(&config.Config{
		Model:          "deepseek-v4.1-flash",
		ModelAllowlist: []string{"deepseek-v4.1-flash"},
		Routing: &config.RoutingConfig{
			Fallbacks: []string{"deepseek-v4.1-flash", "gpt-6-luna"},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "model_allowlist") {
		t.Fatalf("err = %v, want a model_allowlist refusal", err)
	}
}

func TestLoadRoutingAcceptsAllowlistedFallback(t *testing.T) {
	routing, err := loadRouting(&config.Config{
		Model:          "deepseek-v4.1-flash",
		ModelAllowlist: []string{"deepseek-v4.1-flash", "deepseek-v4.1-flash-backup"},
		Routing: &config.RoutingConfig{
			Fallbacks:    []string{"deepseek-v4.1-flash-backup"},
			UtilityModel: "deepseek-v4.1-flash-backup",
		},
	})
	if err != nil {
		t.Fatalf("listed models must load: %v", err)
	}
	if len(routing.Fallbacks) != 1 || routing.UtilityModel != "deepseek-v4.1-flash-backup" {
		t.Fatalf("routing = %+v", routing)
	}
}

func TestLoadRoutingWithoutAllowlistKeepsOldBehavior(t *testing.T) {
	routing, err := loadRouting(&config.Config{
		Model:   "primary",
		Routing: &config.RoutingConfig{Fallbacks: []string{"backup"}},
	})
	if err != nil {
		t.Fatalf("no allowlist must not restrict anything: %v", err)
	}
	if len(routing.Fallbacks) != 1 || routing.Fallbacks[0] != "backup" {
		t.Fatalf("routing = %+v", routing)
	}
}

func TestAdoptPrimaryPrecedence(t *testing.T) {
	cfg := &config.Config{
		Model:    "config-model",
		Provider: "openai",
		Routing:  &config.RoutingConfig{Primary: "claude-sonnet-5-5"},
	}
	adoptPrimary(cfg, true)
	if cfg.Model != "config-model" {
		t.Fatalf("explicit model was overridden: %q", cfg.Model)
	}
	adoptPrimary(cfg, false)
	if cfg.Model != "claude-sonnet-5-5" || cfg.Provider != "anthropic" {
		t.Fatalf("model/provider = %s/%s", cfg.Model, cfg.Provider)
	}

	// A gateway keeps its configured provider even when the model ID
	// looks like another protocol.
	gateway := &config.Config{
		Model:    "gateway-model",
		Provider: "openai",
		BaseURL:  "https://gateway.test/v1",
		Routing:  &config.RoutingConfig{Primary: "claude-via-gateway"},
	}
	adoptPrimary(gateway, false)
	if gateway.Provider != "openai" {
		t.Fatalf("gateway provider = %q", gateway.Provider)
	}

	// No routing block means nothing to adopt.
	plain := &config.Config{Model: "m", Provider: "openai"}
	adoptPrimary(plain, false)
	if plain.Model != "m" {
		t.Fatalf("model = %q", plain.Model)
	}
}

func TestUtilityModelFor(t *testing.T) {
	if got := utilityModelFor(&routingOptions{}, "main"); got != "main" {
		t.Fatalf("utility = %q, want the main model", got)
	}
	if got := utilityModelFor(&routingOptions{UtilityModel: "small"}, "main"); got != "small" {
		t.Fatalf("utility = %q", got)
	}
	if got := utilityModelFor(nil, "main"); got != "main" {
		t.Fatalf("nil routing utility = %q", got)
	}
}

// captureProvider records the model and schema each request named.
type captureProvider struct {
	models  []string
	schemas []*llm.ResponseSchema
	content string
}

func (p *captureProvider) Name() string { return "capture" }

func (p *captureProvider) Chat(ctx context.Context, req llm.ChatRequest) (llm.Stream, error) {
	p.models = append(p.models, req.Model)
	p.schemas = append(p.schemas, req.ResponseSchema)
	return &captureStream{content: p.content}, nil
}

type captureStream struct {
	content string
	sent    bool
}

func (s *captureStream) Recv() (llm.StreamEvent, error) {
	if s.sent {
		return llm.StreamEvent{}, io.EOF
	}
	s.sent = true
	message := llm.Message{Role: llm.RoleAssistant, Content: s.content}
	return llm.StreamEvent{Type: llm.EventDone, Message: &message}, nil
}

func (s *captureStream) Close() error { return nil }

func summarizerRegistry(t *testing.T) (*llm.Registry, *captureProvider) {
	t.Helper()
	registry := llm.NewRegistry()
	if err := registry.RegisterProvider(llm.ProviderConfig{Name: "anthropic", Protocol: "anthropic"}); err != nil {
		t.Fatal(err)
	}
	provider := &captureProvider{content: "summary"}
	registry.SetFactory(func(llm.ProviderConfig) (llm.Provider, error) { return provider, nil })
	return registry, provider
}

func TestSummarizeUsesUtilityModel(t *testing.T) {
	registry, provider := summarizerRegistry(t)
	routing := &routingOptions{UtilityModel: "claude-haiku-5-5"}
	summary, err := summarizeWithRoutes(registry, routing, "claude-sonnet-5-5", nil,
		context.Background(), []llm.Message{{Role: llm.RoleUser, Content: "long history"}}, 100)
	if err != nil {
		t.Fatal(err)
	}
	if summary != "summary" {
		t.Fatalf("summary = %q", summary)
	}
	if len(provider.models) != 1 || provider.models[0] != "claude-haiku-5-5" {
		t.Fatalf("summarizer used %v, want the utility model", provider.models)
	}
}

func TestSummarizeFallsBackToMainModel(t *testing.T) {
	registry, provider := summarizerRegistry(t)
	// gpt-5.2 is an OpenAI-protocol model, and this registry only has an
	// Anthropic endpoint: resolving it must fail, and compaction must
	// continue on the main model.
	routing := &routingOptions{UtilityModel: "gpt-5.2"}
	var logged string
	logf := func(format string, args ...any) { logged = format }
	if _, err := summarizeWithRoutes(registry, routing, "claude-sonnet-5-5", logf,
		context.Background(), []llm.Message{{Role: llm.RoleUser, Content: "history"}}, 100); err != nil {
		t.Fatal(err)
	}
	if len(provider.models) != 1 || provider.models[0] != "claude-sonnet-5-5" {
		t.Fatalf("summarizer used %v, want the main model", provider.models)
	}
	if !strings.Contains(logged, "utility model") {
		t.Fatalf("log = %q", logged)
	}
}
