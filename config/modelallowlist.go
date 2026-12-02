package config

import (
	"fmt"
	"strings"
)

// NormalizedModelAllowlist returns the allowlist with surrounding
// whitespace removed and blank entries dropped, preserving order.
//
// A nil result means "no restriction". Callers must not read an empty
// slice as a restriction: model_allowlist is opt-in, so a deployment
// without the key keeps calling whatever model it is configured with.
func (c *Config) NormalizedModelAllowlist() []string {
	if c == nil || len(c.ModelAllowlist) == 0 {
		return nil
	}
	out := make([]string, 0, len(c.ModelAllowlist))
	for _, model := range c.ModelAllowlist {
		model = strings.TrimSpace(model)
		if model == "" {
			continue
		}
		out = append(out, model)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ModelAllowlistEmpty reports whether this configuration restricts
// nothing. It is the regression switch: an empty allowlist must leave
// every behavior exactly as it was before the constraint existed.
func (c *Config) ModelAllowlistEmpty() bool {
	return len(c.NormalizedModelAllowlist()) == 0
}

// ModelAllowed reports whether model may be requested under the
// allowlist.
//
// An empty allowlist allows everything. An empty model id is allowed
// only when there is no allowlist: a guarded provider refuses it,
// because a provider that substitutes its own default model would
// otherwise bypass the check.
func (c *Config) ModelAllowed(model string) bool {
	allowed := c.NormalizedModelAllowlist()
	if len(allowed) == 0 {
		return true
	}
	if model == "" {
		return false
	}
	for _, entry := range allowed {
		if entry == model {
			return true
		}
	}
	return false
}

// ValidateModelAllowlist checks the declarative model choices against
// the allowlist.
//
// It runs at load time, before anything is built: routing.primary,
// routing.fallbacks and routing.utility_model are used as written (a CLI
// -model does not rewrite them), so a forbidden one is a configuration
// error rather than a run that fails at the first background completion.
// The effective main model is checked separately, after CLI, profile and
// routing.primary resolution, by ValidateModelChoice.
func (c *Config) ValidateModelAllowlist() error {
	allowed := c.NormalizedModelAllowlist()
	if len(allowed) == 0 {
		return nil
	}
	for _, model := range allowed {
		if strings.ContainsAny(model, " \t\r\n") {
			return fmt.Errorf("config: model_allowlist entry %q must not contain whitespace", model)
		}
	}
	if c.Routing == nil {
		return nil
	}
	routing := c.Routing.Normalize()
	if err := c.ValidateModelChoice("routing.primary", routing.Primary); err != nil {
		return err
	}
	for i, model := range routing.Fallbacks {
		if err := c.ValidateModelChoice(fmt.Sprintf("routing.fallbacks[%d]", i), model); err != nil {
			return err
		}
	}
	return c.ValidateModelChoice("routing.utility_model", routing.UtilityModel)
}

// ValidateModelChoice reports whether one model choice is inside the
// allowlist. An empty choice is not a model and passes: callers that
// need a model (the effective main model) check for emptiness first.
func (c *Config) ValidateModelChoice(field, model string) error {
	allowed := c.NormalizedModelAllowlist()
	if len(allowed) == 0 || model == "" {
		return nil
	}
	if c.ModelAllowed(model) {
		return nil
	}
	return fmt.Errorf("config: %s model %q is not in model_allowlist (allowed: %s)",
		field, model, strings.Join(allowed, ", "))
}

// ValidateEffectiveModel checks the model this run will actually call.
//
// Unlike the routing targets, the main model can be set by a CLI flag, an
// agent profile or routing.primary after the file is loaded, so this runs
// once the final configuration is known. Empty is a refusal when an
// allowlist is set: the request would otherwise inherit a provider
// default.
func (c *Config) ValidateEffectiveModel() error {
	allowed := c.NormalizedModelAllowlist()
	if len(allowed) == 0 {
		return nil
	}
	if strings.TrimSpace(c.Model) == "" {
		return fmt.Errorf("config: model is empty but model_allowlist is set (allowed: %s)",
			strings.Join(allowed, ", "))
	}
	return c.ValidateModelChoice("model", strings.TrimSpace(c.Model))
}
