package config

import (
	"encoding/json"
	"testing"
)

func TestContextConfigJSONAndMerge(t *testing.T) {
	raw := []byte(`{
		"model": "test-model",
		"context": {
			"window": 64000,
			"reserve_tokens": 256,
			"compact_at": 0.6,
			"keep_recent_tokens": 8000,
			"keep_recent_messages": 4,
			"summary_max_tokens": 1200,
			"summary_chunk_tokens": 6000,
			"artifact_threshold": 4096,
			"artifact_preview": 512,
			"artifact_dir": "/tmp/artifacts"
		}
	}`)
	var src Config
	if err := json.Unmarshal(raw, &src); err != nil {
		t.Fatal(err)
	}
	if src.Context == nil {
		t.Fatal("context config was not decoded")
	}

	var dst Config
	merge(&dst, src)
	if dst.Model != "test-model" || dst.Context == nil {
		t.Fatalf("merged config = %+v", dst)
	}
	got := dst.Context
	if got.Window != 64000 ||
		got.ReserveTokens != 256 ||
		got.CompactAt != 0.6 ||
		got.KeepRecentTokens != 8000 ||
		got.KeepRecentMessages != 4 ||
		got.SummaryMaxTokens != 1200 ||
		got.SummaryChunkTokens != 6000 ||
		got.ArtifactThreshold != 4096 ||
		got.ArtifactPreview != 512 ||
		got.ArtifactDir != "/tmp/artifacts" {
		t.Fatalf("context config = %+v", got)
	}
}

func TestExecutorConfigJSONAndMerge(t *testing.T) {
	raw := []byte(`{
		"model": "test-model",
		"executor": {
			"backend": "docker",
			"image": "golang:1.26",
			"network": "bridge",
			"cpus": "2",
			"memory": "4g",
			"docker": "/usr/local/bin/docker",
			"workspace": "/src"
		}
	}`)
	var src Config
	if err := json.Unmarshal(raw, &src); err != nil {
		t.Fatal(err)
	}
	if src.Executor == nil || src.Executor.Image != "golang:1.26" || src.Executor.Workspace != "/src" {
		t.Fatalf("executor config = %+v", src.Executor)
	}
	var dst Config
	merge(&dst, src)
	if dst.Executor == nil || dst.Executor.Backend != "docker" {
		t.Fatalf("merged config = %+v", dst)
	}

	over := &ExecutorConfig{Image: "alpine:3.20", Network: "none"}
	merged := dst.Executor.Merge(over)
	if merged.Backend != "docker" || merged.Image != "alpine:3.20" || merged.Network != "none" {
		t.Fatalf("overlay = %+v", merged)
	}
	if merged.CPUs != "2" || merged.Memory != "4g" || merged.Workspace != "/src" {
		t.Fatalf("overlay dropped global fields: %+v", merged)
	}
	if dst.Executor.Image != "golang:1.26" {
		t.Fatalf("merge mutated the source: %+v", dst.Executor)
	}
	if (*ExecutorConfig)(nil).Merge(nil) != nil {
		t.Fatal("merging two nil blocks did not stay nil")
	}
}

func TestProviderEnvironmentFollowsFinalProvider(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "openai-key")
	t.Setenv("OPENAI_BASE_URL", "https://openai.example/v1")
	t.Setenv("ANTHROPIC_API_KEY", "anthropic-key")
	t.Setenv("ANTHROPIC_BASE_URL", "https://anthropic.example")

	cfg := &Config{Provider: "openai"}
	cfg.ResolveProviderEnvironment()
	if cfg.APIKey != "openai-key" || cfg.BaseURL != "https://openai.example/v1" {
		t.Fatalf("openai environment = %q/%q", cfg.APIKey, cfg.BaseURL)
	}

	cfg = &Config{Provider: "anthropic"}
	cfg.ResolveProviderEnvironment()
	if cfg.APIKey != "anthropic-key" || cfg.BaseURL != "https://anthropic.example" {
		t.Fatalf("anthropic environment = %q/%q", cfg.APIKey, cfg.BaseURL)
	}

	cfg = &Config{
		Provider: "anthropic",
		APIKey:   "explicit-key",
		BaseURL:  "https://explicit.example",
	}
	cfg.ResolveProviderEnvironment()
	if cfg.APIKey != "explicit-key" || cfg.BaseURL != "https://explicit.example" {
		t.Fatalf("explicit values were replaced: %q/%q", cfg.APIKey, cfg.BaseURL)
	}
}

// TestEgressConfigSurvivesMerge protects the file-level policy: an
// "egress" block in config.json must reach the runtime, not be dropped by
// the merge. A policy that is silently ignored is worse than none,
// because the operator believes it is enforced.
func TestEgressConfigSurvivesMerge(t *testing.T) {
	raw := []byte(`{"model": "test-model",
		"egress": {"allow": ["example.com"], "deny": ["*.internal.example"], "default": "deny"}}`)
	var src Config
	if err := json.Unmarshal(raw, &src); err != nil {
		t.Fatal(err)
	}
	if src.Egress == nil {
		t.Fatal("egress config was not decoded")
	}
	var dst Config
	merge(&dst, src)
	if dst.Egress == nil || !dst.Egress.IsEnabled() {
		t.Fatalf("merged egress = %+v, want the file's rules", dst.Egress)
	}
	if len(dst.Egress.Allow) != 1 || dst.Egress.Allow[0] != "example.com" {
		t.Fatalf("allow = %v", dst.Egress.Allow)
	}
	if len(dst.Egress.Deny) != 1 || dst.Egress.Deny[0] != "*.internal.example" {
		t.Fatalf("deny = %v", dst.Egress.Deny)
	}
	if dst.Egress.Default != "deny" {
		t.Fatalf("default = %q", dst.Egress.Default)
	}
}
