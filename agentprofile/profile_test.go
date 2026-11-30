package agentprofile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/config"
)

func TestProfileRoutingMergesOverGlobal(t *testing.T) {
	document := `{
	  "schema_version": 1,
	  "name": "routed",
	  "routing": {"fallbacks": ["gpt-5.2"]}
	}`
	p, err := Parse([]byte(document), t.TempDir())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	limit := 2.0
	cfg := &config.Config{
		Model: "primary",
		Routing: &config.RoutingConfig{
			Primary:      "primary",
			UtilityModel: "utility",
			MaxUSDPerRun: &limit,
		},
	}
	resolved := &Resolved{Profile: p}
	resolved.ApplyToConfig(cfg)
	if cfg.Routing == nil {
		t.Fatal("routing block was dropped")
	}
	if len(cfg.Routing.Fallbacks) != 1 || cfg.Routing.Fallbacks[0] != "gpt-5.2" {
		t.Fatalf("fallbacks = %v", cfg.Routing.Fallbacks)
	}
	if cfg.Routing.Primary != "primary" || cfg.Routing.UtilityModel != "utility" || cfg.Routing.LimitUSD() != 2 {
		t.Fatalf("routing = %+v", cfg.Routing)
	}
}

func TestProfileExecutorMergesOverGlobal(t *testing.T) {
	document := `{
	  "schema_version": 1,
	  "name": "container",
	  "executor": {"backend": "docker", "image": "golang:1.26"}
	}`
	p, err := Parse([]byte(document), t.TempDir())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	cfg := &config.Config{
		Executor: &config.ExecutorConfig{Backend: "local", Network: "bridge"},
	}
	resolved := &Resolved{Profile: p}
	resolved.ApplyToConfig(cfg)
	if cfg.Executor == nil {
		t.Fatal("executor block was dropped")
	}
	if cfg.Executor.Backend != "docker" || cfg.Executor.Image != "golang:1.26" {
		t.Fatalf("executor = %+v", cfg.Executor)
	}
	if cfg.Executor.Network != "bridge" {
		t.Fatalf("global network was not kept: %+v", cfg.Executor)
	}
}

func TestProfileWebMergesOverGlobal(t *testing.T) {
	document := `{
	  "schema_version": 1,
	  "name": "search",
	  "web": {"search": {"provider": "tavily", "count": 3}}
	}`
	p, err := Parse([]byte(document), t.TempDir())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	cfg := &config.Config{
		Web: &config.WebConfig{Fetch: &config.WebFetchConfig{TimeoutSeconds: 9}},
	}
	resolved := &Resolved{Profile: p}
	resolved.ApplyToConfig(cfg)
	if cfg.Web == nil || cfg.Web.Search == nil || cfg.Web.Search.Provider != "tavily" {
		t.Fatalf("web = %+v", cfg.Web)
	}
	if cfg.Web.Fetch == nil || cfg.Web.Fetch.TimeoutSeconds != 9 {
		t.Fatalf("global fetch timeout was not kept: %+v", cfg.Web.Fetch)
	}
}

func TestProfileMemoryMergesOverGlobal(t *testing.T) {
	document := `{
	  "schema_version": 1,
	  "name": "long-memory",
	  "memory": {"recall": 9, "half_life_days": 7}
	}`
	p, err := Parse([]byte(document), t.TempDir())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	cfg := &config.Config{
		Memory: &config.MemoryConfig{Dir: "/tmp/notes", Recall: 3},
	}
	resolved := &Resolved{Profile: p}
	resolved.ApplyToConfig(cfg)
	if cfg.Memory == nil || cfg.Memory.RecallLimit() != 9 || cfg.Memory.HalfLife().Hours() != 7*24 {
		t.Fatalf("memory = %+v", cfg.Memory)
	}
	if cfg.Memory.Directory() != "/tmp/notes" {
		t.Fatalf("global dir was not kept: %+v", cfg.Memory)
	}
}

func TestProfileKnowledgeMergesOverGlobal(t *testing.T) {
	document := `{
	  "schema_version": 1,
	  "name": "reader",
	  "knowledge": {"chunk_tokens": 500, "search_tokens": 3000}
	}`
	p, err := Parse([]byte(document), t.TempDir())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	cfg := &config.Config{
		Knowledge: &config.KnowledgeConfig{Dir: "/tmp/kb", ChunkTokens: 300, MaxDocs: 50},
	}
	resolved := &Resolved{Profile: p}
	resolved.ApplyToConfig(cfg)
	if cfg.Knowledge == nil || cfg.Knowledge.ChunkTokenizer() != 500 ||
		cfg.Knowledge.SearchTokenLimit() != 3000 {
		t.Fatalf("knowledge = %+v", cfg.Knowledge)
	}
	if cfg.Knowledge.Directory() != "/tmp/kb" || cfg.Knowledge.DocsCap() != 50 {
		t.Fatalf("global fields were not kept: %+v", cfg.Knowledge)
	}
}

func TestProfileRoutingRejectsDuplicates(t *testing.T) {
	document := `{
	  "schema_version": 1,
	  "name": "bad-routing",
	  "routing": {"primary": "a", "fallbacks": ["a"]}
	}`
	if _, err := Parse([]byte(document), t.TempDir()); err == nil {
		t.Fatal("a fallback repeating the primary model was accepted")
	}
}

func TestParseAndOverrideConfig(t *testing.T) {
	t.Setenv("PROFILE_URL", "https://example.test/v1")
	dir := t.TempDir()
	prompt := filepath.Join(dir, "system.md")
	if err := os.WriteFile(prompt, []byte("profile prompt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	document := `{
	  "schema_version": 1,
	  "name": "coding",
	  "model": "claude-sonnet-5-5",
	  "base_url": "${PROFILE_URL}",
	  "system_prompt_file": "system.md",
	  "max_turns": 9,
	  "max_tokens": 700,
	  "tools": ["bash", "read"],
	  "plugins": ["git-tools"],
	  "mcp_servers": [],
	  "context": {"compact_at": 0.6, "keep_recent_messages": 4},
	  "verification": {"auto_detect": true, "max_attempts": 3},
	  "guard": {"repeat_window": 10, "repeat_threshold": 4, "stall_turns": 5},
	  "prompt_cache": {"ttl": "1h", "prompt_cache_key": "profile-key"},
	  "env": {"NODE_ENV": "test"}
	}`
	p, err := Parse([]byte(document), dir)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if p.SystemPrompt != "profile prompt" {
		t.Fatalf("system prompt = %q", p.SystemPrompt)
	}
	if p.MCPServers == nil || len(p.MCPServers) != 0 {
		t.Fatalf("empty mcp_servers must remain an explicit empty selection: %#v", p.MCPServers)
	}

	cfg := &config.Config{
		Provider:    "openai",
		Model:       "old-model",
		Context:     &config.ContextConfig{Window: 32000, CompactAt: 0.8},
		PromptCache: &config.PromptCacheConfig{TTL: "5m", Key: "global-key"},
	}
	resolved := &Resolved{Profile: p}
	resolved.ApplyToConfig(cfg)
	if cfg.Model != "claude-sonnet-5-5" || cfg.Provider != "anthropic" {
		t.Fatalf("model/provider = %s/%s", cfg.Model, cfg.Provider)
	}
	if cfg.BaseURL != "https://example.test/v1" || cfg.SystemPrompt != "profile prompt" {
		t.Fatalf("base URL/system prompt = %q/%q", cfg.BaseURL, cfg.SystemPrompt)
	}
	if cfg.MaxTurns != 9 || cfg.MaxTokens != 700 {
		t.Fatalf("turn/token caps = %d/%d", cfg.MaxTurns, cfg.MaxTokens)
	}
	if cfg.Context.Window != 32000 || cfg.Context.CompactAt != 0.6 || cfg.Context.KeepRecentMessages != 4 {
		t.Fatalf("context = %#v", cfg.Context)
	}
	if cfg.Verification == nil || !cfg.Verification.AutoDetect || cfg.Verification.MaxAttempts != 3 {
		t.Fatalf("verification = %#v", cfg.Verification)
	}
	if cfg.Guard == nil || cfg.Guard.RepeatWindow != 10 || cfg.Guard.RepeatThreshold != 4 || cfg.Guard.StallTurns != 5 {
		t.Fatalf("guard = %#v", cfg.Guard)
	}
	if cfg.PromptCache == nil || !cfg.PromptCache.IsEnabled() ||
		cfg.PromptCache.TTL != "1h" || cfg.PromptCache.Key != "profile-key" {
		t.Fatalf("prompt cache = %#v", cfg.PromptCache)
	}
}

func TestParseRejectsUnknownFieldsAndBadValues(t *testing.T) {
	cases := []struct {
		name string
		doc  string
		want string
	}{
		{"unknown", `{"schema_version":1,"name":"x","toolz":[]}`, "unknown field"},
		{"schema", `{"schema_version":2,"name":"x"}`, "schema_version"},
		{"name", `{"schema_version":1,"name":"Bad Name"}`, "name"},
		{"both prompts", `{"schema_version":1,"name":"x","system_prompt":"a","system_prompt_file":"b"}`, "either"},
		{"negative", `{"schema_version":1,"name":"x","max_turns":-1}`, "negative"},
		{"compact", `{"schema_version":1,"name":"x","context":{"compact_at":1.5}}`, "between 0 and 1"},
		{"duplicate", `{"schema_version":1,"name":"x","tools":["bash","bash"]}`, "more than once"},
		{"verification mode", `{"schema_version":1,"name":"x","verification":{"mode":"later"}}`, "verification"},
		{"guard threshold", `{"schema_version":1,"name":"x","guard":{"repeat_threshold":1}}`, "guard"},
		{"prompt cache ttl", `{"schema_version":1,"name":"x","prompt_cache":{"ttl":"2h"}}`, "prompt_cache"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.doc), t.TempDir())
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestResolveUntrustedProjectProfile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	project := t.TempDir()
	dir := ProjectDir(project)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "coding.json"), []byte(`{"schema_version":1,"name":"coding"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve("coding", project, false); err == nil || !strings.Contains(err.Error(), "not trusted") {
		t.Fatalf("Resolve error = %v", err)
	}
	resolved, err := Resolve("coding", project, true)
	if err != nil {
		t.Fatalf("trusted Resolve: %v", err)
	}
	if resolved.Scope != ScopeProject {
		t.Fatalf("scope = %s", resolved.Scope)
	}
}

func TestProfileMissingEnvFails(t *testing.T) {
	_, err := Parse([]byte(`{"schema_version":1,"name":"x","env":{"TOKEN":"${MISSING_FOR_TEST}"}}`), t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "MISSING_FOR_TEST") {
		t.Fatalf("error = %v", err)
	}
}

func TestProfilePlanningMergesOverGlobal(t *testing.T) {
	document := `{
	  "schema_version": 1,
	  "name": "unplanned",
	  "planning": {"enabled": false}
	}`
	p, err := Parse([]byte(document), t.TempDir())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	on := true
	cfg := &config.Config{Planning: &config.PlanningConfig{Enabled: &on}}
	resolved := &Resolved{Profile: p}
	resolved.ApplyToConfig(cfg)
	if cfg.Planning == nil || cfg.Planning.IsEnabled() {
		t.Fatalf("planning = %+v, want disabled by the profile", cfg.Planning)
	}
}
