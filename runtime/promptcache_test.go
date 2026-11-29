package runtime

import (
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/config"
)

func TestLoadPromptCacheDefaultsToEnabled(t *testing.T) {
	options, err := loadPromptCache(&config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if options == nil || !options.Enabled {
		t.Fatalf("options = %#v", options)
	}
	if options.TTL != config.DefaultPromptCacheTTL || options.Key != "" {
		t.Fatalf("options = %#v", options)
	}
}

func TestLoadPromptCacheDisabled(t *testing.T) {
	disabled := false
	options, err := loadPromptCache(&config.Config{
		PromptCache: &config.PromptCacheConfig{Enabled: &disabled},
	})
	if err != nil {
		t.Fatal(err)
	}
	if options != nil {
		t.Fatalf("options = %#v, want nil", options)
	}
}

func TestLoadPromptCacheConfigured(t *testing.T) {
	options, err := loadPromptCache(&config.Config{
		PromptCache: &config.PromptCacheConfig{TTL: "1h", Key: "session-1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if options == nil || options.TTL != "1h" || options.Key != "session-1" {
		t.Fatalf("options = %#v", options)
	}
}

func TestLoadPromptCacheRejectsBadConfig(t *testing.T) {
	_, err := loadPromptCache(&config.Config{
		PromptCache: &config.PromptCacheConfig{TTL: "2h"},
	})
	if err == nil || !strings.Contains(err.Error(), "prompt_cache") {
		t.Fatalf("error = %v", err)
	}
}
