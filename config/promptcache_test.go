package config

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPromptCacheDefaultsToEnabled(t *testing.T) {
	var absent *PromptCacheConfig
	if !absent.IsEnabled() {
		t.Fatal("an absent prompt_cache block must be enabled by default")
	}
	normalized := absent.Normalize()
	if normalized.TTL != DefaultPromptCacheTTL || normalized.Key != "" {
		t.Fatalf("defaults = %#v", normalized)
	}
	if err := absent.Validate(); err != nil {
		t.Fatalf("defaults failed validation: %v", err)
	}
}

func TestPromptCacheDisabledIgnoresBadTTL(t *testing.T) {
	cfg := &PromptCacheConfig{Enabled: boolPointer(false), TTL: "2h"}
	if cfg.IsEnabled() {
		t.Fatal("enabled = true, want false")
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("a disabled block failed validation: %v", err)
	}
}

func TestPromptCacheValidate(t *testing.T) {
	tests := []struct {
		name string
		cfg  *PromptCacheConfig
		want string
	}{
		{"five minutes", &PromptCacheConfig{TTL: "5m"}, ""},
		{"one hour", &PromptCacheConfig{TTL: "1h"}, ""},
		{"unknown", &PromptCacheConfig{TTL: "2h"}, "ttl"},
		{"padded key", &PromptCacheConfig{Key: " key "}, "whitespace"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := test.cfg.Validate()
			if test.want == "" {
				if err != nil {
					t.Fatalf("Validate: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want it to mention %q", err, test.want)
			}
		})
	}
}

func TestPromptCacheNormalizeDoesNotMutate(t *testing.T) {
	cfg := &PromptCacheConfig{TTL: " 1H ", Key: "  session  "}
	normalized := cfg.Normalize()
	if normalized.TTL != "1h" || normalized.Key != "session" {
		t.Fatalf("normalized = %#v", normalized)
	}
	if cfg.TTL != " 1H " || cfg.Key != "  session  " {
		t.Fatalf("Normalize mutated its receiver: %#v", cfg)
	}
}

func TestPromptCacheConfigJSONAndMerge(t *testing.T) {
	raw := []byte(`{
		"prompt_cache": {
			"enabled": true,
			"ttl": "1h",
			"prompt_cache_key": "session-1"
		}
	}`)
	var src Config
	if err := json.Unmarshal(raw, &src); err != nil {
		t.Fatal(err)
	}
	var dst Config
	merge(&dst, src)
	if dst.PromptCache == nil || src.PromptCache == nil {
		t.Fatalf("prompt_cache block was not copied: %#v", dst.PromptCache)
	}
	if !dst.PromptCache.IsEnabled() || dst.PromptCache.TTL != "1h" || dst.PromptCache.Key != "session-1" {
		t.Errorf("prompt cache = %#v", dst.PromptCache)
	}
}
