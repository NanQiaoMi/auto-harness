package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// SearchResult is one web search result.
type SearchResult struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

// Searcher queries a search provider. The tool layer only sees this
// interface, so a provider is a small adapter, not a new tool.
type Searcher interface {
	// Name identifies the provider, for diagnostics.
	Name() string
	// Search returns at most count results.
	Search(ctx context.Context, query string, count int) ([]SearchResult, error)
}

// SearchOptions configures a provider adapter.
type SearchOptions struct {
	// APIKey is the provider key. It is required.
	APIKey string
	// Endpoint overrides the provider URL.
	Endpoint string
	// Timeout bounds one search request. Default 20s.
	Timeout time.Duration
	// Client replaces the HTTP client, for tests.
	Client *http.Client
}

const (
	defaultSearchTimeout = 20 * time.Second
	searchBodyLimit      = 1 << 20

	defaultBraveEndpoint   = "https://api.search.brave.com/res/v1/web/search"
	defaultTavilyEndpoint  = "https://api.tavily.com/search"
	defaultSerpAPIEndpoint = "https://serpapi.com/search.json"
)

// NewBraveSearch returns a Brave Search adapter.
func NewBraveSearch(opts SearchOptions) (Searcher, error) {
	base, err := newSearchBase("brave", opts, defaultBraveEndpoint)
	if err != nil {
		return nil, err
	}
	return &providerSearcher{name: "brave", base: base, run: braveSearch}, nil
}

// NewTavilySearch returns a Tavily adapter.
func NewTavilySearch(opts SearchOptions) (Searcher, error) {
	base, err := newSearchBase("tavily", opts, defaultTavilyEndpoint)
	if err != nil {
		return nil, err
	}
	return &providerSearcher{name: "tavily", base: base, run: tavilySearch}, nil
}

// NewSerpAPISearch returns a SerpAPI adapter.
func NewSerpAPISearch(opts SearchOptions) (Searcher, error) {
	base, err := newSearchBase("serpapi", opts, defaultSerpAPIEndpoint)
	if err != nil {
		return nil, err
	}
	return &providerSearcher{name: "serpapi", base: base, run: serpAPISearch}, nil
}

type searchBase struct {
	key      string
	endpoint string
	client   *http.Client
}

func newSearchBase(provider string, opts SearchOptions, defaultEndpoint string) (*searchBase, error) {
	key := strings.TrimSpace(opts.APIKey)
	if key == "" {
		return nil, fmt.Errorf("web: %s search requires an API key", provider)
	}
	endpoint := strings.TrimSpace(opts.Endpoint)
	if endpoint == "" {
		endpoint = defaultEndpoint
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("web: %s search endpoint %q must be an http(s) URL", provider, endpoint)
	}
	client := opts.Client
	if client == nil {
		timeout := opts.Timeout
		if timeout <= 0 {
			timeout = defaultSearchTimeout
		}
		client = &http.Client{Timeout: timeout}
	}
	return &searchBase{key: key, endpoint: endpoint, client: client}, nil
}

// providerSearcher binds one request/response shape to the interface.
type providerSearcher struct {
	name string
	base *searchBase
	run  func(ctx context.Context, base *searchBase, query string, count int) ([]SearchResult, error)
}

// Name implements Searcher.
func (s *providerSearcher) Name() string { return s.name }

// Search implements Searcher.
func (s *providerSearcher) Search(ctx context.Context, query string, count int) ([]SearchResult, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, fmt.Errorf("web: search query is required")
	}
	if count <= 0 {
		count = 5
	}
	results, err := s.run(ctx, s.base, query, count)
	if err != nil {
		return nil, err
	}
	results = normalizeResults(results)
	if len(results) > count {
		results = results[:count]
	}
	return results, nil
}

func braveSearch(ctx context.Context, base *searchBase, query string, count int) ([]SearchResult, error) {
	endpoint, err := withQuery(base.endpoint, map[string]string{
		"q":     query,
		"count": strconv.Itoa(count),
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Subscription-Token", base.key)
	var payload struct {
		Web struct {
			Results []struct {
				Title       string `json:"title"`
				URL         string `json:"url"`
				Description string `json:"description"`
			} `json:"results"`
		} `json:"web"`
	}
	if err := doJSON(base.client, req, &payload); err != nil {
		return nil, fmt.Errorf("web: brave search: %w", err)
	}
	results := make([]SearchResult, 0, len(payload.Web.Results))
	for _, item := range payload.Web.Results {
		results = append(results, SearchResult{Title: item.Title, URL: item.URL, Snippet: item.Description})
	}
	return results, nil
}

func tavilySearch(ctx context.Context, base *searchBase, query string, count int) ([]SearchResult, error) {
	body, err := json.Marshal(map[string]any{
		"query":       query,
		"max_results": count,
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+base.key)
	var payload struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Content string `json:"content"`
		} `json:"results"`
	}
	if err := doJSON(base.client, req, &payload); err != nil {
		return nil, fmt.Errorf("web: tavily search: %w", err)
	}
	results := make([]SearchResult, 0, len(payload.Results))
	for _, item := range payload.Results {
		results = append(results, SearchResult{Title: item.Title, URL: item.URL, Snippet: item.Content})
	}
	return results, nil
}

func serpAPISearch(ctx context.Context, base *searchBase, query string, count int) ([]SearchResult, error) {
	endpoint, err := withQuery(base.endpoint, map[string]string{
		"engine":  "google",
		"q":       query,
		"num":     strconv.Itoa(count),
		"api_key": base.key,
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	var payload struct {
		Organic []struct {
			Title   string `json:"title"`
			Link    string `json:"link"`
			Snippet string `json:"snippet"`
		} `json:"organic_results"`
		Error string `json:"error"`
	}
	if err := doJSON(base.client, req, &payload); err != nil {
		return nil, fmt.Errorf("web: serpapi search: %w", err)
	}
	if payload.Error != "" {
		return nil, fmt.Errorf("web: serpapi search: %s", payload.Error)
	}
	results := make([]SearchResult, 0, len(payload.Organic))
	for _, item := range payload.Organic {
		results = append(results, SearchResult{Title: item.Title, URL: item.Link, Snippet: item.Snippet})
	}
	return results, nil
}

// withQuery appends query parameters to an endpoint that may already
// carry some.
func withQuery(endpoint string, params map[string]string) (string, error) {
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return "", fmt.Errorf("web: endpoint %q: %w", endpoint, err)
	}
	query := parsed.Query()
	for name, value := range params {
		query.Set(name, value)
	}
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

// doJSON sends a request and decodes a JSON response. A provider error
// body is included in the message, trimmed, because it is what explains
// a 401 or a quota rejection.
func doJSON(client *http.Client, req *http.Request, out any) error {
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, searchBodyLimit))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		text := strings.TrimSpace(string(body))
		if len(text) > 256 {
			text = text[:256] + "..."
		}
		if text == "" {
			return fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, text)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

// normalizeResults drops entries without a URL and caps snippets so one
// verbose provider cannot flood the context.
func normalizeResults(results []SearchResult) []SearchResult {
	out := make([]SearchResult, 0, len(results))
	for _, item := range results {
		item.URL = strings.TrimSpace(item.URL)
		if item.URL == "" {
			continue
		}
		item.Title = strings.TrimSpace(item.Title)
		item.Snippet = strings.Join(strings.Fields(item.Snippet), " ")
		if utf8.RuneCountInString(item.Snippet) > 500 {
			item.Snippet = string([]rune(item.Snippet)[:500]) + "..."
		}
		if item.Snippet == "" {
			item.Snippet = "(no snippet)"
		}
		out = append(out, item)
	}
	return out
}
