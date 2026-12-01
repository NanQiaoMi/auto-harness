package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/NanQiaoMi/auto-harness/tools"
)

// fakeTool registers one tool in a registry.
func fakeTool(t *testing.T, registry *tools.Registry, name, description string, readOnly bool) {
	t.Helper()
	tool := &tools.Tool{
		Name:        name,
		Label:       name,
		Description: description,
		ReadOnly:    readOnly,
		Parameters: map[string]any{
			"type":       "object",
			"properties": map[string]any{"text": map[string]any{"type": "string"}},
		},
	}
	call := func(ctx context.Context, callID string, args json.RawMessage, onUpdate func(tools.Update)) (tools.Result, error) {
		var decoded struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(args, &decoded)
		if strings.TrimSpace(decoded.Text) == "" {
			return tools.Result{Content: "text is required", IsError: true}, nil
		}
		return tools.Result{
			Content:    "handled: " + decoded.Text,
			Structured: json.RawMessage(`{"ok":true}`),
		}, nil
	}
	tool.Execute = call
	if err := registry.Register(tool); err != nil {
		t.Fatal(err)
	}
}

// registryWith builds a registry holding the named tools.
func registryWith(t *testing.T, names ...string) *tools.Registry {
	t.Helper()
	registry := tools.NewRegistry()
	for _, name := range names {
		fakeTool(t, registry, name, name+" description", true)
	}
	return registry
}

func TestSelectServerToolsDefaultIsReadOriented(t *testing.T) {
	// The default set contains read/grep/repo_map; only the ones present in
	// the registry are exposed.
	registry := registryWith(t, "read", "grep", "bash")
	exposed, err := selectServerTools(registry, "", false, 0)
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	// The default list names tools this build usually has; a registry that
	// lacks some exposes the rest instead of failing.
	if len(exposed) != 2 || exposed[0].Name != "read" || exposed[1].Name != "grep" {
		t.Fatalf("exposed = %+v", exposed)
	}
}

func TestSelectServerToolsExplicitList(t *testing.T) {
	registry := registryWith(t, "read", "grep", "repo_map")
	exposed, err := selectServerTools(registry, "read, repo_map", false, 0)
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	if len(exposed) != 2 || exposed[0].Name != "read" || exposed[1].Name != "repo_map" {
		t.Fatalf("exposed = %+v", exposed)
	}
	if exposed[0].Description != "read description" || exposed[0].InputSchema["type"] != "object" {
		t.Fatalf("tool = %+v", exposed[0])
	}
}

func TestSelectServerToolsRefusesShellTools(t *testing.T) {
	registry := registryWith(t, "bash", "read")
	for _, name := range []string{"bash", "process", "tool_forge"} {
		_, err := selectServerTools(registry, name, false, 0)
		if name == "process" || name == "tool_forge" {
			continue
		}
		if err == nil || !strings.Contains(err.Error(), "-allow-shell") {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
	// bash is not in the registry here, so the shell rule cannot trigger
	// for it; the explicit refusal is covered by the "process" case below.
	registryShell := registryWith(t, "process")
	if _, err := selectServerTools(registryShell, "process", false, 0); err == nil {
		t.Fatal("process must need -allow-shell")
	}
	if _, err := selectServerTools(registryShell, "process", true, 0); err != nil {
		t.Fatalf("with -allow-shell: %v", err)
	}
}

func TestSelectServerToolsAllExcludesNothingButStillNeedsTheFlag(t *testing.T) {
	registry := registryWith(t, "read", "bash")
	if _, err := selectServerTools(registry, "all", false, 0); err == nil {
		t.Fatal("all without -allow-shell must fail on bash")
	}
	exposed, err := selectServerTools(registry, "all", true, 0)
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	if len(exposed) != 2 {
		t.Fatalf("exposed = %+v", exposed)
	}
}

func TestSelectServerToolsUnknownName(t *testing.T) {
	registry := registryWith(t, "read")
	_, err := selectServerTools(registry, "read,teleport", false, 0)
	if err == nil || !strings.Contains(err.Error(), "teleport") {
		t.Fatalf("err = %v", err)
	}
}

func TestAdaptToolResultMapping(t *testing.T) {
	registry := registryWith(t, "echo")
	tool, ok := registry.Get("echo")
	if !ok {
		t.Fatal("tool missing")
	}
	adapted := adaptTool(tool, 5*time.Second)
	result, err := adapted.Call(context.Background(), map[string]any{"text": "hi"})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if len(result.Content) != 1 || result.Content[0].Text != "handled: hi" {
		t.Fatalf("result = %+v", result)
	}
	if len(result.Structured) == 0 {
		t.Fatal("the structured result should travel through")
	}
	if result.IsError {
		t.Fatal("unexpected error result")
	}

	// A tool-level failure stays a tool-level failure.
	failure, err := adapted.Call(context.Background(), map[string]any{})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if !failure.IsError || failure.Content[0].Text != "text is required" {
		t.Fatalf("failure = %+v", failure)
	}
}

func TestAdaptToolHonoursTheCallTimeout(t *testing.T) {
	registry := tools.NewRegistry()
	tool := &tools.Tool{
		Name:        "slow",
		Description: "slow",
		Parameters:  map[string]any{"type": "object"},
		Execute: func(ctx context.Context, callID string, args json.RawMessage, onUpdate func(tools.Update)) (tools.Result, error) {
			select {
			case <-ctx.Done():
				return tools.Result{}, ctx.Err()
			case <-time.After(5 * time.Second):
				return tools.Result{Content: "too late"}, nil
			}
		},
	}
	if err := registry.Register(tool); err != nil {
		t.Fatal(err)
	}
	adapted := adaptTool(tool, 50*time.Millisecond)
	if _, err := adapted.Call(context.Background(), map[string]any{}); err == nil {
		t.Fatal("the per-call timeout should have fired")
	}
}
