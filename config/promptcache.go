package config

import (
	"fmt"
	"strings"
)

// DefaultPromptCacheTTL is the provider-default cache lifetime. The
// extended 1-hour cache costs more to write and is opt-in.
const DefaultPromptCacheTTL = "5m"

// PromptCacheConfig configures reuse of the stable prompt prefix.
//
// A nil block means the runtime uses its default configuration (on). A
// present block is enabled unless Enabled is explicitly false, which
// lets one profile turn off a global default.
type PromptCacheConfig struct {
	// Enabled turns explicit cache breakpoints off without deleting the
	// rest of the block.
	Enabled *bool `json:"enabled,omitempty"`
	// TTL is "5m" (default) or "1h". The 1-hour cache needs enough
	// reads to repay its higher write price.
	TTL string `json:"ttl,omitempty"`
	// Key is the OpenAI-compatible prompt_cache_key. It routes requests
	// that share a prefix to the same cache shard. Empty means the
	// field is not sent, which keeps strict gateways compatible.
	Key string `json:"prompt_cache_key,omitempty"`
}

// IsEnabled reports whether the block enables prompt caching. An absent
// block is enabled: the runtime treats shipping defaults as on.
func (c *PromptCacheConfig) IsEnabled() bool {
	if c == nil || c.Enabled == nil {
		return true
	}
	return *c.Enabled
}

// Normalize returns a copy with zero values replaced by defaults. It
// never mutates the receiver.
func (c *PromptCacheConfig) Normalize() PromptCacheConfig {
	out := PromptCacheConfig{}
	if c != nil {
		out = *c
	}
	out.TTL = normalizePromptCacheTTL(out.TTL)
	out.Key = strings.TrimSpace(out.Key)
	return out
}

// Validate checks the effective values. A disabled block is valid
// regardless of the other fields, because nothing will use them.
func (c *PromptCacheConfig) Validate() error {
	if c == nil || !c.IsEnabled() {
		return nil
	}
	switch normalizePromptCacheTTL(c.TTL) {
	case "5m", "1h":
	default:
		return fmt.Errorf("prompt_cache: ttl must be %q or %q", DefaultPromptCacheTTL, "1h")
	}
	if strings.TrimSpace(c.Key) != c.Key {
		return fmt.Errorf("prompt_cache: prompt_cache_key must not have leading or trailing whitespace")
	}
	return nil
}

func normalizePromptCacheTTL(ttl string) string {
	switch strings.ToLower(strings.TrimSpace(ttl)) {
	case "", "5m", "5min", "5-minute":
		return DefaultPromptCacheTTL
	case "1h", "60m", "1hour", "1-hour":
		return "1h"
	default:
		return strings.ToLower(strings.TrimSpace(ttl))
	}
}
