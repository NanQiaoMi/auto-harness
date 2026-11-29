package llm

import (
	"math"
	"testing"
)

func TestCacheHitRateCountsReadsAgainstInputSide(t *testing.T) {
	usage := Usage{
		InputTokens:      100,
		OutputTokens:     999,
		CacheReadTokens:  50,
		CacheWriteTokens: 50,
	}
	if got := usage.CacheHitRate(); math.Abs(got-0.25) > 1e-9 {
		t.Fatalf("hit rate = %v, want 0.25", got)
	}
	if got := (Usage{}).CacheHitRate(); got != 0 {
		t.Fatalf("empty hit rate = %v, want 0", got)
	}
}

func TestCacheSavingsNetsTheWritePremium(t *testing.T) {
	price := Price{
		InputPerMTok:      15,
		CacheReadPerMTok:  1.5,
		CacheWritePerMTok: 18.75,
	}
	usage := Usage{CacheReadTokens: 1_000_000, CacheWriteTokens: 1_000_000}
	// Reads save 13.5 per million; writes cost 3.75 more than input.
	if got := usage.CacheSavingsWith(price); math.Abs(got-9.75) > 1e-9 {
		t.Fatalf("savings = %v, want 9.75", got)
	}

	writeOnly := Usage{CacheWriteTokens: 1_000_000}
	if got := writeOnly.CacheSavingsWith(price); math.Abs(got-(-3.75)) > 1e-9 {
		t.Fatalf("write-only savings = %v, want -3.75", got)
	}
}

func TestCacheSavingsNeedsAReadPrice(t *testing.T) {
	usage := Usage{CacheReadTokens: 1_000_000}
	if got := usage.CacheSavingsWith(Price{InputPerMTok: 3}); got != 0 {
		t.Fatalf("savings without a read price = %v, want 0", got)
	}
	if _, ok := usage.CacheSavingsUSD("model-with-no-price"); ok {
		t.Fatal("an unknown model reported a known saving")
	}
}

func TestCacheSavingsUSD(t *testing.T) {
	const model = "cache-test-model"
	SetPrice(model, Price{
		InputPerMTok:      10,
		CacheReadPerMTok:  1,
		CacheWritePerMTok: 12.5,
	})
	usage := Usage{CacheReadTokens: 2_000_000, CacheWriteTokens: 1_000_000}
	// 2M reads save 18; 1M writes cost 2.5 more than input.
	got, ok := usage.CacheSavingsUSD(model)
	if !ok {
		t.Fatal("a priced model reported no saving")
	}
	if math.Abs(got-15.5) > 1e-9 {
		t.Fatalf("savings = %v, want 15.5", got)
	}
}

func TestPromptCacheWireTTL(t *testing.T) {
	tests := []struct {
		name string
		opts *PromptCacheOptions
		want string
	}{
		{"nil", nil, ""},
		{"default", &PromptCacheOptions{Enabled: true}, ""},
		{"five minutes", &PromptCacheOptions{Enabled: true, TTL: "5m"}, ""},
		{"one hour", &PromptCacheOptions{Enabled: true, TTL: "1h"}, "1h"},
		{"one hour mixed case", &PromptCacheOptions{Enabled: true, TTL: " 1H "}, "1h"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := test.opts.WireTTL(); got != test.want {
				t.Fatalf("WireTTL = %q, want %q", got, test.want)
			}
		})
	}
}
