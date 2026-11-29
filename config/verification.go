package config

import (
	"fmt"
	"strings"
)

// Verification modes. The mode decides when the harness runs the
// project's checks after the agent changes the workspace.
const (
	// VerificationBeforeSettle runs the checks once, when the agent is
	// about to finish. It is the cheapest useful default.
	VerificationBeforeSettle = "before_settle"
	// VerificationEachTurn runs the checks after every turn that
	// changed the workspace, and again before settling if the last
	// change was not verified. It gives faster feedback at a higher
	// cost.
	VerificationEachTurn = "each_turn"
)

// Verification failure handling.
const (
	// VerificationContinue feeds the failure back and lets the agent
	// keep working.
	VerificationContinue = "continue"
	// VerificationReport records the failure but does not force another
	// turn. The run may settle with the failure visible in the report.
	VerificationReport = "report"
)

// Verification defaults.
const (
	DefaultVerificationTimeoutSeconds = 300
	DefaultVerificationMaxAttempts    = 2
	MaxVerificationAttempts           = 5
	MaxVerificationTimeoutSeconds     = 3600
)

// VerificationConfig configures the post-change verification loop.
//
// A nil pointer means verification is not configured. When the pointer
// is present, verification is enabled unless Enabled is explicitly
// false. Commands come only from trusted configuration; the model never
// supplies them.
type VerificationConfig struct {
	// Enabled turns a configured block off without deleting it. It is
	// mainly useful for a profile that inherits a global default.
	Enabled *bool `json:"enabled,omitempty"`
	// Mode is "before_settle" (default) or "each_turn".
	Mode string `json:"mode,omitempty"`
	// Commands are the checks to run. An explicit list wins over
	// AutoDetect.
	Commands []VerificationCommand `json:"commands,omitempty"`
	// AutoDetect fills Commands from the project type when the list is
	// empty.
	AutoDetect bool `json:"auto_detect,omitempty"`
	// MaxAttempts bounds consecutive failure feedback cycles. Zero uses
	// the default (2).
	MaxAttempts int `json:"max_attempts,omitempty"`
	// OnFailure is "continue" (default) or "report".
	OnFailure string `json:"on_failure,omitempty"`
}

// VerificationCommand is one project check.
type VerificationCommand struct {
	// Name identifies the command in reports and prompts.
	Name string `json:"name"`
	// Command is run by /bin/bash -c in the project root.
	Command string `json:"command"`
	// TimeoutSeconds bounds one run. Zero uses the default (300).
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
}

// IsEnabled reports whether the block exists and was not explicitly
// disabled.
func (c *VerificationConfig) IsEnabled() bool {
	if c == nil {
		return false
	}
	return c.Enabled == nil || *c.Enabled
}

// Normalize returns a copy with defaults filled in. It never mutates the
// receiver, so a config loaded from disk keeps exactly what the user
// wrote.
func (c *VerificationConfig) Normalize() VerificationConfig {
	if c == nil {
		return VerificationConfig{}
	}
	out := *c
	out.Commands = append([]VerificationCommand(nil), c.Commands...)
	if out.Mode == "" {
		out.Mode = VerificationBeforeSettle
	}
	if out.OnFailure == "" {
		out.OnFailure = VerificationContinue
	}
	if out.MaxAttempts == 0 {
		out.MaxAttempts = DefaultVerificationMaxAttempts
	}
	for i := range out.Commands {
		if out.Commands[i].TimeoutSeconds == 0 {
			out.Commands[i].TimeoutSeconds = DefaultVerificationTimeoutSeconds
		}
	}
	return out
}

// Validate checks a configuration after defaults are applied. A
// disabled block is valid even when it carries no commands.
func (c *VerificationConfig) Validate() error {
	normalized := c.Normalize()
	if !normalized.IsEnabled() {
		return nil
	}
	switch normalized.Mode {
	case VerificationBeforeSettle, VerificationEachTurn:
	default:
		return fmt.Errorf("mode %q must be %q or %q",
			normalized.Mode, VerificationBeforeSettle, VerificationEachTurn)
	}
	switch normalized.OnFailure {
	case VerificationContinue, VerificationReport:
	default:
		return fmt.Errorf("on_failure %q must be %q or %q",
			normalized.OnFailure, VerificationContinue, VerificationReport)
	}
	if normalized.MaxAttempts < 1 || normalized.MaxAttempts > MaxVerificationAttempts {
		return fmt.Errorf("max_attempts must be between 1 and %d", MaxVerificationAttempts)
	}
	if len(normalized.Commands) == 0 && !normalized.AutoDetect {
		return fmt.Errorf("commands must not be empty unless auto_detect is true")
	}
	seen := make(map[string]bool, len(normalized.Commands))
	for i, command := range normalized.Commands {
		name := strings.TrimSpace(command.Name)
		if name == "" {
			return fmt.Errorf("commands[%d].name must not be empty", i)
		}
		if len(name) > 80 || strings.ContainsAny(name, "\r\n") {
			return fmt.Errorf("commands[%d].name is invalid", i)
		}
		if seen[name] {
			return fmt.Errorf("commands[%d].name %q appears more than once", i, name)
		}
		seen[name] = true
		if strings.TrimSpace(command.Command) == "" {
			return fmt.Errorf("commands[%d].command must not be empty", i)
		}
		if command.TimeoutSeconds < 1 || command.TimeoutSeconds > MaxVerificationTimeoutSeconds {
			return fmt.Errorf("commands[%d].timeout_seconds must be between 1 and %d",
				i, MaxVerificationTimeoutSeconds)
		}
	}
	return nil
}
