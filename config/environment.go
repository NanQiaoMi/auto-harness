package config

import (
	"fmt"
	"time"
)

// EnvironmentConfig controls how the harness describes the machine it runs
// on.
//
// The probe answers "where am I" once instead of letting every subsystem
// guess: the doctor command, the verification loop, a pack's requirements
// and the system prompt all read the same answer. The prompt block is on by
// default because a model that knows the shell, the sandbox and the
// available binaries makes fewer wrong guesses; it is stable for a session,
// so it does not move the prompt-cache prefix.
type EnvironmentConfig struct {
	// Prompt injects the <environment> block into the system prompt. Nil
	// means on.
	Prompt *bool `json:"prompt,omitempty"`
	// ProbeSeconds bounds the probe behind the prompt block. Default 2.
	// The prompt block uses the fast probe, which never runs a command,
	// so this only matters on a very slow filesystem.
	ProbeSeconds int `json:"probe_seconds,omitempty"`
}

// Environment probe defaults and bounds.
const (
	DefaultEnvironmentProbeSeconds = 2
	MaxEnvironmentProbeSeconds     = 30
)

// PromptEnabled reports whether the environment block belongs in the
// system prompt.
func (c *EnvironmentConfig) PromptEnabled() bool {
	return c == nil || c.Prompt == nil || *c.Prompt
}

// ProbeTimeout is the probe budget for the prompt block.
func (c *EnvironmentConfig) ProbeTimeout() time.Duration {
	seconds := DefaultEnvironmentProbeSeconds
	if c != nil && c.ProbeSeconds > 0 {
		seconds = c.ProbeSeconds
	}
	return time.Duration(seconds) * time.Second
}

// Validate rejects an impossible probe budget.
func (c *EnvironmentConfig) Validate() error {
	if c == nil {
		return nil
	}
	if c.ProbeSeconds < 0 || c.ProbeSeconds > MaxEnvironmentProbeSeconds {
		return fmt.Errorf("environment: probe_seconds must be between 0 and %d", MaxEnvironmentProbeSeconds)
	}
	return nil
}

// Merge overlays a profile's block over the global one. A nil receiver
// means the global block was absent, so the profile block wins whole.
func (c *EnvironmentConfig) Merge(over *EnvironmentConfig) *EnvironmentConfig {
	if over == nil {
		return c
	}
	merged := EnvironmentConfig{}
	if c != nil {
		merged = *c
	}
	if over.Prompt != nil {
		value := *over.Prompt
		merged.Prompt = &value
	}
	if over.ProbeSeconds > 0 {
		merged.ProbeSeconds = over.ProbeSeconds
	}
	return &merged
}
