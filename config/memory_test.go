package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMemoryDefaults(t *testing.T) {
	var cfg *MemoryConfig
	if !cfg.IsEnabled() {
		t.Error("memory is off by default")
	}
	if !cfg.IsExtract() {
		t.Error("extraction is off by default")
	}
	if dir := cfg.Directory(); !strings.HasSuffix(filepath.ToSlash(dir), ".harness/memory") {
		t.Errorf("default dir = %q", dir)
	}
	if cfg.RecallLimit() != DefaultMemoryRecall {
		t.Errorf("recall = %d", cfg.RecallLimit())
	}
	if cfg.RecallTokenLimit() != DefaultMemoryRecallTokens {
		t.Errorf("recall tokens = %d", cfg.RecallTokenLimit())
	}
	if cfg.HalfLife() != 30*24*time.Hour {
		t.Errorf("half life = %s", cfg.HalfLife())
	}
	if cfg.RecordsCap() != DefaultMemoryMaxRecords {
		t.Errorf("cap = %d", cfg.RecordsCap())
	}
	if (&MemoryConfig{Recall: 99}).RecallLimit() != MaxMemoryRecall {
		t.Error("recall was not clamped")
	}
	if (&MemoryConfig{RecallTokens: 5}).RecallTokenLimit() != MinMemoryRecallTokens {
		t.Error("recall tokens were not clamped")
	}
	off := false
	if (&MemoryConfig{Enabled: &off}).IsEnabled() {
		t.Error("enabled=false was ignored")
	}
	if (&MemoryConfig{Extract: &off}).IsExtract() {
		t.Error("extract=false was ignored")
	}
}

func TestMemoryMerge(t *testing.T) {
	enabled := true
	base := &MemoryConfig{Dir: "/global", Recall: 3, MaxRecords: 100}
	overlay := &MemoryConfig{Enabled: &enabled, Recall: 8, HalfLifeDays: 7}
	merged := base.Merge(overlay)
	if merged.Dir != "/global" || merged.MaxRecords != 100 {
		t.Fatalf("merged = %+v", merged)
	}
	if merged.Recall != 8 || merged.HalfLifeDays != 7 || merged.Enabled == nil {
		t.Fatalf("overlay fields = %+v", merged)
	}
	if got := (*MemoryConfig)(nil).Merge(nil); got != nil {
		t.Fatalf("nil merge = %+v", got)
	}
	only := &MemoryConfig{Dir: "/x"}
	next := only.Merge(&MemoryConfig{Recall: 2})
	if next.Dir != "/x" || next.Recall != 2 {
		t.Fatalf("merge = %+v", next)
	}
}

func TestMemoryValidate(t *testing.T) {
	if err := (&MemoryConfig{}).Validate(); err != nil {
		t.Fatalf("empty config rejected: %v", err)
	}
	if err := (&MemoryConfig{Recall: 21}).Validate(); err == nil {
		t.Error("record recall was accepted")
	}
	if err := (&MemoryConfig{RecallTokens: MaxMemoryRecallTokens + 1}).Validate(); err == nil {
		t.Error("an oversized token budget was accepted")
	}
	if err := (&MemoryConfig{HalfLifeDays: -1}).Validate(); err == nil {
		t.Error("a negative half-life was accepted")
	}
	if err := (&MemoryConfig{MaxRecords: MaxMemoryMaxRecords + 1}).Validate(); err == nil {
		t.Error("an oversized record cap was accepted")
	}
	file := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (&MemoryConfig{Dir: file}).Validate(); err == nil {
		t.Error("a file used as the memory dir was accepted")
	}
}

func TestMemoryConfigJSONAndMerge(t *testing.T) {
	document := `{
	  "memory": {
	    "extract": false,
	    "dir": "/tmp/notes",
	    "recall": 2,
	    "recall_tokens": 400,
	    "half_life_days": 7,
	    "max_records": 50
	  }
	}`
	var cfg Config
	if err := json.Unmarshal([]byte(document), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Memory == nil || cfg.Memory.IsExtract() {
		t.Fatalf("memory = %+v", cfg.Memory)
	}
	if cfg.Memory.Directory() != "/tmp/notes" || cfg.Memory.RecallLimit() != 2 {
		t.Fatalf("memory = %+v", cfg.Memory)
	}
	if cfg.Memory.HalfLife() != 7*24*time.Hour || cfg.Memory.RecordsCap() != 50 {
		t.Fatalf("memory = %+v", cfg.Memory)
	}
	merge(&cfg, Config{Memory: &MemoryConfig{Recall: 4}})
	if cfg.Memory.RecallLimit() != 4 || cfg.Memory.Directory() != "/tmp/notes" {
		t.Fatalf("merged = %+v", cfg.Memory)
	}
}

func TestMemoryDirExpandsHome(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	got := (&MemoryConfig{Dir: "~/notes"}).Directory()
	if got != filepath.Join(home, "notes") {
		t.Fatalf("dir = %q", got)
	}
}
