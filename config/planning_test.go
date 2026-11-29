package config

import (
	"encoding/json"
	"testing"
)

func TestPlanningEnabledDefaults(t *testing.T) {
	if !((*PlanningConfig)(nil)).IsEnabled() {
		t.Fatal("a nil planning block must mean enabled")
	}
	var empty PlanningConfig
	if !empty.IsEnabled() {
		t.Fatal("an unset enabled flag must mean enabled")
	}
	off := false
	if (&PlanningConfig{Enabled: &off}).IsEnabled() {
		t.Fatal("enabled=false must disable planning")
	}
}

func TestPlanningMerge(t *testing.T) {
	off := false
	global := &PlanningConfig{Enabled: &off}
	if got := global.Merge(&PlanningConfig{}); got.IsEnabled() {
		t.Fatal("a profile without an opinion must keep the global setting")
	}
	on := true
	if got := global.Merge(&PlanningConfig{Enabled: &on}); !got.IsEnabled() {
		t.Fatal("a profile must be able to enable planning over the global block")
	}
	if got := ((*PlanningConfig)(nil)).Merge(&PlanningConfig{Enabled: &off}); got.IsEnabled() {
		t.Fatal("a profile must be able to disable planning with no global block")
	}
}

func TestPlanningParsesFromJSON(t *testing.T) {
	var cfg Config
	if err := json.Unmarshal([]byte(`{"planning":{"enabled":false}}`), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Planning == nil || cfg.Planning.IsEnabled() {
		t.Fatalf("planning = %+v", cfg.Planning)
	}
}
