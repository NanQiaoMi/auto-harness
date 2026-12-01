package config

import (
	"path/filepath"
	"strings"
)

// AuditConfig controls the append-only decision log.
//
// It is on by default: an audit log that has to be enabled first is the one
// that is missing when it matters. It records decisions and outcomes — tool
// names, permission verdicts, trust and plugin loads — never prompts, tool
// arguments or file contents.
type AuditConfig struct {
	// Enabled turns the log off. Nil means on.
	Enabled *bool `json:"enabled,omitempty"`
	// Path is the log file. Empty means ~/.harness/audit/audit.jsonl.
	Path string `json:"path,omitempty"`
}

// IsEnabled reports whether the log is on.
func (c *AuditConfig) IsEnabled() bool {
	return c == nil || c.Enabled == nil || *c.Enabled
}

// FilePath is the resolved log location.
func (c *AuditConfig) FilePath() string {
	if c != nil {
		if path := strings.TrimSpace(c.Path); path != "" {
			return expandHome(path)
		}
	}
	return filepath.Join(Dir(), "audit", "audit.jsonl")
}

// Merge overlays a profile's block on the global one.
func (c *AuditConfig) Merge(over *AuditConfig) *AuditConfig {
	if over == nil {
		return c
	}
	merged := AuditConfig{}
	if c != nil {
		merged = *c
	}
	if over.Enabled != nil {
		value := *over.Enabled
		merged.Enabled = &value
	}
	if strings.TrimSpace(over.Path) != "" {
		merged.Path = over.Path
	}
	return &merged
}
