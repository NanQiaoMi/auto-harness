package runtime

import (
	"fmt"
	"os"
	"strings"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/egress"
	"github.com/NanQiaoMi/auto-harness/tools"
	"github.com/NanQiaoMi/auto-harness/web"
)

// buildWebTools assembles the web tool surface for one run.
//
// Fetching is on unless the configuration turns it off. Searching is
// only present when a provider and a key are configured: a tool that
// cannot work would waste a model turn and teach the model the wrong
// thing about the environment.
func buildWebTools(cfg *config.Config, quiet bool, policy *egress.Policy) ([]*tools.Tool, error) {
	var webCfg *config.WebConfig
	if cfg != nil {
		webCfg = cfg.Web
	}
	if err := webCfg.Validate(); err != nil {
		return nil, err
	}

	var out []*tools.Tool
	var fetchCfg *config.WebFetchConfig
	if webCfg != nil {
		fetchCfg = webCfg.Fetch
	}
	if fetchCfg.IsEnabled() {
		fetcher := web.NewFetcher(web.FetchOptions{
			Timeout:      fetchCfg.Timeout(),
			MaxBytes:     fetchCfg.BodyLimit(),
			MaxRedirects: fetchCfg.RedirectLimit(),
			AllowPrivate: fetchCfg.AllowsPrivate(),
			Allow:        allowFetch(policy),
		})
		out = append(out, tools.NewWebFetchTool(fetcher))
	}

	var searchCfg *config.WebSearchConfig
	if webCfg != nil {
		searchCfg = webCfg.Search
	}
	if searchCfg == nil || strings.TrimSpace(searchCfg.Provider) == "" {
		return out, nil
	}
	key := searchCfg.Key()
	if key == "" {
		if !quiet {
			fmt.Fprintf(os.Stderr, "[warn] web search disabled: provider %q needs %s\n",
				searchCfg.Provider, searchCfg.KeyEnv())
		}
		return out, nil
	}
	opts := web.SearchOptions{APIKey: key, Endpoint: searchCfg.Endpoint}
	var searcher web.Searcher
	var err error
	switch strings.ToLower(strings.TrimSpace(searchCfg.Provider)) {
	case "brave":
		searcher, err = web.NewBraveSearch(opts)
	case "tavily":
		searcher, err = web.NewTavilySearch(opts)
	case "serpapi":
		searcher, err = web.NewSerpAPISearch(opts)
	default:
		return nil, fmt.Errorf("web: unknown search provider %q", searchCfg.Provider)
	}
	if err != nil {
		return nil, err
	}
	if tool := tools.NewWebSearchTool(searcher); tool != nil {
		out = append(out, tool)
	}
	return out, nil
}

// webSummary is the /profile line for the web tools.
func webSummary(cfg *config.Config) string {
	fetch := "on"
	search := "off"
	if cfg != nil && cfg.Web != nil {
		if cfg.Web.Fetch != nil && !cfg.Web.Fetch.IsEnabled() {
			fetch = "off"
		}
		if cfg.Web.Search != nil && strings.TrimSpace(cfg.Web.Search.Provider) != "" {
			search = strings.ToLower(strings.TrimSpace(cfg.Web.Search.Provider))
		}
	}
	return fmt.Sprintf("fetch %s, search %s", fetch, search)
}
