package config

import (
	"encoding/json"
	"strings"
	"testing"
)

func boolPointer(value bool) *bool { return &value }

func TestVerificationNormalizeDefaults(t *testing.T) {
	cfg := &VerificationConfig{
		Commands: []VerificationCommand{{Name: "test", Command: "go test ./..."}},
	}
	normalized := cfg.Normalize()
	if normalized.Mode != VerificationBeforeSettle {
		t.Errorf("mode = %q", normalized.Mode)
	}
	if normalized.OnFailure != VerificationContinue {
		t.Errorf("on_failure = %q", normalized.OnFailure)
	}
	if normalized.MaxAttempts != DefaultVerificationMaxAttempts {
		t.Errorf("max_attempts = %d", normalized.MaxAttempts)
	}
	if normalized.Commands[0].TimeoutSeconds != DefaultVerificationTimeoutSeconds {
		t.Errorf("timeout = %d", normalized.Commands[0].TimeoutSeconds)
	}
	if cfg.Commands[0].TimeoutSeconds != 0 {
		t.Error("Normalize mutated the receiver")
	}
}

func TestVerificationIsEnabled(t *testing.T) {
	if (*VerificationConfig)(nil).IsEnabled() {
		t.Error("nil config is enabled")
	}
	if !(&VerificationConfig{}).IsEnabled() {
		t.Error("a present block should default to enabled")
	}
	if (&VerificationConfig{Enabled: boolPointer(false)}).IsEnabled() {
		t.Error("an explicit false was ignored")
	}
	if !(&VerificationConfig{Enabled: boolPointer(true)}).IsEnabled() {
		t.Error("an explicit true was ignored")
	}
}

func TestVerificationValidate(t *testing.T) {
	valid := &VerificationConfig{
		Mode: VerificationEachTurn,
		Commands: []VerificationCommand{{
			Name:           "test",
			Command:        "go test ./...",
			TimeoutSeconds: 60,
		}},
		AutoDetect:  true,
		MaxAttempts: 3,
		OnFailure:   VerificationReport,
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}

	if err := (&VerificationConfig{AutoDetect: true}).Validate(); err != nil {
		t.Fatalf("auto-detect-only config rejected: %v", err)
	}
	if err := (&VerificationConfig{Enabled: boolPointer(false)}).Validate(); err != nil {
		t.Fatalf("disabled config rejected: %v", err)
	}

	tests := []struct {
		name string
		cfg  *VerificationConfig
		want string
	}{
		{"no commands", &VerificationConfig{}, "auto_detect"},
		{"bad mode", &VerificationConfig{Mode: "later", AutoDetect: true}, "mode"},
		{"bad failure", &VerificationConfig{OnFailure: "retry", AutoDetect: true}, "on_failure"},
		{"too many attempts", &VerificationConfig{AutoDetect: true, MaxAttempts: 6}, "max_attempts"},
		{"empty name", &VerificationConfig{Commands: []VerificationCommand{{Name: " ", Command: "true"}}}, "name"},
		{"long name", &VerificationConfig{Commands: []VerificationCommand{{Name: strings.Repeat("x", 81), Command: "true"}}}, "name"},
		{"duplicate name", &VerificationConfig{Commands: []VerificationCommand{
			{Name: "test", Command: "true"},
			{Name: "test", Command: "true"},
		}}, "more than once"},
		{"empty command", &VerificationConfig{Commands: []VerificationCommand{{Name: "test"}}}, "command"},
		{"timeout too large", &VerificationConfig{Commands: []VerificationCommand{{
			Name: "test", Command: "true", TimeoutSeconds: MaxVerificationTimeoutSeconds + 1,
		}}}, "timeout_seconds"},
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

func TestVerificationConfigJSONAndMerge(t *testing.T) {
	raw := []byte(`{
		"verification": {
			"enabled": true,
			"mode": "each_turn",
			"commands": [{"name": "test", "command": "go test ./...", "timeout_seconds": 60}],
			"auto_detect": true,
			"max_attempts": 3,
			"on_failure": "report"
		}
	}`)
	var src Config
	if err := json.Unmarshal(raw, &src); err != nil {
		t.Fatal(err)
	}
	var dst Config
	merge(&dst, src)
	if dst.Verification == nil || src.Verification == nil {
		t.Fatalf("verification block was not copied: %#v", dst.Verification)
	}
	if !dst.Verification.IsEnabled() || dst.Verification.Mode != VerificationEachTurn ||
		dst.Verification.MaxAttempts != 3 || dst.Verification.OnFailure != VerificationReport {
		t.Errorf("verification = %#v", dst.Verification)
	}
	if len(dst.Verification.Commands) != 1 || dst.Verification.Commands[0].TimeoutSeconds != 60 {
		t.Errorf("commands = %#v", dst.Verification.Commands)
	}
}
