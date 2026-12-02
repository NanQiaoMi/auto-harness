package llm

import (
	"context"
	"errors"
	"testing"
)

// guardedFixture builds a fake provider plus the guarded wrapper the
// tests assert against.
func guardedFixture(allowed ...string) (Provider, *fakeProvider) {
	fake := &fakeProvider{events: testEvents()}
	return NewGuarded(fake, allowed), fake
}

func TestGuardedProviderForwardsAllowedModel(t *testing.T) {
	provider, fake := guardedFixture("deepseek-v4.1-flash")
	stream, err := provider.Chat(context.Background(), ChatRequest{Model: "deepseek-v4.1-flash"})
	if err != nil {
		t.Fatalf("allowed model was refused: %v", err)
	}
	if len(fake.reqs) != 1 {
		t.Fatalf("provider calls = %d, want 1", len(fake.reqs))
	}
	if fake.reqs[0].Model != "deepseek-v4.1-flash" {
		t.Fatalf("provider saw model %q", fake.reqs[0].Model)
	}
	msg, _, err := Collect(stream, nil)
	if err != nil || msg == nil || msg.Content != "hello" {
		t.Fatalf("stream = %v, %v", msg, err)
	}
	if provider.Name() != "fake" {
		t.Fatalf("Name() = %q, want the wrapped provider's name", provider.Name())
	}
}

func TestGuardedProviderRejectsUnlistedModel(t *testing.T) {
	provider, fake := guardedFixture("deepseek-v4.1-flash")
	_, err := provider.Chat(context.Background(), ChatRequest{Model: "gpt-6-luna"})
	if err == nil {
		t.Fatal("unlisted model was forwarded")
	}
	const want = `llm: model "gpt-6-luna" is not in the allowlist (allowed: deepseek-v4.1-flash)`
	if err.Error() != want {
		t.Fatalf("err = %q, want %q", err.Error(), want)
	}
	if !errors.Is(err, ErrModelNotAllowed) {
		t.Fatalf("err does not match ErrModelNotAllowed: %v", err)
	}
	var refusal *ModelNotAllowedError
	if !errors.As(err, &refusal) || refusal.Model != "gpt-6-luna" {
		t.Fatalf("typed refusal = %#v", refusal)
	}
	if len(refusal.Allowed) != 1 || refusal.Allowed[0] != "deepseek-v4.1-flash" {
		t.Fatalf("refusal allowlist = %v", refusal.Allowed)
	}
	if len(fake.reqs) != 0 {
		t.Fatalf("the provider was called %d time(s) for a refused model", len(fake.reqs))
	}
}

func TestGuardedProviderRejectsEmptyModel(t *testing.T) {
	provider, fake := guardedFixture("deepseek-v4.1-flash")
	_, err := provider.Chat(context.Background(), ChatRequest{Model: ""})
	if err == nil {
		t.Fatal("an empty model id was forwarded; it must not fall back to a provider default")
	}
	if !errors.Is(err, ErrModelNotAllowed) {
		t.Fatalf("err = %v, want a model-not-allowed refusal", err)
	}
	if len(fake.reqs) != 0 {
		t.Fatalf("the provider was called %d time(s) for an empty model", len(fake.reqs))
	}
}

func TestGuardedAllowsEverythingWithoutAllowlist(t *testing.T) {
	fake := &fakeProvider{events: testEvents()}
	// An empty list, an all-blank list and nil all mean "no restriction":
	// the provider is returned unchanged so an unconfigured deployment
	// behaves exactly as before.
	for name, allowlist := range map[string][]string{
		"nil":   nil,
		"empty": {},
		"blank": {"", "   "},
	} {
		provider := NewGuarded(fake, allowlist)
		if provider != Provider(fake) {
			t.Fatalf("%s: the provider was wrapped; an empty allowlist must change nothing", name)
		}
		before := len(fake.reqs)
		for _, model := range []string{"anything-at-all", ""} {
			if _, err := provider.Chat(context.Background(), ChatRequest{Model: model}); err != nil {
				t.Fatalf("%s: model %q was refused: %v", name, model, err)
			}
		}
		if len(fake.reqs) != before+2 {
			t.Fatalf("%s: provider calls = %d, want %d", name, len(fake.reqs), before+2)
		}
	}
}

func TestGuardedAllowsAnyListedModel(t *testing.T) {
	provider, fake := guardedFixture("deepseek-v4.1-flash", "deepseek-v4.1-flash-backup")
	for _, model := range []string{"deepseek-v4.1-flash", "deepseek-v4.1-flash-backup"} {
		if _, err := provider.Chat(context.Background(), ChatRequest{Model: model}); err != nil {
			t.Fatalf("listed model %q was refused: %v", model, err)
		}
	}
	if len(fake.reqs) != 2 {
		t.Fatalf("provider calls = %d, want 2", len(fake.reqs))
	}
	// A third model is refused, and the message lists every allowed id.
	_, err := provider.Chat(context.Background(), ChatRequest{Model: "gpt-6-luna"})
	if err == nil || err.Error() != `llm: model "gpt-6-luna" is not in the allowlist (allowed: deepseek-v4.1-flash, deepseek-v4.1-flash-backup)` {
		t.Fatalf("err = %v", err)
	}
	if len(fake.reqs) != 2 {
		t.Fatalf("the provider was called for a refused model: %d calls", len(fake.reqs))
	}
}

func TestGuardedStructuredOutputIsCovered(t *testing.T) {
	// CompleteJSON sends the schema through Chat, so the guard covers it
	// without a second check point.
	scripted := &scriptedProvider{replies: []scriptedReply{{content: `{"pass":true,"reason":"ok"}`}}}
	provider := NewGuarded(scripted, []string{"deepseek-v4.1-flash"})
	var out verdict
	_, err := CompleteJSON(context.Background(), provider,
		ChatRequest{Model: "gpt-6-luna", Messages: []Message{{Role: RoleUser, Content: "judge"}}},
		verdictSchema(), &out)
	if !errors.Is(err, ErrModelNotAllowed) {
		t.Fatalf("err = %v, want a model-not-allowed refusal", err)
	}
	if len(scripted.reqs) != 0 {
		t.Fatalf("the provider was called %d time(s) through CompleteJSON", len(scripted.reqs))
	}
}

func TestAllowlistEntriesAreNormalized(t *testing.T) {
	provider, fake := guardedFixture("  deepseek-v4.1-flash  ", "")
	if _, err := provider.Chat(context.Background(), ChatRequest{Model: "deepseek-v4.1-flash"}); err != nil {
		t.Fatalf("a trimmed entry did not match: %v", err)
	}
	if len(fake.reqs) != 1 {
		t.Fatalf("provider calls = %d", len(fake.reqs))
	}
	if !AllowsModel([]string{" deepseek-v4.1-flash"}, "deepseek-v4.1-flash") {
		t.Fatal("AllowsModel must normalize entries")
	}
	if AllowsModel([]string{"deepseek-v4.1-flash"}, "") {
		t.Fatal("AllowsModel must refuse an empty model id when an allowlist is set")
	}
	if !AllowsModel(nil, "") {
		t.Fatal("AllowsModel must allow everything without an allowlist")
	}
}

func TestRegistryGuardsEveryProvider(t *testing.T) {
	fake := &fakeProvider{events: testEvents()}
	registry := NewRegistry()
	if err := registry.RegisterProvider(ProviderConfig{Name: "openai", Protocol: "openai"}); err != nil {
		t.Fatal(err)
	}
	registry.SetFactory(func(ProviderConfig) (Provider, error) { return fake, nil })
	registry.SetModelAllowlist([]string{"deepseek-v4.1-flash"})
	if got := registry.ModelAllowlist(); len(got) != 1 || got[0] != "deepseek-v4.1-flash" {
		t.Fatalf("registry allowlist = %v", got)
	}

	allowed, err := registry.ProviderFor("deepseek-v4.1-flash", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := allowed.Chat(context.Background(), ChatRequest{Model: "deepseek-v4.1-flash"}); err != nil {
		t.Fatalf("allowed model refused through the registry: %v", err)
	}
	if len(fake.reqs) != 1 {
		t.Fatalf("provider calls = %d, want 1", len(fake.reqs))
	}

	refused, err := registry.ProviderFor("gpt-6-luna", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := refused.Chat(context.Background(), ChatRequest{Model: "gpt-6-luna"}); !errors.Is(err, ErrModelNotAllowed) {
		t.Fatalf("err = %v, want a model-not-allowed refusal", err)
	}
	if len(fake.reqs) != 1 {
		t.Fatalf("provider calls = %d after a refused model; want 1", len(fake.reqs))
	}
}

func TestRegistryWithoutAllowlistReturnsTheProvider(t *testing.T) {
	fake := &fakeProvider{events: testEvents()}
	registry := NewRegistry()
	if err := registry.RegisterProvider(ProviderConfig{Name: "openai", Protocol: "openai"}); err != nil {
		t.Fatal(err)
	}
	registry.SetFactory(func(ProviderConfig) (Provider, error) { return fake, nil })
	if registry.ModelAllowlist() != nil {
		t.Fatal("a fresh registry must not enforce an allowlist")
	}
	provider, err := registry.ProviderFor("any-model", "")
	if err != nil {
		t.Fatal(err)
	}
	if provider != Provider(fake) {
		t.Fatal("an empty allowlist must return the built provider unchanged")
	}
}
