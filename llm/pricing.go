package llm

import "sync"

// Price is the estimated USD cost of one million tokens of each kind.
//
// Prices are a local estimate, not a contract: gateways differ, batch
// and long-context discounts exist, and vendors change them. The table
// is overridable so a deployment can put its real numbers in config;
// reports label costs as estimates for this reason.
type Price struct {
	InputPerMTok      float64 `json:"input_per_mtok"`
	OutputPerMTok     float64 `json:"output_per_mtok"`
	CacheReadPerMTok  float64 `json:"cache_read_per_mtok,omitempty"`
	CacheWritePerMTok float64 `json:"cache_write_per_mtok,omitempty"`
}

var (
	priceMu    sync.RWMutex
	priceTable = map[string]Price{
		// Anthropic.
		"claude-opus-5-5":   {InputPerMTok: 15, OutputPerMTok: 75, CacheReadPerMTok: 1.5, CacheWritePerMTok: 18.75},
		"claude-sonnet-5-5": {InputPerMTok: 3, OutputPerMTok: 15, CacheReadPerMTok: 0.3, CacheWritePerMTok: 3.75},
		"claude-haiku-5-5":  {InputPerMTok: 1, OutputPerMTok: 5, CacheReadPerMTok: 0.1, CacheWritePerMTok: 1.25},
		// OpenAI-compatible representatives. Cache writes are usually
		// free or folded into the input price; the table keeps a value
		// so an override can express otherwise.
		"gpt-5.2":       {InputPerMTok: 1.25, OutputPerMTok: 10, CacheReadPerMTok: 0.125, CacheWritePerMTok: 1.25},
		"deepseek-chat": {InputPerMTok: 0.28, OutputPerMTok: 0.42, CacheReadPerMTok: 0.028, CacheWritePerMTok: 0.28},
		"qwen3-coder":   {InputPerMTok: 0.3, OutputPerMTok: 1.2, CacheReadPerMTok: 0.03, CacheWritePerMTok: 0.3},
	}
)

// PriceFor returns the estimated price for a model ID.
func PriceFor(model string) (Price, bool) {
	priceMu.RLock()
	defer priceMu.RUnlock()
	price, ok := priceTable[model]
	return price, ok
}

// SetPrice overrides the estimate for a model ID.
//
// It exists for configuration and tests, not for the kernel: a harness
// run should not silently change global prices.
func SetPrice(model string, price Price) {
	priceMu.Lock()
	defer priceMu.Unlock()
	priceTable[model] = price
}

// CostWith returns the estimated USD cost of a usage under a price.
func (u Usage) CostWith(price Price) float64 {
	return (float64(u.InputTokens)*price.InputPerMTok +
		float64(u.OutputTokens)*price.OutputPerMTok +
		float64(u.CacheReadTokens)*price.CacheReadPerMTok +
		float64(u.CacheWriteTokens)*price.CacheWritePerMTok) / 1_000_000
}

// CostUSD returns the estimated cost for a model ID and whether the
// model had a price. Callers should surface the estimate, not present
// it as a bill.
func (u Usage) CostUSD(model string) (float64, bool) {
	price, ok := PriceFor(model)
	if !ok {
		return 0, false
	}
	return u.CostWith(price), true
}
