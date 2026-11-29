package runtime

import (
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/config"
)

func TestLoadGuardDefaultsToEnabled(t *testing.T) {
	options, err := loadGuard(&config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if options == nil {
		t.Fatal("the guard is off without an explicit opt-out")
	}
	if options.RepeatWindow != config.DefaultGuardRepeatWindow ||
		options.RepeatThreshold != config.DefaultGuardRepeatThreshold ||
		options.StallTurns != config.DefaultGuardStallTurns {
		t.Fatalf("options = %#v", options)
	}
}

func TestLoadGuardDisabled(t *testing.T) {
	disabled := false
	options, err := loadGuard(&config.Config{Guard: &config.GuardConfig{Enabled: &disabled}})
	if err != nil {
		t.Fatal(err)
	}
	if options != nil {
		t.Fatalf("options = %#v, want nil", options)
	}
}

func TestLoadGuardConfigured(t *testing.T) {
	options, err := loadGuard(&config.Config{Guard: &config.GuardConfig{
		RepeatWindow: 10, RepeatThreshold: 4, StallTurns: 5,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if options == nil || options.RepeatWindow != 10 || options.RepeatThreshold != 4 || options.StallTurns != 5 {
		t.Fatalf("options = %#v", options)
	}
}

func TestLoadGuardRejectsBadConfig(t *testing.T) {
	_, err := loadGuard(&config.Config{Guard: &config.GuardConfig{StallTurns: 1}})
	if err == nil || !strings.Contains(err.Error(), "guard") {
		t.Fatalf("error = %v", err)
	}
}
