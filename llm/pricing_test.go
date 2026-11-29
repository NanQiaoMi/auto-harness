package llm

import "testing"

func TestUsageCostWith(t *testing.T) {
	usage := Usage{
		InputTokens:      1_000_000,
		OutputTokens:     1_000_000,
		CacheReadTokens:  1_000_000,
		CacheWriteTokens: 1_000_000,
	}
	price := Price{
		InputPerMTok:      1,
		OutputPerMTok:     2,
		CacheReadPerMTok:  0.5,
		CacheWritePerMTok: 1.5,
	}
	if got := usage.CostWith(price); got != 5 {
		t.Fatalf("cost = %v, want 5", got)
	}
}

func TestUsageCostUSDUnknownModel(t *testing.T) {
	usage := Usage{InputTokens: 1000}
	if _, ok := usage.CostUSD("definitely-not-a-real-model"); ok {
		t.Fatal("unknown model reported a price")
	}
}

func TestSetPriceOverridesEstimate(t *testing.T) {
	model := "pricing-test-model"
	SetPrice(model, Price{InputPerMTok: 2, OutputPerMTok: 4})
	usage := Usage{InputTokens: 500_000, OutputTokens: 500_000}
	cost, ok := usage.CostUSD(model)
	if !ok {
		t.Fatal("price not found after SetPrice")
	}
	if cost != 3 {
		t.Fatalf("cost = %v, want 3", cost)
	}
}
