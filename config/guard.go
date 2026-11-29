package config

import "fmt"

// Guard defaults. The guard is a safety net, not a task policy: it
// notices a run that is repeating itself or making no progress and
// stops it before it burns the whole budget.
const (
	DefaultGuardRepeatWindow    = 8
	DefaultGuardRepeatThreshold = 3
	DefaultGuardStallTurns      = 4
	MaxGuardRepeatWindow        = 50
	MaxGuardStallTurns          = 50
)

// GuardConfig configures duplicate-call and no-progress detection.
//
// A nil pointer means the runtime uses its default configuration. A
// present block is enabled unless Enabled is explicitly false, which
// lets a profile turn off a global default.
type GuardConfig struct {
	// Enabled turns the guard off without deleting the rest of the
	// block.
	Enabled *bool `json:"enabled,omitempty"`
	// RepeatWindow is how many recent tool calls are searched for a
	// duplicate. Zero uses the default (8).
	RepeatWindow int `json:"repeat_window,omitempty"`
	// RepeatThreshold is how often the same tool call and result may
	// appear in the window before the guard intervenes. Zero uses the
	// default (3).
	RepeatThreshold int `json:"repeat_threshold,omitempty"`
	// StallTurns is how many consecutive turns may make no workspace
	// change and produce no new tool output before the guard
	// intervenes. Zero uses the default (4).
	StallTurns int `json:"stall_turns,omitempty"`
}

// IsEnabled reports whether the block enables the guard. An absent
// block is enabled: the runtime treats shipping defaults as on.
func (c *GuardConfig) IsEnabled() bool {
	if c == nil || c.Enabled == nil {
		return true
	}
	return *c.Enabled
}

// Normalize returns a copy with zero values replaced by defaults. It
// never mutates the receiver.
func (c *GuardConfig) Normalize() GuardConfig {
	out := GuardConfig{}
	if c != nil {
		out = *c
	}
	if out.RepeatWindow <= 0 {
		out.RepeatWindow = DefaultGuardRepeatWindow
	}
	if out.RepeatThreshold <= 0 {
		out.RepeatThreshold = DefaultGuardRepeatThreshold
	}
	if out.StallTurns <= 0 {
		out.StallTurns = DefaultGuardStallTurns
	}
	return out
}

// Validate checks the effective values. A disabled block is valid
// regardless of the other fields, because nothing will use them.
func (c *GuardConfig) Validate() error {
	if !c.IsEnabled() {
		return nil
	}
	n := c.Normalize()
	if n.RepeatThreshold < 2 {
		return fmt.Errorf("guard: repeat_threshold must be at least 2")
	}
	if n.RepeatWindow < n.RepeatThreshold {
		return fmt.Errorf("guard: repeat_window (%d) must be at least repeat_threshold (%d)",
			n.RepeatWindow, n.RepeatThreshold)
	}
	if n.RepeatWindow > MaxGuardRepeatWindow {
		return fmt.Errorf("guard: repeat_window must be at most %d", MaxGuardRepeatWindow)
	}
	if n.StallTurns < 2 {
		return fmt.Errorf("guard: stall_turns must be at least 2")
	}
	if n.StallTurns > MaxGuardStallTurns {
		return fmt.Errorf("guard: stall_turns must be at most %d", MaxGuardStallTurns)
	}
	return nil
}
