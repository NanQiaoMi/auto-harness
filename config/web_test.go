package config

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestWebDefaults(t *testing.T) {
	var fetch *WebFetchConfig
	if !fetch.IsEnabled() {
		t.Error("a missing fetch block should be enabled")
	}
	if fetch.Timeout() != DefaultWebTimeout {
		t.Errorf("timeout = %s", fetch.Timeout())
	}
	if fetch.BodyLimit() != DefaultWebMaxBytes {
		t.Errorf("body limit = %d", fetch.BodyLimit())
	}
	if fetch.RedirectLimit() != DefaultWebMaxRedirects {
		t.Errorf("redirects = %d", fetch.RedirectLimit())
	}
	if fetch.AllowsPrivate() {
		t.Error("private addresses are allowed by default")
	}
	var search *WebSearchConfig
	if search.ResultCount() != DefaultWebSearchCount {
		t.Errorf("count = %d", search.ResultCount())
	}
	if search.Key() != "" {
		t.Error("an absent search block resolved a key")
	}
	if (&WebSearchConfig{Count: 99}).ResultCount() != MaxWebSearchCount {
		t.Error("count was not clamped")
	}
}

func TestWebSearchKeyResolution(t *testing.T) {
	t.Setenv("BRAVE_API_KEY", "from-env")
	cfg := &WebSearchConfig{Provider: "brave"}
	if got := cfg.Key(); got != "from-env" {
		t.Errorf("key = %q", got)
	}
	if got := (&WebSearchConfig{Provider: "brave", APIKey: "inline"}).Key(); got != "inline" {
		t.Errorf("inline key = %q", got)
	}
	t.Setenv("CUSTOM_KEY", "custom")
	if got := (&WebSearchConfig{Provider: "tavily", APIKeyEnv: "CUSTOM_KEY"}).Key(); got != "custom" {
		t.Errorf("custom key = %q", got)
	}
	if DefaultSearchKeyEnv("serpapi") != "SERPAPI_API_KEY" || DefaultSearchKeyEnv("other") != "" {
		t.Error("default key env names are wrong")
	}
}

func TestWebConfigMerge(t *testing.T) {
	enabled := true
	base := &WebConfig{Fetch: &WebFetchConfig{TimeoutSeconds: 10, Enabled: &enabled}}
	overlay := &WebConfig{
		Fetch:  &WebFetchConfig{AllowPrivate: true},
		Search: &WebSearchConfig{Provider: "brave", Count: 3},
	}
	merged := base.Merge(overlay)
	if merged.Fetch.Timeout() != 10*time.Second {
		t.Errorf("timeout = %s, want the global value", merged.Fetch.Timeout())
	}
	if !merged.Fetch.AllowsPrivate() {
		t.Error("allow_private was not overlaid")
	}
	if !merged.Fetch.IsEnabled() {
		t.Error("enabled flag was dropped")
	}
	if merged.Search == nil || merged.Search.Provider != "brave" || merged.Search.ResultCount() != 3 {
		t.Errorf("search = %+v", merged.Search)
	}

	var absent *WebConfig
	if got := absent.Merge(nil); got != nil {
		t.Errorf("nil merge = %+v", got)
	}
	onlySearch := &WebConfig{Search: &WebSearchConfig{Provider: "tavily"}}
	next := onlySearch.Merge(&WebConfig{Fetch: &WebFetchConfig{MaxBytes: 1000}})
	if next.Search.Provider != "tavily" || next.Fetch.BodyLimit() != 1000 {
		t.Errorf("merged = %+v", next)
	}
}

func TestWebConfigValidate(t *testing.T) {
	valid := &WebConfig{
		Fetch:  &WebFetchConfig{TimeoutSeconds: 5},
		Search: &WebSearchConfig{Provider: "Brave", Count: 3, Endpoint: "https://search.example/api"},
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	if err := (&WebConfig{}).Validate(); err != nil {
		t.Fatalf("empty config rejected: %v", err)
	}
	if err := (&WebConfig{Search: &WebSearchConfig{Provider: "google"}}).Validate(); err == nil ||
		!strings.Contains(err.Error(), "unknown search provider") {
		t.Errorf("unknown provider error = %v", err)
	}
	if err := (&WebConfig{Search: &WebSearchConfig{Provider: "brave", Count: 11}}).Validate(); err == nil {
		t.Error("an oversized result count was accepted")
	}
	if err := (&WebConfig{Search: &WebSearchConfig{Provider: "brave", Endpoint: "ftp://x"}}).Validate(); err == nil {
		t.Error("a non-http endpoint was accepted")
	}
	if err := (&WebConfig{Fetch: &WebFetchConfig{TimeoutSeconds: -1}}).Validate(); err == nil {
		t.Error("a negative timeout was accepted")
	}
}

func TestWebConfigJSONAndMerge(t *testing.T) {
	document := `{
	  "web": {
	    "fetch": {"timeout_seconds": 7, "allow_private": true},
	    "search": {"provider": "tavily", "count": 2}
	  }
	}`
	var cfg Config
	if err := json.Unmarshal([]byte(document), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Web == nil || cfg.Web.Fetch.Timeout() != 7*time.Second || !cfg.Web.Fetch.AllowsPrivate() {
		t.Fatalf("web = %+v", cfg.Web)
	}
	if cfg.Web.Search.Provider != "tavily" || cfg.Web.Search.ResultCount() != 2 {
		t.Fatalf("search = %+v", cfg.Web.Search)
	}
	// A second file merges over the first.
	merge(&cfg, Config{Web: &WebConfig{Search: &WebSearchConfig{Provider: "brave"}}})
	if cfg.Web.Search.Provider != "brave" || cfg.Web.Search.ResultCount() != 2 {
		t.Fatalf("merged search = %+v", cfg.Web.Search)
	}
}
