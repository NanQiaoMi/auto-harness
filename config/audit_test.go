package config

import (
	"encoding/json"
	"testing"
)

func TestAuditRotationDefaults(t *testing.T) {
	var missing *AuditConfig
	if missing.MaxFileSize() != DefaultAuditMaxFileBytes {
		t.Fatalf("max file size = %d, want %d", missing.MaxFileSize(), DefaultAuditMaxFileBytes)
	}
	if missing.KeepFileCount() != 0 {
		t.Fatalf("keep files = %d, want 0", missing.KeepFileCount())
	}
	if !missing.IsEnabled() {
		t.Fatal("audit is on by default")
	}

	empty := &AuditConfig{}
	if empty.MaxFileSize() != DefaultAuditMaxFileBytes {
		t.Fatalf("max file size = %d, want the default", empty.MaxFileSize())
	}
	if empty.KeepFileCount() != 0 {
		t.Fatalf("keep files = %d, want all", empty.KeepFileCount())
	}
}

func TestAuditRotationExplicitValues(t *testing.T) {
	zero := int64(0)
	keep := 3
	cfg := &AuditConfig{MaxFileBytes: &zero, KeepFiles: &keep}
	if cfg.MaxFileSize() != 0 {
		t.Fatalf("max file size = %d, want 0 (rotation off)", cfg.MaxFileSize())
	}
	if cfg.KeepFileCount() != 3 {
		t.Fatalf("keep files = %d", cfg.KeepFileCount())
	}

	negative := int64(-1)
	tooMany := MaxAuditKeepFiles + 10
	bounded := &AuditConfig{MaxFileBytes: &negative, KeepFiles: &tooMany}
	if bounded.MaxFileSize() != 0 {
		t.Fatalf("negative max file size = %d, want 0", bounded.MaxFileSize())
	}
	if bounded.KeepFileCount() != MaxAuditKeepFiles {
		t.Fatalf("keep files = %d, want %d", bounded.KeepFileCount(), MaxAuditKeepFiles)
	}
}

func TestAuditConfigDecodesRotation(t *testing.T) {
	var cfg Config
	raw := []byte(`{"audit":{"max_file_bytes":0,"keep_files":4}}`)
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Audit == nil || cfg.Audit.MaxFileBytes == nil || cfg.Audit.KeepFiles == nil {
		t.Fatalf("audit = %+v", cfg.Audit)
	}
	if cfg.Audit.MaxFileSize() != 0 || cfg.Audit.KeepFileCount() != 4 {
		t.Fatalf("audit = %+v", cfg.Audit)
	}

	// An absent field means the default, not "rotation off".
	var defaults Config
	if err := json.Unmarshal([]byte(`{"audit":{"enabled":true}}`), &defaults); err != nil {
		t.Fatal(err)
	}
	if defaults.Audit.MaxFileSize() != DefaultAuditMaxFileBytes {
		t.Fatalf("max file size = %d, want the default", defaults.Audit.MaxFileSize())
	}
}

func TestAuditConfigMergeRotation(t *testing.T) {
	maxBytes := int64(1024)
	keep := 5
	base := &AuditConfig{MaxFileBytes: &maxBytes, KeepFiles: &keep}

	zero := int64(0)
	all := 0
	merged := base.Merge(&AuditConfig{MaxFileBytes: &zero, KeepFiles: &all})
	if merged.MaxFileSize() != 0 {
		t.Fatalf("max file size = %d, want 0", merged.MaxFileSize())
	}
	if merged.KeepFileCount() != 0 {
		t.Fatalf("keep files = %d, want all", merged.KeepFileCount())
	}
	// The overlay is copied, not aliased.
	zero = 2048
	if merged.MaxFileSize() != 0 {
		t.Fatalf("merge aliases the overlay: %d", merged.MaxFileSize())
	}
	// An overlay that says nothing about rotation keeps the base.
	inherited := base.Merge(&AuditConfig{})
	if inherited.MaxFileSize() != 1024 || inherited.KeepFileCount() != 5 {
		t.Fatalf("inherited = %+v", inherited)
	}

	// load() merges the on-disk block through the same rules.
	var dst Config
	merge(&dst, Config{Audit: &AuditConfig{MaxFileBytes: &maxBytes, KeepFiles: &keep}})
	if dst.Audit == nil || dst.Audit.MaxFileSize() != 1024 || dst.Audit.KeepFileCount() != 5 {
		t.Fatalf("merged config = %+v", dst.Audit)
	}
	off := int64(0)
	none := 0
	merge(&dst, Config{Audit: &AuditConfig{MaxFileBytes: &off, KeepFiles: &none}})
	if dst.Audit.MaxFileSize() != 0 || dst.Audit.KeepFileCount() != 0 {
		t.Fatalf("overlay config = %+v", dst.Audit)
	}
}
