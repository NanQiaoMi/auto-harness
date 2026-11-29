package config

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRoutingNormalizeAndLimit(t *testing.T) {
	r := &RoutingConfig{
		Primary:      "  claude-sonnet-5-5 ",
		Fallbacks:    []string{" gpt-5.2 ", "deepseek-chat"},
		UtilityModel: " claude-haiku-5-5 ",
	}
	n := r.Normalize()
	if n.Primary != "claude-sonnet-5-5" || n.UtilityModel != "claude-haiku-5-5" {
		t.Fatalf("normalize = %+v", n)
	}
	if n.Fallbacks[0] != "gpt-5.2" {
		t.Fatalf("fallbacks = %v", n.Fallbacks)
	}
	if n.LimitUSD() != 0 {
		t.Fatalf("nil limit = %v, want 0", n.LimitUSD())
	}
	if r.Primary != "  claude-sonnet-5-5 " {
		t.Fatal("Normalize mutated the receiver")
	}
	limit := 2.0
	r.MaxUSDPerRun = &limit
	if r.LimitUSD() != 2 {
		t.Fatalf("limit = %v, want 2", r.LimitUSD())
	}
}

func TestRoutingValidate(t *testing.T) {
	limit := 1.5
	base := RoutingConfig{
		Primary:      "claude-sonnet-5-5",
		Fallbacks:    []string{"gpt-5.2"},
		UtilityModel: "claude-haiku-5-5",
		MaxUSDPerRun: &limit,
	}
	if err := base.Validate(); err != nil {
		t.Fatalf("valid routing rejected: %v", err)
	}
	if err := (&RoutingConfig{}).Validate(); err != nil {
		t.Fatalf("empty routing rejected: %v", err)
	}
	zero := 0.0
	if err := (&RoutingConfig{MaxUSDPerRun: &zero}).Validate(); err != nil {
		t.Fatalf("zero limit rejected: %v", err)
	}

	negative := -1.0
	cases := []RoutingConfig{
		{Primary: "a", Fallbacks: []string{"a"}},
		{Fallbacks: []string{"b", "b"}},
		{Primary: "with space"},
		{Fallbacks: []string{""}},
		{Fallbacks: []string{"a\tb"}},
		{UtilityModel: "bad model"},
		{MaxUSDPerRun: &negative},
	}
	for _, c := range cases {
		if err := c.Validate(); err == nil {
			t.Errorf("Validate(%+v) = nil, want error", c)
		}
	}
}

func TestRoutingMerge(t *testing.T) {
	limit := 2.0
	base := &RoutingConfig{
		Primary:      "claude-sonnet-5-5",
		Fallbacks:    []string{"gpt-5.2", "deepseek-chat"},
		UtilityModel: "claude-haiku-5-5",
		MaxUSDPerRun: &limit,
	}
	overlay := &RoutingConfig{
		Fallbacks: []string{"qwen3-coder"},
	}
	merged := base.Merge(overlay)
	if merged.Primary != "claude-sonnet-5-5" {
		t.Errorf("primary = %q, want the base value", merged.Primary)
	}
	if len(merged.Fallbacks) != 1 || merged.Fallbacks[0] != "qwen3-coder" {
		t.Errorf("fallbacks = %v, want the overlay list", merged.Fallbacks)
	}
	if merged.UtilityModel != "claude-haiku-5-5" || merged.LimitUSD() != 2 {
		t.Errorf("merged = %+v", merged)
	}

	// An explicit empty list clears the inherited fallbacks, while an
	// explicit zero disables the inherited limit.
	cleared := base.Merge(&RoutingConfig{Fallbacks: []string{}, MaxUSDPerRun: &zeroLimit})
	if cleared.Fallbacks == nil || len(cleared.Fallbacks) != 0 {
		t.Errorf("fallbacks = %v, want an empty list", cleared.Fallbacks)
	}
	if cleared.LimitUSD() != 0 {
		t.Errorf("limit = %v, want 0", cleared.LimitUSD())
	}

	if got := (*RoutingConfig)(nil).Merge(overlay); got == nil || got.Fallbacks[0] != "qwen3-coder" {
		t.Errorf("nil base merge = %+v", got)
	}
	if got := base.Merge(nil); got == nil || got.Primary != base.Primary {
		t.Errorf("nil overlay merge = %+v", got)
	}
	if got := (*RoutingConfig)(nil).Merge(nil); got != nil {
		t.Errorf("nil merge = %+v, want nil", got)
	}
}

var zeroLimit = 0.0

func TestRoutingJSON(t *testing.T) {
	var cfg struct {
		Routing *RoutingConfig `json:"routing"`
	}
	data := []byte(`{"routing":{"primary":"claude-sonnet-5-5","fallbacks":["gpt-5.2"],"utility_model":"claude-haiku-5-5","max_usd_per_run":2}}`)
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Routing == nil || cfg.Routing.LimitUSD() != 2 || cfg.Routing.Utility() != "claude-haiku-5-5" {
		t.Fatalf("routing = %+v", cfg.Routing)
	}
	if !strings.Contains(strings.Join(cfg.Routing.Fallbacks, ","), "gpt-5.2") {
		t.Fatalf("fallbacks = %v", cfg.Routing.Fallbacks)
	}
}
