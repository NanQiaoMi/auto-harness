package agentprofile

import (
	"testing"

	"github.com/NanQiaoMi/auto-harness/config"
)

func TestApplyToConfigMergesEnvironment(t *testing.T) {
	off := false
	global := &config.Config{Environment: &config.EnvironmentConfig{Prompt: &off, ProbeSeconds: 8}}
	resolved := &Resolved{Profile: Profile{
		Environment: &config.EnvironmentConfig{ProbeSeconds: 3},
	}}
	resolved.ApplyToConfig(global)
	if global.Environment == nil {
		t.Fatal("environment block was dropped")
	}
	if global.Environment.PromptEnabled() {
		t.Fatal("the global prompt:false must survive a profile that does not set it")
	}
	if global.Environment.ProbeSeconds != 3 {
		t.Fatalf("probe = %d", global.Environment.ProbeSeconds)
	}
}

func TestApplyToConfigAddsEnvironmentFromScratch(t *testing.T) {
	on := true
	global := &config.Config{}
	resolved := &Resolved{Profile: Profile{
		Environment: &config.EnvironmentConfig{Prompt: &on},
	}}
	resolved.ApplyToConfig(global)
	if global.Environment == nil || !global.Environment.PromptEnabled() {
		t.Fatalf("environment = %+v", global.Environment)
	}
}

func TestProfileParsesEnvironmentBlock(t *testing.T) {
	profile, err := Parse([]byte(`{
		"schema_version": 1,
		"name": "quiet",
		"environment": {"prompt": false, "probe_seconds": 5}
	}`), "/tmp")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if profile.Environment == nil || profile.Environment.PromptEnabled() {
		t.Fatalf("environment = %+v", profile.Environment)
	}
	if profile.Environment.ProbeSeconds != 5 {
		t.Fatalf("probe = %d", profile.Environment.ProbeSeconds)
	}
}
