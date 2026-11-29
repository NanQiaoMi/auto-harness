package config

// PlanningConfig controls the initial task plan the harness asks a
// model to write before a session's first run.
//
// A nil block and a nil Enabled both mean enabled: the plan is one
// utility-model call that gives the agent a visible plan from the first
// turn. Set Enabled to false to keep the todo tool but skip the seeding
// call (for example when a cheap plan would mislead an expensive
// model).
type PlanningConfig struct {
	Enabled *bool `json:"enabled,omitempty"`
}

// IsEnabled reports whether initial plan generation should run.
func (c *PlanningConfig) IsEnabled() bool {
	return c == nil || c.Enabled == nil || *c.Enabled
}

// Merge overlays a profile block on the global one. A profile that only
// mentions other fields leaves the global setting alone.
func (c *PlanningConfig) Merge(overlay *PlanningConfig) *PlanningConfig {
	if overlay == nil || overlay.Enabled == nil {
		return c
	}
	return &PlanningConfig{Enabled: overlay.Enabled}
}

// Validate checks the block. There is nothing to reject today.
func (c *PlanningConfig) Validate() error {
	return nil
}
