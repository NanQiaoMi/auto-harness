package config

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestGuardDefaultsAndNormalize(t *testing.T) {
	var absent *GuardConfig
	if !absent.IsEnabled() {
		t.Error("an absent guard block must be enabled by default")
	}
	defaults := absent.Normalize()
	if defaults.RepeatWindow != DefaultGuardRepeatWindow ||
		defaults.RepeatThreshold != DefaultGuardRepeatThreshold ||
		defaults.StallTurns != DefaultGuardStallTurns {
		t.Fatalf("defaults = %#v", defaults)
	}

	configured := &GuardConfig{RepeatWindow: 12, RepeatThreshold: 4, StallTurns: 6}
	normalized := configured.Normalize()
	if normalized.RepeatWindow != 12 || normalized.RepeatThreshold != 4 || normalized.StallTurns != 6 {
		t.Fatalf("normalized = %#v", normalized)
	}
	if configured.RepeatWindow != 12 {
		t.Error("Normalize mutated its receiver")
	}
}

func TestGuardDisabledIgnoresInvalidValues(t *testing.T) {
	cfg := &GuardConfig{Enabled: boolPointer(false), RepeatWindow: 1, RepeatThreshold: 99, StallTurns: 0}
	if cfg.IsEnabled() {
		t.Fatal("enabled = true, want false")
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("a disabled block failed validation: %v", err)
	}
}

func TestGuardValidate(t *testing.T) {
	tests := []struct {
		name string
		cfg  *GuardConfig
		want string
	}{
		{"threshold", &GuardConfig{RepeatThreshold: 1}, "repeat_threshold"},
		{"window below threshold", &GuardConfig{RepeatWindow: 3, RepeatThreshold: 4}, "repeat_window"},
		{"window too large", &GuardConfig{RepeatWindow: MaxGuardRepeatWindow + 1}, "repeat_window"},
		{"stall too small", &GuardConfig{StallTurns: 1}, "stall_turns"},
		{"stall too large", &GuardConfig{StallTurns: MaxGuardStallTurns + 1}, "stall_turns"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := test.cfg.Validate()
			if err == nil {
				t.Fatalf("expected an error containing %q", test.want)
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Errorf("error = %v, want it to mention %q", err, test.want)
			}
		})
	}
}

func TestGuardConfigJSONAndMerge(t *testing.T) {
	raw := []byte(`{
		"guard": {
			"enabled": true,
			"repeat_window": 12,
			"repeat_threshold": 4,
			"stall_turns": 6
		}
	}`)
	var src Config
	if err := json.Unmarshal(raw, &src); err != nil {
		t.Fatal(err)
	}
	var dst Config
	merge(&dst, src)
	if dst.Guard == nil || src.Guard == nil {
		t.Fatalf("guard block was not copied: %#v", dst.Guard)
	}
	if !dst.Guard.IsEnabled() || dst.Guard.RepeatWindow != 12 ||
		dst.Guard.RepeatThreshold != 4 || dst.Guard.StallTurns != 6 {
		t.Errorf("guard = %#v", dst.Guard)
	}
}
