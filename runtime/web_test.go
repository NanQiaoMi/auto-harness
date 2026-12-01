package runtime

import (
	"testing"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/tools"
)

func webToolNames(list []*tools.Tool) []string {
	names := make([]string, 0, len(list))
	for _, tool := range list {
		names = append(names, tool.Name)
	}
	return names
}

func TestBuildWebToolsFetchOnly(t *testing.T) {
	got, err := buildWebTools(&config.Config{}, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := webToolNames(got)
	if len(names) != 1 || names[0] != "webfetch" {
		t.Fatalf("tools = %v", names)
	}
}

func TestBuildWebToolsCanDisableFetch(t *testing.T) {
	disabled := false
	cfg := &config.Config{Web: &config.WebConfig{
		Fetch: &config.WebFetchConfig{Enabled: &disabled},
	}}
	got, err := buildWebTools(cfg, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("tools = %v", webToolNames(got))
	}
}

func TestBuildWebToolsSearchWithoutKeyIsAbsent(t *testing.T) {
	t.Setenv("AH_TEST_MISSING_KEY", "")
	cfg := &config.Config{Web: &config.WebConfig{
		Search: &config.WebSearchConfig{Provider: "brave", APIKeyEnv: "AH_TEST_MISSING_KEY"},
	}}
	got, err := buildWebTools(cfg, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if names := webToolNames(got); len(names) != 1 || names[0] != "webfetch" {
		t.Fatalf("tools = %v", names)
	}
}

func TestBuildWebToolsSearchWithKey(t *testing.T) {
	t.Setenv("AH_TEST_BRAVE_KEY", "key")
	cfg := &config.Config{Web: &config.WebConfig{
		Search: &config.WebSearchConfig{Provider: "brave", APIKeyEnv: "AH_TEST_BRAVE_KEY", Count: 3},
	}}
	got, err := buildWebTools(cfg, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if names := webToolNames(got); len(names) != 2 || names[1] != "websearch" {
		t.Fatalf("tools = %v", names)
	}
}

func TestBuildWebToolsRejectsUnknownProvider(t *testing.T) {
	cfg := &config.Config{Web: &config.WebConfig{
		Search: &config.WebSearchConfig{Provider: "bing", APIKey: "key"},
	}}
	if _, err := buildWebTools(cfg, true, nil); err == nil {
		t.Fatal("an unknown provider was accepted")
	}
}

func TestWebSummary(t *testing.T) {
	if got := webSummary(nil); got != "fetch on, search off" {
		t.Errorf("summary = %q", got)
	}
	off := false
	cfg := &config.Config{Web: &config.WebConfig{
		Fetch:  &config.WebFetchConfig{Enabled: &off},
		Search: &config.WebSearchConfig{Provider: "Tavily"},
	}}
	if got := webSummary(cfg); got != "fetch off, search tavily" {
		t.Errorf("summary = %q", got)
	}
}
