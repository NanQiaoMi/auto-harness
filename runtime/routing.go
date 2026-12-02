package runtime

import (
	"context"
	"strings"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/contextmgr"
	"github.com/NanQiaoMi/auto-harness/llm"
)

// routingOptions is the resolved model routing policy.
type routingOptions struct {
	// Fallbacks are the models tried after the primary, in order. The
	// primary itself is never repeated in the list.
	Fallbacks []string
	// UtilityModel serves compaction and other background calls. Empty
	// keeps the main model.
	UtilityModel string
	// MaxUSDPerRun bounds one run's estimated cost. Zero means no limit.
	MaxUSDPerRun float64
	// Health is shared by the agents this runtime builds, so a model
	// that just failed is not immediately retried by a delegated agent.
	Health *llm.Health
}

// loadRouting validates the routing block and resolves its defaults.
//
// An absent block is valid: the harness then uses the configured model
// with no fallbacks and no cost limit. The health tracker exists either
// way, because a provider failure is worth remembering even without
// configured fallbacks.
func loadRouting(cfg *config.Config) (*routingOptions, error) {
	options := &routingOptions{Health: llm.NewHealth()}
	if cfg == nil {
		return options, nil
	}
	// The allowlist bounds the routing targets, and it is checked even
	// when there is no routing block: an allowlist with a forbidden
	// model is a configuration error either way, and loadRouting is the
	// entry point every assembly uses.
	if err := cfg.ValidateModelAllowlist(); err != nil {
		return nil, err
	}
	if cfg.Routing == nil {
		return options, nil
	}
	if err := cfg.Routing.Validate(); err != nil {
		return nil, err
	}
	normalized := cfg.Routing.Normalize()
	seen := map[string]bool{strings.TrimSpace(cfg.Model): true}
	for _, model := range normalized.Fallbacks {
		if seen[model] {
			continue
		}
		seen[model] = true
		options.Fallbacks = append(options.Fallbacks, model)
	}
	options.UtilityModel = normalized.UtilityModel
	options.MaxUSDPerRun = normalized.LimitUSD()
	return options, nil
}

// adoptPrimary applies routing.primary when the user did not name a model
// through the CLI or a profile. An explicit choice always wins; the
// routing block is the declarative default, not an override.
//
// A configured base URL means a gateway, where a model ID that looks
// Anthropic-shaped may still be served over the OpenAI protocol. In that
// case the provider is left alone; otherwise it follows the model.
func adoptPrimary(cfg *config.Config, explicit bool) {
	if cfg == nil || cfg.Routing == nil || explicit {
		return
	}
	primary := cfg.Routing.Normalize().Primary
	if primary == "" || primary == cfg.Model {
		return
	}
	cfg.Model = primary
	if cfg.BaseURL == "" {
		cfg.Provider = llm.GuessProvider(primary)
	}
}

// utilityModelFor returns the model background work should use.
func utilityModelFor(routing *routingOptions, main string) string {
	if routing != nil && routing.UtilityModel != "" {
		return routing.UtilityModel
	}
	return main
}

// summarizeWithRoutes compacts on the utility model when one is
// configured. A utility model that cannot be resolved (no provider, no
// key) falls back to the main model instead of breaking compaction, and
// says so once through logf.
func summarizeWithRoutes(reg *llm.Registry, routing *routingOptions, main string, logf func(string, ...any), ctx context.Context, messages []llm.Message, maxTokens int) (string, error) {
	model := utilityModelFor(routing, main)
	provider, err := reg.ProviderFor(model, "")
	if err != nil && model != main {
		if logf != nil {
			logf("utility model %q is unavailable (%v); summarizing with %q", model, err, main)
		}
		model = main
		provider, err = reg.ProviderFor(model, "")
	}
	if err != nil {
		return "", err
	}
	return contextmgr.SummarizeOnce(ctx, provider, model, messages, maxTokens)
}
