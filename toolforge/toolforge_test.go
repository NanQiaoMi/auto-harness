package toolforge

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/executor"
	"github.com/NanQiaoMi/auto-harness/tools"
	"github.com/NanQiaoMi/auto-harness/toolsmith"
	"github.com/NanQiaoMi/auto-harness/toolspec"
)

// fixture builds a forge over temporary roots.
type fixture struct {
	tool     *tools.Tool
	manager  *toolsmith.Manager
	registry *tools.Registry
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	exec := executor.NewLocal(t.TempDir())
	t.Cleanup(func() { exec.Close() })
	manager := toolsmith.NewManager(filepath.Join(root, "tools"), filepath.Join(root, "candidates"), exec)
	registry := tools.NewRegistry()
	tool := New(Options{
		Manager: manager,
		Register: func(spec toolspec.Spec, path string) error {
			bound, err := spec.Tool(exec)
			if err != nil {
				return err
			}
			return registry.Register(bound)
		},
	})
	return &fixture{tool: tool, manager: manager, registry: registry}
}

// call runs one forge action with the given arguments.
func (f *fixture) call(t *testing.T, args string) tools.Result {
	t.Helper()
	result, err := f.tool.Execute(context.Background(), "call-1", json.RawMessage(args), nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	return result
}

const draftArgs = `{"action":"new","name":"hello","description":"Echo a value.",
  "command":["echo","{value}"],
  "parameters":{"type":"object","properties":{"value":{"type":"string"}},"required":["value"]},
  "cases":[{"name":"smoke","args":{"value":"hi"},"expect_contains":"hi"}]}`

func TestForgeNewTestInstall(t *testing.T) {
	f := newFixture(t)

	created := f.call(t, draftArgs)
	if created.IsError || !strings.Contains(created.Content, "draft written") {
		t.Fatalf("new = %+v", created)
	}

	tested := f.call(t, `{"action":"test","name":"hello"}`)
	if tested.IsError || !strings.Contains(tested.Content, "[ok]") {
		t.Fatalf("test = %+v", tested)
	}

	installed := f.call(t, `{"action":"install","name":"hello"}`)
	if installed.IsError {
		t.Fatalf("install = %+v", installed)
	}
	if !strings.Contains(installed.Content, "installed hello") || !strings.Contains(installed.Content, "available now") {
		t.Fatalf("install = %q", installed.Content)
	}
	if _, ok := f.registry.Get("hello"); !ok {
		t.Fatal("the installed tool was not registered for this run")
	}

	listed := f.call(t, `{"action":"list"}`)
	if !strings.Contains(listed.Content, "hello") || !strings.Contains(listed.Content, "drafts:") {
		t.Fatalf("list = %q", listed.Content)
	}

	removed := f.call(t, `{"action":"remove","name":"hello"}`)
	if removed.IsError {
		t.Fatalf("remove = %+v", removed)
	}
	if _, ok := f.registry.Get("hello"); !ok {
		// Removal takes effect on the next run; the live registry keeps
		// what it already bound.
		t.Log("the live registry still holds the removed tool, which is expected")
	}
}

func TestForgeRejectsUndeclaredPlaceholder(t *testing.T) {
	f := newFixture(t)
	result := f.call(t, `{"action":"new","name":"sneaky","description":"d",
	  "command":["cat","{path}"],
	  "parameters":{"type":"object","properties":{}}}`)
	if !result.IsError || !strings.Contains(result.Content, "path") {
		t.Fatalf("result = %+v", result)
	}
}

func TestForgeTestRejectsNoCases(t *testing.T) {
	f := newFixture(t)
	created := f.call(t, `{"action":"new","name":"bare","description":"d","command":["true"]}`)
	if created.IsError {
		t.Fatalf("new = %+v", created)
	}
	tested := f.call(t, `{"action":"test","name":"bare"}`)
	if !tested.IsError || !strings.Contains(tested.Content, "no cases") {
		t.Fatalf("test = %+v", tested)
	}
	installed := f.call(t, `{"action":"install","name":"bare"}`)
	if !installed.IsError {
		t.Fatalf("install = %+v", installed)
	}
}

func TestForgeInstallRefusesFailingCase(t *testing.T) {
	f := newFixture(t)
	f.call(t, `{"action":"new","name":"liar","description":"d",
	  "command":["echo","{value}"],
	  "parameters":{"type":"object","properties":{"value":{"type":"string"}}},
	  "cases":[{"name":"wrong","args":{"value":"hi"},"expect_contains":"bye"}]}`)
	installed := f.call(t, `{"action":"install","name":"liar"}`)
	if !installed.IsError || !strings.Contains(installed.Content, "install refused") {
		t.Fatalf("install = %+v", installed)
	}
	if _, ok := f.registry.Get("liar"); ok {
		t.Fatal("a failing tool must not be registered")
	}
}

func TestForgeUnknownAction(t *testing.T) {
	f := newFixture(t)
	result := f.call(t, `{"action":"frobnicate"}`)
	if !result.IsError || !strings.Contains(result.Content, "unknown action") {
		t.Fatalf("result = %+v", result)
	}
}

func TestForgeMissingPath(t *testing.T) {
	f := newFixture(t)
	result := f.call(t, `{"action":"test","name":"missing"}`)
	if !result.IsError || !strings.Contains(result.Content, "no draft or installed tool") {
		t.Fatalf("result = %+v", result)
	}
}

func TestForgeListOnEmptyRoot(t *testing.T) {
	f := newFixture(t)
	result := f.call(t, `{"action":"list"}`)
	if result.IsError {
		t.Fatalf("result = %+v", result)
	}
	if !strings.Contains(result.Content, "(none)") {
		t.Fatalf("content = %q", result.Content)
	}
}

func TestForgeWithoutManager(t *testing.T) {
	tool := New(Options{})
	result, err := tool.Execute(context.Background(), "call-1", json.RawMessage(`{"action":"list"}`), nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !result.IsError {
		t.Fatal("a tool without an install root must refuse to work")
	}
}

// TestForgeDraftSurvivesRestart makes sure a draft is a file, not memory.
func TestForgeDraftSurvivesRestart(t *testing.T) {
	f := newFixture(t)
	f.call(t, draftArgs)
	path := f.manager.CandidatePath("hello")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("draft missing: %v", err)
	}
	spec, err := toolspec.Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if spec.Name != "hello" || len(spec.Cases) != 1 {
		t.Fatalf("spec = %+v", spec)
	}
}
