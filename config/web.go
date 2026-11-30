package config

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"
)

// WebConfig configures the web tools: fetching public pages and
// searching through a provider.
//
// Fetching is on by default. Searching needs a provider and a key; a
// run without one simply has no websearch tool, rather than a tool that
// fails every call.
type WebConfig struct {
	Fetch  *WebFetchConfig  `json:"fetch,omitempty"`
	Search *WebSearchConfig `json:"search,omitempty"`
}

// WebFetchConfig tunes one page fetch.
type WebFetchConfig struct {
	// Enabled turns the webfetch tool off for this run. Nil means on.
	Enabled *bool `json:"enabled,omitempty"`
	// TimeoutSeconds bounds one fetch, redirects and body included.
	// Default 30.
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
	// MaxBytes caps the response body read. Default 2 MiB.
	MaxBytes int `json:"max_bytes,omitempty"`
	// MaxRedirects caps the redirect chain. Default 5.
	MaxRedirects int `json:"max_redirects,omitempty"`
	// AllowPrivate permits loopback, private and link-local addresses.
	// It exists for local documentation servers and testing; leaving it
	// off is what keeps a fetched URL from reaching the harness's own
	// network, cloud metadata endpoints or localhost services.
	AllowPrivate bool `json:"allow_private,omitempty"`
}

// WebSearchConfig selects a search provider.
type WebSearchConfig struct {
	// Provider is "brave", "tavily" or "serpapi".
	Provider string `json:"provider,omitempty"`
	// APIKey is an inline key. Prefer APIKeyEnv so the secret stays out
	// of configuration files.
	APIKey string `json:"api_key,omitempty"`
	// APIKeyEnv names the environment variable holding the key.
	// Defaults to BRAVE_API_KEY, TAVILY_API_KEY or SERPAPI_API_KEY.
	APIKeyEnv string `json:"api_key_env,omitempty"`
	// Endpoint overrides the provider URL, for a gateway or a local
	// mock. Empty uses the provider's public endpoint.
	Endpoint string `json:"endpoint,omitempty"`
	// Count is the number of results to ask for. Default 5, at most 10.
	Count int `json:"count,omitempty"`
}

// Default web settings.
const (
	DefaultWebTimeout      = 30 * time.Second
	DefaultWebMaxBytes     = 2 << 20
	DefaultWebMaxRedirects = 5
	DefaultWebSearchCount  = 5
	MaxWebSearchCount      = 10
	DefaultWebUserAgent    = "auto-harness/1.0 (+https://github.com/NanQiaoMi/auto-harness)"
)

// IsEnabled reports whether webfetch should be registered.
func (c *WebFetchConfig) IsEnabled() bool {
	return c == nil || c.Enabled == nil || *c.Enabled
}

// Timeout returns the fetch timeout.
func (c *WebFetchConfig) Timeout() time.Duration {
	if c == nil || c.TimeoutSeconds <= 0 {
		return DefaultWebTimeout
	}
	return time.Duration(c.TimeoutSeconds) * time.Second
}

// BodyLimit returns the response body cap.
func (c *WebFetchConfig) BodyLimit() int64 {
	if c == nil || c.MaxBytes <= 0 {
		return DefaultWebMaxBytes
	}
	return int64(c.MaxBytes)
}

// RedirectLimit returns the redirect cap.
func (c *WebFetchConfig) RedirectLimit() int {
	if c == nil || c.MaxRedirects <= 0 {
		return DefaultWebMaxRedirects
	}
	return c.MaxRedirects
}

// AllowsPrivate reports whether private addresses may be fetched.
func (c *WebFetchConfig) AllowsPrivate() bool {
	return c != nil && c.AllowPrivate
}

// ResultCount returns the clamped result count.
func (c *WebSearchConfig) ResultCount() int {
	if c == nil || c.Count <= 0 {
		return DefaultWebSearchCount
	}
	if c.Count > MaxWebSearchCount {
		return MaxWebSearchCount
	}
	return c.Count
}

// KeyEnv returns the environment variable that holds the provider key.
func (c *WebSearchConfig) KeyEnv() string {
	if c != nil && strings.TrimSpace(c.APIKeyEnv) != "" {
		return strings.TrimSpace(c.APIKeyEnv)
	}
	return DefaultSearchKeyEnv(c.Provider)
}

// Key resolves the provider key: the inline value first, then the
// environment. An empty result means search is not configured.
func (c *WebSearchConfig) Key() string {
	if c == nil {
		return ""
	}
	if key := strings.TrimSpace(c.APIKey); key != "" {
		return key
	}
	name := c.KeyEnv()
	if name == "" {
		return ""
	}
	return strings.TrimSpace(os.Getenv(name))
}

// DefaultSearchKeyEnv is the conventional key variable for a provider.
func DefaultSearchKeyEnv(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "brave":
		return "BRAVE_API_KEY"
	case "tavily":
		return "TAVILY_API_KEY"
	case "serpapi":
		return "SERPAPI_API_KEY"
	default:
		return ""
	}
}

// Merge overlays a profile's web block on the global one. Fields the
// profile leaves unset keep the global value.
func (c *WebConfig) Merge(overlay *WebConfig) *WebConfig {
	if overlay == nil {
		return c
	}
	base := WebConfig{}
	if c != nil {
		base = *c
	}
	if overlay.Fetch != nil {
		next := WebFetchConfig{}
		if base.Fetch != nil {
			next = *base.Fetch
		}
		if overlay.Fetch.Enabled != nil {
			next.Enabled = overlay.Fetch.Enabled
		}
		if overlay.Fetch.TimeoutSeconds > 0 {
			next.TimeoutSeconds = overlay.Fetch.TimeoutSeconds
		}
		if overlay.Fetch.MaxBytes > 0 {
			next.MaxBytes = overlay.Fetch.MaxBytes
		}
		if overlay.Fetch.MaxRedirects > 0 {
			next.MaxRedirects = overlay.Fetch.MaxRedirects
		}
		if overlay.Fetch.AllowPrivate {
			next.AllowPrivate = true
		}
		base.Fetch = &next
	}
	if overlay.Search != nil {
		next := WebSearchConfig{}
		if base.Search != nil {
			next = *base.Search
		}
		if overlay.Search.Provider != "" {
			next.Provider = overlay.Search.Provider
		}
		if overlay.Search.APIKey != "" {
			next.APIKey = overlay.Search.APIKey
		}
		if overlay.Search.APIKeyEnv != "" {
			next.APIKeyEnv = overlay.Search.APIKeyEnv
		}
		if overlay.Search.Endpoint != "" {
			next.Endpoint = overlay.Search.Endpoint
		}
		if overlay.Search.Count > 0 {
			next.Count = overlay.Search.Count
		}
		base.Search = &next
	}
	return &base
}

// Validate checks the web block for configuration mistakes.
func (c *WebConfig) Validate() error {
	if c == nil {
		return nil
	}
	if c.Fetch != nil {
		if c.Fetch.TimeoutSeconds < 0 {
			return fmt.Errorf("web: fetch.timeout_seconds must not be negative")
		}
		if c.Fetch.MaxBytes < 0 {
			return fmt.Errorf("web: fetch.max_bytes must not be negative")
		}
		if c.Fetch.MaxRedirects < 0 {
			return fmt.Errorf("web: fetch.max_redirects must not be negative")
		}
	}
	if c.Search == nil || strings.TrimSpace(c.Search.Provider) == "" {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(c.Search.Provider)) {
	case "brave", "tavily", "serpapi":
	default:
		return fmt.Errorf("web: unknown search provider %q (use brave, tavily or serpapi)", c.Search.Provider)
	}
	if c.Search.Count < 0 || c.Search.Count > MaxWebSearchCount {
		return fmt.Errorf("web: search.count must be between 1 and %d", MaxWebSearchCount)
	}
	if endpoint := strings.TrimSpace(c.Search.Endpoint); endpoint != "" {
		parsed, err := url.Parse(endpoint)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return fmt.Errorf("web: search.endpoint %q must be an http(s) URL", endpoint)
		}
	}
	return nil
}
