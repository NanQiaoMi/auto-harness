package runtime

import (
	"fmt"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/llm"
)

// loadPromptCache resolves the runtime's prompt-cache settings. An
// absent block means the production default (on); only an explicit
// enabled:false disables it. A direct embedder that builds an agent
// without this loader keeps caching off, just like the guard.
func loadPromptCache(cfg *config.Config) (*llm.PromptCacheOptions, error) {
	if cfg == nil {
		return nil, nil
	}
	cacheConfig := config.PromptCacheConfig{}
	if cfg.PromptCache != nil {
		cacheConfig = *cfg.PromptCache
	}
	if !cacheConfig.IsEnabled() {
		return nil, nil
	}
	if err := cacheConfig.Validate(); err != nil {
		return nil, fmt.Errorf("prompt_cache: %w", err)
	}
	normalized := cacheConfig.Normalize()
	return &llm.PromptCacheOptions{
		Enabled: true,
		TTL:     normalized.TTL,
		Key:     normalized.Key,
	}, nil
}
