package runtime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/executor"
	"github.com/NanQiaoMi/auto-harness/tools"
)

// writeToolManifest drops a manifest into dir/<name>/tool.json.
func writeToolManifest(t *testing.T, dir, name, manifest string) {
	t.Helper()
	target := filepath.Join(dir, name)
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "tool.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
}

// echoManifest is a manifest whose program exists on every machine the
// suite runs on.
const echoToolManifest = `{
  "schema_version": 1,
  "name": "%s",
  "description": "Echo one value.",
  "read_only": true,
  "parameters": {"type": "object", "properties": {"value": {"type": "string"}}, "required": ["value"]},
  "command": ["echo", "{value}"],
  "cases": [{"name": "smoke", "args": {"value": "hi"}, "expect_contains": "hi"}]
}`

func TestDeclarativeToolsLoadFromExplicitDir(t *testing.T) {
	workdir := t.TempDir()
	toolsDir := filepath.Join(t.TempDir(), "tools")
	writeToolManifest(t, toolsDir, "hello", strings.Replace(echoToolManifest, "%s", "hello", 1))

	cfg := &config.Config{ToolDirs: []string{toolsDir}}
	registry := tools.NewRegistry()
	exec := executor.NewLocal(workdir)
	defer exec.Close()

	loaded := loadDeclarativeTools(cfg, workdir, false, nil, exec, registry, nil)
	if len(loaded) != 1 || loaded[0].Name != "hello" {
		t.Fatalf("loaded = %+v", loaded)
	}
	tool, ok := registry.Get("hello")
	if !ok {
		t.Fatal("the manifest tool was not registered")
	}
	if !tool.ReadOnly {
		t.Fatal("read_only was not carried over")
	}
	result, err := tool.Execute(context.Background(), "call-1", json.RawMessage(`{"value":"declarative"}`), nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result.IsError || !strings.Contains(result.Content, "declarative") {
		t.Fatalf("result = %+v", result)
	}
}

func TestDeclarativeProjectToolsWaitForTrust(t *testing.T) {
	workdir := t.TempDir()
	writeToolManifest(t, filepath.Join(workdir, ".harness", "tools"), "project_tool",
		strings.Replace(echoToolManifest, "%s", "project_tool", 1))
	registry := tools.NewRegistry()
	exec := executor.NewLocal(workdir)
	defer exec.Close()

	cfg := &config.Config{}
	if loaded := loadDeclarativeTools(cfg, workdir, false, nil, exec, registry, nil); len(loaded) != 0 {
		t.Fatalf("an untrusted project must not load tools: %+v", loaded)
	}
	if _, ok := registry.Get("project_tool"); ok {
		t.Fatal("the tool registered anyway")
	}
	loaded := loadDeclarativeTools(cfg, workdir, true, nil, exec, registry, nil)
	if len(loaded) != 1 {
		t.Fatalf("a trusted project should load its tools: %+v", loaded)
	}
}

func TestDeclarativeToolCannotShadowBuiltin(t *testing.T) {
	workdir := t.TempDir()
	toolsDir := filepath.Join(t.TempDir(), "tools")
	writeToolManifest(t, toolsDir, "bash", strings.Replace(echoToolManifest, "%s", "bash", 1))
	registry := tools.NewRegistry()
	builtin := &tools.Tool{Name: "bash", Description: "builtin",
		Execute: func(context.Context, string, json.RawMessage, func(tools.Update)) (tools.Result, error) {
			return tools.Result{}, nil
		}}
	if err := registry.Register(builtin); err != nil {
		t.Fatal(err)
	}
	exec := executor.NewLocal(workdir)
	defer exec.Close()

	loaded := loadDeclarativeTools(&config.Config{ToolDirs: []string{toolsDir}}, workdir, false, nil, exec, registry, nil)
	if len(loaded) != 0 {
		t.Fatalf("a collision must be skipped: %+v", loaded)
	}
	current, ok := registry.Get("bash")
	if !ok || current.Description != "builtin" {
		t.Fatalf("the builtin was replaced: %+v", current)
	}
}

func TestDeclarativeBadManifestDoesNotStopOthers(t *testing.T) {
	workdir := t.TempDir()
	toolsDir := filepath.Join(t.TempDir(), "tools")
	writeToolManifest(t, toolsDir, "broken", `{"schema_version":1,"name":"broken"}`)
	writeToolManifest(t, toolsDir, "good", strings.Replace(echoToolManifest, "%s", "good", 1))
	registry := tools.NewRegistry()
	exec := executor.NewLocal(workdir)
	defer exec.Close()

	loaded := loadDeclarativeTools(&config.Config{ToolDirs: []string{toolsDir}}, workdir, false, nil, exec, registry, nil)
	if len(loaded) != 1 || loaded[0].Name != "good" {
		t.Fatalf("loaded = %+v", loaded)
	}
}

func TestToolDirsOrder(t *testing.T) {
	// Absolute on the host: "/work" has no drive on Windows.
	base := t.TempDir()
	workdir := filepath.Join(base, "work")
	profileTools := filepath.Join(base, "profile", "tools")
	cfg := &config.Config{ToolDirs: []string{"~/pinned", "relative"}}
	dirs := toolDirs(cfg, workdir, true, []string{profileTools})
	if len(dirs) != 5 {
		t.Fatalf("dirs = %v", dirs)
	}
	if !strings.HasSuffix(dirs[0], "pinned") {
		t.Fatalf("the explicit directory should come first: %v", dirs)
	}
	if dirs[2] != profileTools {
		t.Fatalf("the profile directory should come third: %v", dirs)
	}
	if dirs[3] != filepath.Join(workdir, ".harness", "tools") {
		t.Fatalf("the project directory should come fourth: %v", dirs)
	}
	if !strings.HasSuffix(dirs[4], filepath.Join(".harness", "tools")) || strings.HasPrefix(dirs[4], workdir) {
		t.Fatalf("the user directory should come last: %v", dirs)
	}

	// Relative paths resolve against the workspace, and duplicates collapse.
	again := toolDirs(&config.Config{ToolDirs: []string{"relative", "relative"}}, workdir, false, nil)
	if len(again) != 2 {
		t.Fatalf("dirs = %v", again)
	}
	if again[0] != filepath.Join(workdir, "relative") {
		t.Fatalf("relative path = %q", again[0])
	}
}

func TestInstallToolForgeRegistersTheAuthoringTool(t *testing.T) {
	registry := tools.NewRegistry()
	exec := executor.NewLocal(t.TempDir())
	defer exec.Close()
	if err := installToolForge(registry, exec, false); err != nil {
		t.Fatalf("install: %v", err)
	}
	tool, ok := registry.Get("tool_forge")
	if !ok {
		t.Fatal("tool_forge was not registered")
	}
	if tool.ReadOnly || !tool.Exclusive {
		t.Fatalf("tool_forge should be state-changing and exclusive: %+v", tool)
	}
	if _, ok := tool.Parameters["properties"]; !ok {
		t.Fatalf("parameters = %+v", tool.Parameters)
	}
}
