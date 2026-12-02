package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeConfig writes one config file and points Load at it for the test.
func writeConfig(t *testing.T, body string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HARNESS_CONFIG", path)
	// Neutralize the environment overrides so the file is the only
	// source. An empty value is ignored by Load.
	t.Setenv("HARNESS_MODEL", "")
	t.Setenv("HARNESS_PROVIDER", "")
	t.Setenv("HARNESS_BASE_URL", "")
	t.Setenv("HARNESS_SESSION_DIR", "")
}

func TestModelAllowlistEmptyKeepsBehavior(t *testing.T) {
	cfg := &Config{Model: "any-model-at-all"}
	if !cfg.ModelAllowlistEmpty() {
		t.Fatal("a nil allowlist must be empty")
	}
	if !cfg.ModelAllowed("any-model-at-all") || !cfg.ModelAllowed("gpt-6-luna") {
		t.Fatal("an empty allowlist must allow every model")
	}
	if err := cfg.ValidateModelAllowlist(); err != nil {
		t.Fatalf("an empty allowlist must validate: %v", err)
	}
	if err := cfg.ValidateEffectiveModel(); err != nil {
		t.Fatalf("an empty allowlist must accept the effective model: %v", err)
	}

	// Same through the loader: a config file without the key is
	// unrestricted, which is the historical behavior.
	writeConfig(t, `{"model":"gpt-6-luna","routing":{"fallbacks":["gpt-5.2"]}}`)
	loaded, err := Load()
	if err != nil {
		t.Fatalf("a config without model_allowlist must load: %v", err)
	}
	if !loaded.ModelAllowlistEmpty() || loaded.Model != "gpt-6-luna" {
		t.Fatalf("loaded = %+v", loaded)
	}
}

func TestModelAllowlistRejectsFallbackOutsideAllowlist(t *testing.T) {
	writeConfig(t, `{
		"model": "deepseek-v4.1-flash",
		"model_allowlist": ["deepseek-v4.1-flash"],
		"routing": {"fallbacks": ["deepseek-v4.1-flash", "gpt-6-luna"]}
	}`)
	_, err := Load()
	if err == nil {
		t.Fatal("a fallback outside model_allowlist must fail the load")
	}
	for _, want := range []string{"routing.fallbacks[1]", `"gpt-6-luna"`, "model_allowlist", "deepseek-v4.1-flash"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %q, want it to mention %q", err, want)
		}
	}
}

func TestModelAllowlistRejectsUtilityModelOutsideAllowlist(t *testing.T) {
	writeConfig(t, `{
		"model": "deepseek-v4.1-flash",
		"model_allowlist": ["deepseek-v4.1-flash"],
		"routing": {"utility_model": "claude-haiku-5-5"}
	}`)
	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "routing.utility_model") {
		t.Fatalf("err = %v, want a utility_model refusal", err)
	}
}

func TestModelAllowlistRejectsPrimaryOutsideAllowlist(t *testing.T) {
	writeConfig(t, `{
		"model": "deepseek-v4.1-flash",
		"model_allowlist": ["deepseek-v4.1-flash"],
		"routing": {"primary": "gpt-6-luna"}
	}`)
	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "routing.primary") {
		t.Fatalf("err = %v, want a routing.primary refusal", err)
	}
}

func TestModelAllowlistAcceptsListedRoutingModels(t *testing.T) {
	writeConfig(t, `{
		"model": "deepseek-v4.1-flash",
		"model_allowlist": ["deepseek-v4.1-flash", "deepseek-v4.1-flash-backup"],
		"routing": {
			"primary": "deepseek-v4.1-flash",
			"fallbacks": ["deepseek-v4.1-flash-backup"],
			"utility_model": "deepseek-v4.1-flash-backup"
		}
	}`)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("listed routing models must load: %v", err)
	}
	if len(cfg.NormalizedModelAllowlist()) != 2 {
		t.Fatalf("allowlist = %v", cfg.NormalizedModelAllowlist())
	}
}

func TestModelAllowlistValidatesEffectiveModel(t *testing.T) {
	cfg := &Config{Model: "gpt-6-luna", ModelAllowlist: []string{"deepseek-v4.1-flash"}}
	if err := cfg.ValidateModelAllowlist(); err != nil {
		t.Fatalf("routing validation must not judge the effective model: %v", err)
	}
	err := cfg.ValidateEffectiveModel()
	if err == nil || !strings.Contains(err.Error(), "is not in model_allowlist") {
		t.Fatalf("err = %v, want a refusal of the effective model", err)
	}
	cfg.Model = "deepseek-v4.1-flash"
	if err := cfg.ValidateEffectiveModel(); err != nil {
		t.Fatalf("listed model refused: %v", err)
	}
	// An empty effective model cannot ride a provider default.
	cfg.Model = ""
	if err := cfg.ValidateEffectiveModel(); err == nil {
		t.Fatal("an empty model must be refused when an allowlist is set")
	}
}

func TestModelAllowlistNormalizesAndSurvivesMerge(t *testing.T) {
	var src Config
	if err := json.Unmarshal([]byte(`{"model_allowlist":[" deepseek-v4.1-flash ","", "  "]}`), &src); err != nil {
		t.Fatal(err)
	}
	got := src.NormalizedModelAllowlist()
	if len(got) != 1 || got[0] != "deepseek-v4.1-flash" {
		t.Fatalf("normalized = %v", got)
	}
	if !src.ModelAllowed("deepseek-v4.1-flash") || src.ModelAllowed("gpt-6-luna") {
		t.Fatal("membership is wrong after normalization")
	}

	var dst Config
	merge(&dst, src)
	if len(dst.ModelAllowlist) != 3 {
		t.Fatalf("merge did not copy the raw list: %v", dst.ModelAllowlist)
	}
	// An explicit empty array clears the restriction rather than
	// inheriting one.
	dst = Config{}
	var empty Config
	if err := json.Unmarshal([]byte(`{"model_allowlist":[]}`), &empty); err != nil {
		t.Fatal(err)
	}
	merge(&dst, empty)
	if dst.ModelAllowlist == nil || len(dst.ModelAllowlist) != 0 {
		t.Fatalf("an explicit empty allowlist must be copied as empty: %v", dst.ModelAllowlist)
	}
	if !dst.ModelAllowlistEmpty() {
		t.Fatal("an explicit empty allowlist must not restrict anything")
	}
}

func TestModelAllowlistRejectsWhitespaceEntry(t *testing.T) {
	cfg := &Config{Model: "m", ModelAllowlist: []string{"two words"}}
	if err := cfg.ValidateModelAllowlist(); err == nil || !strings.Contains(err.Error(), "whitespace") {
		t.Fatalf("err = %v, want a whitespace refusal", err)
	}
}
