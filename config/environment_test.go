package config

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestEnvironmentPromptDefault(t *testing.T) {
	var absent *EnvironmentConfig
	if !absent.PromptEnabled() {
		t.Fatal("an absent block must inject the environment prompt")
	}
	if !(&EnvironmentConfig{}).PromptEnabled() {
		t.Fatal("an empty block must inject the environment prompt")
	}
	off := false
	if (&EnvironmentConfig{Prompt: &off}).PromptEnabled() {
		t.Fatal("prompt:false must disable the block")
	}
	on := true
	if !(&EnvironmentConfig{Prompt: &on}).PromptEnabled() {
		t.Fatal("prompt:true must keep the block")
	}
}

func TestEnvironmentProbeTimeout(t *testing.T) {
	var absent *EnvironmentConfig
	if got := absent.ProbeTimeout(); got != 2*time.Second {
		t.Fatalf("default = %s", got)
	}
	if got := (&EnvironmentConfig{ProbeSeconds: 7}).ProbeTimeout(); got != 7*time.Second {
		t.Fatalf("configured = %s", got)
	}
}

func TestEnvironmentValidate(t *testing.T) {
	if err := (*EnvironmentConfig)(nil).Validate(); err != nil {
		t.Fatalf("nil: %v", err)
	}
	if err := (&EnvironmentConfig{ProbeSeconds: 1}).Validate(); err != nil {
		t.Fatalf("valid: %v", err)
	}
	if err := (&EnvironmentConfig{ProbeSeconds: -1}).Validate(); err == nil {
		t.Fatal("a negative budget must be rejected")
	}
	if err := (&EnvironmentConfig{ProbeSeconds: MaxEnvironmentProbeSeconds + 1}).Validate(); err == nil {
		t.Fatal("an oversized budget must be rejected")
	}
}

func TestEnvironmentMergeKeepsGlobalPrompt(t *testing.T) {
	off := false
	global := &EnvironmentConfig{Prompt: &off, ProbeSeconds: 6}
	merged := global.Merge(&EnvironmentConfig{ProbeSeconds: 3})
	if merged.PromptEnabled() {
		t.Fatal("the global prompt:false must survive a merge that does not set it")
	}
	if merged.ProbeSeconds != 3 {
		t.Fatalf("probe = %d", merged.ProbeSeconds)
	}
	if global.ProbeSeconds != 6 {
		t.Fatal("Merge must not mutate the receiver")
	}
}

func TestEnvironmentMergeFromAbsentGlobal(t *testing.T) {
	on := true
	var global *EnvironmentConfig
	merged := global.Merge(&EnvironmentConfig{Prompt: &on, ProbeSeconds: 4})
	if merged == nil || !merged.PromptEnabled() || merged.ProbeSeconds != 4 {
		t.Fatalf("merged = %+v", merged)
	}
	if got := global.Merge(nil); got != nil {
		t.Fatalf("a nil overlay must return the receiver: %+v", got)
	}
}

func TestConfigEnvironmentSurvivesJSON(t *testing.T) {
	data := []byte(`{"environment":{"prompt":false,"probe_seconds":5}}`)
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("parse: %v", err)
	}
	if cfg.Environment == nil || cfg.Environment.PromptEnabled() {
		t.Fatalf("environment = %+v", cfg.Environment)
	}
	if cfg.Environment.ProbeSeconds != 5 {
		t.Fatalf("probe = %d", cfg.Environment.ProbeSeconds)
	}
	encoded, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(encoded), `"environment"`) {
		t.Fatalf("encoded without the block: %s", encoded)
	}
}
