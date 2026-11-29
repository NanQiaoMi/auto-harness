package config

import (
	"fmt"
	"strings"
)

// RoutingConfig selects the models a harness uses and bounds one run's
// estimated cost.
//
// It is the policy that sits above a single model choice: the primary
// model, the ordered fallbacks tried when it cannot serve a request, and
// the utility model used for background work such as compaction. A nil
// block is valid and means "use the configured model, no fallbacks".
type RoutingConfig struct {
	// Primary is the main model. It applies only when neither the CLI nor
	// the profile names a model explicitly; an explicit choice wins.
	Primary string `json:"primary,omitempty"`
	// Fallbacks are tried in order after the primary. Duplicates and a
	// repeat of Primary are rejected.
	Fallbacks []string `json:"fallbacks,omitempty"`
	// UtilityModel serves compaction and other background calls that do
	// not need the main model. Empty keeps the main model.
	UtilityModel string `json:"utility_model,omitempty"`
	// MaxUSDPerRun bounds the estimated cost of one run. Nil means no
	// limit; zero disables a limit inherited from a lower layer.
	MaxUSDPerRun *float64 `json:"max_usd_per_run,omitempty"`
}

// Normalize returns a copy with surrounding whitespace removed. It never
// mutates the receiver.
func (c *RoutingConfig) Normalize() RoutingConfig {
	out := RoutingConfig{}
	if c == nil {
		return out
	}
	out = *c
	out.Primary = strings.TrimSpace(out.Primary)
	out.UtilityModel = strings.TrimSpace(out.UtilityModel)
	if c.Fallbacks != nil {
		out.Fallbacks = make([]string, len(c.Fallbacks))
		for i, model := range c.Fallbacks {
			out.Fallbacks[i] = strings.TrimSpace(model)
		}
	}
	return out
}

// IsEmpty reports whether the block selects or limits nothing.
func (c *RoutingConfig) IsEmpty() bool {
	if c == nil {
		return true
	}
	n := c.Normalize()
	return n.Primary == "" && len(n.Fallbacks) == 0 &&
		n.UtilityModel == "" && n.MaxUSDPerRun == nil
}

// Utility returns the utility model, or an empty string when the block
// does not name one.
func (c *RoutingConfig) Utility() string {
	if c == nil {
		return ""
	}
	return strings.TrimSpace(c.UtilityModel)
}

// LimitUSD returns the per-run cost limit. Zero means no limit.
func (c *RoutingConfig) LimitUSD() float64 {
	if c == nil || c.MaxUSDPerRun == nil {
		return 0
	}
	return *c.MaxUSDPerRun
}

// Merge folds an overlay (a profile) over this block.
//
// A field the overlay leaves empty keeps the base value, so a profile can
// change the fallback list without repeating the primary model, or set a
// tighter cost limit without restating the routing topology. A non-nil
// Fallbacks slice replaces the base list: an explicit empty array clears
// it.
func (c *RoutingConfig) Merge(overlay *RoutingConfig) *RoutingConfig {
	if c == nil && overlay == nil {
		return nil
	}
	out := c.Normalize()
	if overlay == nil {
		return &out
	}
	o := overlay.Normalize()
	if o.Primary != "" {
		out.Primary = o.Primary
	}
	if o.Fallbacks != nil {
		// make + copy keeps an explicit empty list distinct from an
		// absent one: appending zero items to nil would erase the
		// "clear the fallbacks" instruction.
		out.Fallbacks = make([]string, len(o.Fallbacks))
		copy(out.Fallbacks, o.Fallbacks)
	}
	if o.UtilityModel != "" {
		out.UtilityModel = o.UtilityModel
	}
	if o.MaxUSDPerRun != nil {
		out.MaxUSDPerRun = o.MaxUSDPerRun
	}
	return &out
}

// Validate checks model IDs and the cost limit.
func (c *RoutingConfig) Validate() error {
	if c == nil {
		return nil
	}
	n := c.Normalize()
	seen := map[string]string{}
	check := func(field, model string) error {
		if model == "" {
			return nil
		}
		if strings.ContainsAny(model, " \t\r\n") {
			return fmt.Errorf("routing: %s model %q must not contain whitespace", field, model)
		}
		if previous, ok := seen[model]; ok {
			return fmt.Errorf("routing: %s duplicates %s (%q)", field, previous, model)
		}
		seen[model] = field
		return nil
	}
	if err := check("primary", n.Primary); err != nil {
		return err
	}
	for i, model := range n.Fallbacks {
		if model == "" {
			return fmt.Errorf("routing: fallbacks[%d] is empty", i)
		}
		if err := check(fmt.Sprintf("fallbacks[%d]", i), model); err != nil {
			return err
		}
	}
	if n.UtilityModel != "" && strings.ContainsAny(n.UtilityModel, " \t\r\n") {
		return fmt.Errorf("routing: utility_model %q must not contain whitespace", n.UtilityModel)
	}
	if n.MaxUSDPerRun != nil && *n.MaxUSDPerRun < 0 {
		return fmt.Errorf("routing: max_usd_per_run must not be negative")
	}
	return nil
}
