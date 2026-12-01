package config

import (
	"path/filepath"
	"strings"
)

// Audit defaults and bounds.
const (
	// DefaultAuditMaxFileBytes is the rotation threshold used when
	// max_file_bytes is absent. Eight MiB keeps a single file small
	// enough to copy, tail and inspect without splitting a day's log by
	// hand. Set max_file_bytes to 0 to keep one growable file.
	DefaultAuditMaxFileBytes int64 = 8 << 20
	// MaxAuditKeepFiles bounds keep_files so a typo cannot pin an absurd
	// number of rotated files.
	MaxAuditKeepFiles = 10000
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
	// Rotated generations sit next to it as <stem>.000001<suffix>.
	Path string `json:"path,omitempty"`
	// MaxFileBytes is the size at which the active file is rotated
	// before the next entry is written. Nil uses
	// DefaultAuditMaxFileBytes; an explicit 0 disables rotation. A
	// pointer is needed because absent and 0 mean different things here.
	MaxFileBytes *int64 `json:"max_file_bytes,omitempty"`
	// KeepFiles is how many rotated generations to retain. Nil or 0
	// keeps every generation; when set, each rotation deletes the oldest
	// generations beyond the count.
	KeepFiles *int `json:"keep_files,omitempty"`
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

// MaxFileSize is the rotation threshold in bytes. Zero disables rotation;
// nil selects DefaultAuditMaxFileBytes. A negative value is treated as zero.
func (c *AuditConfig) MaxFileSize() int64 {
	if c == nil || c.MaxFileBytes == nil {
		return DefaultAuditMaxFileBytes
	}
	if *c.MaxFileBytes < 0 {
		return 0
	}
	return *c.MaxFileBytes
}

// KeepFileCount is how many rotated generations to retain. Zero keeps all.
func (c *AuditConfig) KeepFileCount() int {
	if c == nil || c.KeepFiles == nil || *c.KeepFiles <= 0 {
		return 0
	}
	if *c.KeepFiles > MaxAuditKeepFiles {
		return MaxAuditKeepFiles
	}
	return *c.KeepFiles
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
	if over.MaxFileBytes != nil {
		value := *over.MaxFileBytes
		merged.MaxFileBytes = &value
	}
	if over.KeepFiles != nil {
		value := *over.KeepFiles
		merged.KeepFiles = &value
	}
	return &merged
}
