package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// MemoryConfig controls durable notes across runs.
//
// Memory is on by default: a run recalls a few relevant notes into the
// prompt, and a settled run asks the utility model for new durable
// notes. Everything stays in local JSONL files; extraction reads the
// user's and the assistant's words, not tool output.
type MemoryConfig struct {
	// Enabled turns memory off for this run. Nil means on.
	Enabled *bool `json:"enabled,omitempty"`
	// Extract turns automatic extraction on a settled run off. Nil
	// means on; memory tools still work when extraction is off.
	Extract *bool `json:"extract,omitempty"`
	// Dir is the memory directory. Empty means ~/.harness/memory.
	Dir string `json:"dir,omitempty"`
	// Recall is how many notes one prompt recalls. Default 5, at most 20.
	Recall int `json:"recall,omitempty"`
	// RecallTokens bounds the recalled block. Default 800.
	RecallTokens int `json:"recall_tokens,omitempty"`
	// HalfLifeDays is how quickly an old note loses its recency
	// weight. Default 30.
	HalfLifeDays int `json:"half_life_days,omitempty"`
	// MaxRecords caps each scope (user, project, session). Default 2000.
	MaxRecords int `json:"max_records,omitempty"`
}

// Memory defaults and bounds.
const (
	DefaultMemoryRecall       = 5
	MaxMemoryRecall           = 20
	DefaultMemoryRecallTokens = 800
	MinMemoryRecallTokens     = 100
	MaxMemoryRecallTokens     = 4000
	DefaultMemoryHalfLifeDays = 30
	MaxMemoryHalfLifeDays     = 3650
	DefaultMemoryMaxRecords   = 2000
	MaxMemoryMaxRecords       = 100000
)

// IsEnabled reports whether memory is on.
func (c *MemoryConfig) IsEnabled() bool {
	return c == nil || c.Enabled == nil || *c.Enabled
}

// IsExtract reports whether a settled run extracts new notes.
func (c *MemoryConfig) IsExtract() bool {
	return c == nil || c.Extract == nil || *c.Extract
}

// Directory returns the configured directory, expanding a leading ~.
func (c *MemoryConfig) Directory() string {
	if c != nil && strings.TrimSpace(c.Dir) != "" {
		return expandHome(strings.TrimSpace(c.Dir))
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".harness", "memory")
}

func expandHome(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err == nil {
			return filepath.Join(home, strings.TrimPrefix(path, "~/"))
		}
	}
	return path
}

// RecallLimit returns the clamped number of recalled notes.
func (c *MemoryConfig) RecallLimit() int {
	if c == nil || c.Recall <= 0 {
		return DefaultMemoryRecall
	}
	if c.Recall > MaxMemoryRecall {
		return MaxMemoryRecall
	}
	return c.Recall
}

// RecallTokenLimit returns the clamped recalled-block budget.
func (c *MemoryConfig) RecallTokenLimit() int {
	if c == nil || c.RecallTokens <= 0 {
		return DefaultMemoryRecallTokens
	}
	if c.RecallTokens < MinMemoryRecallTokens {
		return MinMemoryRecallTokens
	}
	if c.RecallTokens > MaxMemoryRecallTokens {
		return MaxMemoryRecallTokens
	}
	return c.RecallTokens
}

// HalfLife returns the ranking half-life.
func (c *MemoryConfig) HalfLife() time.Duration {
	days := DefaultMemoryHalfLifeDays
	if c != nil && c.HalfLifeDays > 0 {
		days = c.HalfLifeDays
	}
	if days > MaxMemoryHalfLifeDays {
		days = MaxMemoryHalfLifeDays
	}
	return time.Duration(days) * 24 * time.Hour
}

// RecordsCap returns the clamped per-scope record cap.
func (c *MemoryConfig) RecordsCap() int {
	if c == nil || c.MaxRecords <= 0 {
		return DefaultMemoryMaxRecords
	}
	if c.MaxRecords > MaxMemoryMaxRecords {
		return MaxMemoryMaxRecords
	}
	return c.MaxRecords
}

// Merge overlays a profile block on the global one, field by field.
func (c *MemoryConfig) Merge(overlay *MemoryConfig) *MemoryConfig {
	if c == nil && overlay == nil {
		return nil
	}
	if c == nil {
		c = &MemoryConfig{}
	}
	if overlay == nil {
		return c
	}
	merged := *c
	if overlay.Enabled != nil {
		merged.Enabled = overlay.Enabled
	}
	if overlay.Extract != nil {
		merged.Extract = overlay.Extract
	}
	if strings.TrimSpace(overlay.Dir) != "" {
		merged.Dir = overlay.Dir
	}
	if overlay.Recall > 0 {
		merged.Recall = overlay.Recall
	}
	if overlay.RecallTokens > 0 {
		merged.RecallTokens = overlay.RecallTokens
	}
	if overlay.HalfLifeDays > 0 {
		merged.HalfLifeDays = overlay.HalfLifeDays
	}
	if overlay.MaxRecords > 0 {
		merged.MaxRecords = overlay.MaxRecords
	}
	return &merged
}

// Validate rejects values that would silently fall back to a default.
func (c *MemoryConfig) Validate() error {
	if c == nil {
		return nil
	}
	if c.Recall < 0 || c.Recall > MaxMemoryRecall {
		return fmt.Errorf("memory: recall must be between 0 and %d", MaxMemoryRecall)
	}
	if c.RecallTokens < 0 || c.RecallTokens > MaxMemoryRecallTokens {
		return fmt.Errorf("memory: recall_tokens must be between 0 and %d", MaxMemoryRecallTokens)
	}
	if c.HalfLifeDays < 0 || c.HalfLifeDays > MaxMemoryHalfLifeDays {
		return fmt.Errorf("memory: half_life_days must be between 0 and %d", MaxMemoryHalfLifeDays)
	}
	if c.MaxRecords < 0 || c.MaxRecords > MaxMemoryMaxRecords {
		return fmt.Errorf("memory: max_records must be between 0 and %d", MaxMemoryMaxRecords)
	}
	if dir := strings.TrimSpace(c.Dir); dir != "" {
		if info, err := os.Stat(expandHome(dir)); err == nil && !info.IsDir() {
			return fmt.Errorf("memory: dir %q is not a directory", dir)
		}
	}
	return nil
}
