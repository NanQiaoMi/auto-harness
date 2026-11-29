package llm

import "strings"

// Prompt-cache TTLs accepted by the Anthropic Messages API. The empty
// TTL means the provider default (5 minutes).
const (
	CacheTTLDefault = "5m"
	CacheTTL1h      = "1h"
)

// PromptCacheOptions tells a provider how to reuse a stable prompt
// prefix. It is provider-neutral: Anthropic turns it into explicit
// cache_control breakpoints, OpenAI-compatible gateways receive the
// routing key and their automatic prefix cache does the rest.
//
// StableMessages is the number of leading messages in ChatRequest.Messages
// that are safe to cache. The agent sets it before appending transient
// tail context (the todo block), so a breakpoint never lands on content
// that changes every turn. Zero means "only the system prompt and tools
// are stable"; a caller that wants a message breakpoint must say how many
// messages are stable.
type PromptCacheOptions struct {
	Enabled        bool   `json:"enabled"`
	TTL            string `json:"ttl,omitempty"`
	Key            string `json:"key,omitempty"`
	StableMessages int    `json:"stable_messages,omitempty"`
}

// IsEnabled reports whether the options request caching.
func (o *PromptCacheOptions) IsEnabled() bool {
	return o != nil && o.Enabled
}

// WireTTL returns the TTL to put on the wire. Only the explicit 1-hour
// TTL is sent; an empty or 5-minute TTL uses the API default and is
// omitted.
func (o *PromptCacheOptions) WireTTL() string {
	if o == nil {
		return ""
	}
	if strings.EqualFold(strings.TrimSpace(o.TTL), CacheTTL1h) {
		return CacheTTL1h
	}
	return ""
}

// CacheHitRate is the share of input-side tokens served from cache.
//
// Cached writes count as input-side tokens, so a first, write-only
// request has a hit rate of zero rather than looking fully cached. The
// denominator excludes output tokens because they are not part of the
// cached prefix.
func (u Usage) CacheHitRate() float64 {
	input := u.InputTokens + u.CacheReadTokens + u.CacheWriteTokens
	if input <= 0 {
		return 0
	}
	return float64(u.CacheReadTokens) / float64(input)
}

// CacheSavingsWith estimates the USD saved by cache reads, net of the
// cache-write premium.
//
// A write-only run can therefore report a negative saving: the provider
// charged more for the write than it would have for ordinary input, and
// the reads that justify it have not happened yet. This is the honest
// number; callers should present it as an estimate, like CostWith.
//
// A price without a cache-read rate has no defined saving and returns 0.
// A missing cache-write rate is treated as the input rate (no premium),
// because zero there usually means "not configured", not "free".
func (u Usage) CacheSavingsWith(price Price) float64 {
	if price.InputPerMTok <= 0 {
		return 0
	}
	if u.CacheReadTokens > 0 && price.CacheReadPerMTok <= 0 {
		return 0
	}
	readPrice := price.CacheReadPerMTok
	if readPrice <= 0 {
		readPrice = price.InputPerMTok
	}
	writePrice := price.CacheWritePerMTok
	if writePrice <= 0 {
		writePrice = price.InputPerMTok
	}
	savedReads := float64(u.CacheReadTokens) * (price.InputPerMTok - readPrice)
	writePremium := float64(u.CacheWriteTokens) * (writePrice - price.InputPerMTok)
	return (savedReads - writePremium) / 1_000_000
}

// CacheSavingsUSD estimates the cache saving for a model and reports
// whether the model has a usable price. It follows CacheSavingsWith.
func (u Usage) CacheSavingsUSD(model string) (float64, bool) {
	price, ok := PriceFor(model)
	if !ok {
		return 0, false
	}
	if u.CacheReadTokens > 0 && price.CacheReadPerMTok <= 0 {
		return 0, false
	}
	return u.CacheSavingsWith(price), true
}
