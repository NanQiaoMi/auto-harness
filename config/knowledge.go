package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// KnowledgeConfig controls the local document store behind the
// knowledge tools.
//
// Knowledge is on by default but empty until something is ingested.
// Chunks, the manifest and the index all stay under one local
// directory; ingesting a URL goes through the same fetcher the web
// tools use.
type KnowledgeConfig struct {
	// Enabled turns the knowledge tools off for this run. Nil means on.
	Enabled *bool `json:"enabled,omitempty"`
	// Dir is the store root. Empty means ~/.harness/knowledge. Each
	// project gets its own subdirectory.
	Dir string `json:"dir,omitempty"`
	// ChunkTokens is the target chunk size. Default 800, 100 to 4000.
	ChunkTokens int `json:"chunk_tokens,omitempty"`
	// ChunkOverlap is the fraction repeated between adjacent chunks.
	// Default 0.15, from 0 to 0.5. A pointer distinguishes an explicit
	// 0 from "unset".
	ChunkOverlap *float64 `json:"chunk_overlap,omitempty"`
	// MaxFileBytes skips a single file larger than this. Default 4 MiB.
	MaxFileBytes int64 `json:"max_file_bytes,omitempty"`
	// MaxDocs bounds how many documents one project stores. Default 500.
	MaxDocs int `json:"max_docs,omitempty"`
	// SearchTokens bounds the text one search returns. Default 2000.
	SearchTokens int `json:"search_tokens,omitempty"`
}

// Knowledge defaults and bounds.
const (
	DefaultKnowledgeChunkTokens = 800
	MinKnowledgeChunkTokens     = 100
	MaxKnowledgeChunkTokens     = 4000
	DefaultKnowledgeOverlap     = 0.15
	MaxKnowledgeOverlap         = 0.5
	DefaultKnowledgeFileBytes   = int64(4 << 20)
	MinKnowledgeFileBytes       = int64(1 << 10)
	MaxKnowledgeFileBytes       = int64(64 << 20)
	DefaultKnowledgeMaxDocs     = 500
	MaxKnowledgeMaxDocs         = 10000
	DefaultKnowledgeSearchToken = 2000
	MinKnowledgeSearchToken     = 200
	MaxKnowledgeSearchToken     = 16000
)

// IsEnabled reports whether the knowledge tools are on.
func (c *KnowledgeConfig) IsEnabled() bool {
	return c == nil || c.Enabled == nil || *c.Enabled
}

// Directory returns the store root, expanding a leading ~.
func (c *KnowledgeConfig) Directory() string {
	if c != nil && strings.TrimSpace(c.Dir) != "" {
		return expandHome(strings.TrimSpace(c.Dir))
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".harness", "knowledge")
}

// ChunkTokenizer returns the clamped chunk size.
func (c *KnowledgeConfig) ChunkTokenizer() int {
	if c == nil || c.ChunkTokens <= 0 {
		return DefaultKnowledgeChunkTokens
	}
	return clampInt(c.ChunkTokens, MinKnowledgeChunkTokens, MaxKnowledgeChunkTokens)
}

// ChunkOverlapFraction returns the overlap fraction.
func (c *KnowledgeConfig) ChunkOverlapFraction() float64 {
	if c == nil || c.ChunkOverlap == nil {
		return DefaultKnowledgeOverlap
	}
	value := *c.ChunkOverlap
	if value < 0 {
		return 0
	}
	if value > MaxKnowledgeOverlap {
		return MaxKnowledgeOverlap
	}
	return value
}

// FileByteLimit returns the clamped per-file size limit.
func (c *KnowledgeConfig) FileByteLimit() int64 {
	if c == nil || c.MaxFileBytes <= 0 {
		return DefaultKnowledgeFileBytes
	}
	if c.MaxFileBytes < MinKnowledgeFileBytes {
		return MinKnowledgeFileBytes
	}
	if c.MaxFileBytes > MaxKnowledgeFileBytes {
		return MaxKnowledgeFileBytes
	}
	return c.MaxFileBytes
}

// DocsCap returns the clamped document cap.
func (c *KnowledgeConfig) DocsCap() int {
	if c == nil || c.MaxDocs <= 0 {
		return DefaultKnowledgeMaxDocs
	}
	return clampInt(c.MaxDocs, 1, MaxKnowledgeMaxDocs)
}

// SearchTokenLimit returns the clamped search budget.
func (c *KnowledgeConfig) SearchTokenLimit() int {
	if c == nil || c.SearchTokens <= 0 {
		return DefaultKnowledgeSearchToken
	}
	return clampInt(c.SearchTokens, MinKnowledgeSearchToken, MaxKnowledgeSearchToken)
}

func clampInt(value, low, high int) int {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}

// Merge overlays a profile block on the global one, field by field.
func (c *KnowledgeConfig) Merge(overlay *KnowledgeConfig) *KnowledgeConfig {
	if c == nil && overlay == nil {
		return nil
	}
	if c == nil {
		c = &KnowledgeConfig{}
	}
	if overlay == nil {
		return c
	}
	merged := *c
	if overlay.Enabled != nil {
		merged.Enabled = overlay.Enabled
	}
	if strings.TrimSpace(overlay.Dir) != "" {
		merged.Dir = overlay.Dir
	}
	if overlay.ChunkTokens > 0 {
		merged.ChunkTokens = overlay.ChunkTokens
	}
	if overlay.ChunkOverlap != nil {
		merged.ChunkOverlap = overlay.ChunkOverlap
	}
	if overlay.MaxFileBytes > 0 {
		merged.MaxFileBytes = overlay.MaxFileBytes
	}
	if overlay.MaxDocs > 0 {
		merged.MaxDocs = overlay.MaxDocs
	}
	if overlay.SearchTokens > 0 {
		merged.SearchTokens = overlay.SearchTokens
	}
	return &merged
}

// Validate rejects values that would silently fall back to a default.
func (c *KnowledgeConfig) Validate() error {
	if c == nil {
		return nil
	}
	if c.ChunkTokens < 0 || c.ChunkTokens > MaxKnowledgeChunkTokens {
		return fmt.Errorf("knowledge: chunk_tokens must be between 0 and %d", MaxKnowledgeChunkTokens)
	}
	if c.ChunkTokens > 0 && c.ChunkTokens < MinKnowledgeChunkTokens {
		return fmt.Errorf("knowledge: chunk_tokens must be 0 or at least %d", MinKnowledgeChunkTokens)
	}
	if c.ChunkOverlap != nil && (*c.ChunkOverlap < 0 || *c.ChunkOverlap > MaxKnowledgeOverlap) {
		return fmt.Errorf("knowledge: chunk_overlap must be between 0 and %.1f", MaxKnowledgeOverlap)
	}
	if c.MaxFileBytes < 0 || c.MaxFileBytes > MaxKnowledgeFileBytes {
		return fmt.Errorf("knowledge: max_file_bytes must be between 0 and %d", MaxKnowledgeFileBytes)
	}
	if c.MaxFileBytes > 0 && c.MaxFileBytes < MinKnowledgeFileBytes {
		return fmt.Errorf("knowledge: max_file_bytes must be 0 or at least %d", MinKnowledgeFileBytes)
	}
	if c.MaxDocs < 0 || c.MaxDocs > MaxKnowledgeMaxDocs {
		return fmt.Errorf("knowledge: max_docs must be between 0 and %d", MaxKnowledgeMaxDocs)
	}
	if c.SearchTokens < 0 || c.SearchTokens > MaxKnowledgeSearchToken {
		return fmt.Errorf("knowledge: search_tokens must be between 0 and %d", MaxKnowledgeSearchToken)
	}
	if c.SearchTokens > 0 && c.SearchTokens < MinKnowledgeSearchToken {
		return fmt.Errorf("knowledge: search_tokens must be 0 or at least %d", MinKnowledgeSearchToken)
	}
	if dir := strings.TrimSpace(c.Dir); dir != "" {
		if info, err := os.Stat(expandHome(dir)); err == nil && !info.IsDir() {
			return fmt.Errorf("knowledge: dir %q is not a directory", dir)
		}
	}
	return nil
}
