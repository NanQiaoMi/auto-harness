package toolsmith

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/executor"
	"github.com/NanQiaoMi/auto-harness/toolspec"
)

// echoSpec is a manifest whose program exists everywhere the suite runs.
func echoSpec(t *testing.T, name string) toolspec.Spec {
	t.Helper()
	spec, err := toolspec.Parse([]byte(`{
	  "schema_version": 1,
	  "name": "` + name + `",
	  "description": "Echo one value.",
	  "read_only": true,
	  "parameters": {"type": "object", "properties": {"value": {"type": "string"}}, "required": ["value"]},
	  "command": ["echo", "{value}"],
	  "cases": [{"name": "smoke", "args": {"value": "hi"}, "expect_contains": "hi"}]
	}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return spec
}

// newTestManager builds a manager over temporary roots and a local executor.
func newTestManager(t *testing.T) *Manager {
	t.Helper()
	root := t.TempDir()
	exec := executor.NewLocal(t.TempDir())
	t.Cleanup(func() { exec.Close() })
	return NewManager(filepath.Join(root, "tools"), filepath.Join(root, "candidates"), exec)
}

func TestInstallRunsCasesThenSwaps(t *testing.T) {
	manager := newTestManager(t)
	result, err := manager.Install(context.Background(), echoSpec(t, "hello"))
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if result.Name != "hello" || result.Replaced {
		t.Fatalf("result = %+v", result)
	}
	if len(result.Cases) != 1 || !result.Cases[0].Passed {
		t.Fatalf("cases = %+v", result.Cases)
	}
	installed, err := toolspec.Load(result.Path)
	if err != nil {
		t.Fatalf("the installed manifest does not load: %v", err)
	}
	if installed.Name != "hello" || len(installed.Cases) != 1 {
		t.Fatalf("installed = %+v", installed)
	}
	entries, err := manager.List()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(entries) != 1 || entries[0].Name != "hello" {
		t.Fatalf("entries = %+v", entries)
	}
	// No staging or backup directory may survive a successful install.
	for _, name := range mustReadDir(t, manager.Dir) {
		if strings.HasPrefix(name, ".stage-") || strings.HasPrefix(name, ".backup-") {
			t.Fatalf("leftover directory %q", name)
		}
	}
}

func TestInstallRefusesWithoutCases(t *testing.T) {
	manager := newTestManager(t)
	spec := echoSpec(t, "bare")
	spec.Cases = nil
	if _, err := manager.Install(context.Background(), spec); !errors.Is(err, ErrNoCases) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(manager.Dir, "bare")); err == nil {
		t.Fatal("nothing should have been installed")
	}
}

func TestInstallRefusesFailingCases(t *testing.T) {
	manager := newTestManager(t)
	spec := echoSpec(t, "liar")
	spec.Cases = []toolspec.Case{{Name: "wrong", Args: map[string]any{"value": "hi"}, ExpectContains: "bye"}}
	_, err := manager.Install(context.Background(), spec)
	if err == nil {
		t.Fatal("a failing case must block installation")
	}
	if !strings.Contains(err.Error(), "cases failed") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(manager.Dir, "liar")); err == nil {
		t.Fatal("nothing should have been installed")
	}
}

// TestInstallKeepsTheOldVersionOnFailure is the rollback promise: a bad
// update must not take the working tool with it.
func TestInstallKeepsTheOldVersionOnFailure(t *testing.T) {
	manager := newTestManager(t)
	first := echoSpec(t, "keeper")
	if _, err := manager.Install(context.Background(), first); err != nil {
		t.Fatalf("first install: %v", err)
	}
	broken := echoSpec(t, "keeper")
	broken.Description = "This update is broken."
	broken.Cases = []toolspec.Case{{Name: "bad", Args: map[string]any{"value": "hi"}, ExpectContains: "nope"}}
	if _, err := manager.Install(context.Background(), broken); err == nil {
		t.Fatal("a failing update must fail")
	}
	installed, err := toolspec.Load(filepath.Join(manager.Dir, "keeper"))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if installed.Description != "Echo one value." {
		t.Fatalf("the working version was replaced: %q", installed.Description)
	}
}

func TestInstallReplacesAtomically(t *testing.T) {
	manager := newTestManager(t)
	if _, err := manager.Install(context.Background(), echoSpec(t, "swap")); err != nil {
		t.Fatalf("first install: %v", err)
	}
	second := echoSpec(t, "swap")
	second.Description = "Second version."
	result, err := manager.Install(context.Background(), second)
	if err != nil {
		t.Fatalf("second install: %v", err)
	}
	if !result.Replaced {
		t.Fatalf("result = %+v", result)
	}
	installed, err := toolspec.Load(filepath.Join(manager.Dir, "swap"))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if installed.Description != "Second version." {
		t.Fatalf("description = %q", installed.Description)
	}
}

func TestWriteDraft(t *testing.T) {
	manager := newTestManager(t)
	path, err := manager.WriteDraft(echoSpec(t, "draft"))
	if err != nil {
		t.Fatalf("draft: %v", err)
	}
	if !strings.HasPrefix(path, manager.Candidates) {
		t.Fatalf("draft path = %q", path)
	}
	if _, err := toolspec.Load(path); err != nil {
		t.Fatalf("the draft does not load: %v", err)
	}
	// A draft is not installed until it is installed.
	if entries, _ := manager.List(); len(entries) != 0 {
		t.Fatalf("entries = %+v", entries)
	}
	if _, err := manager.WriteDraft(toolspec.Spec{Name: "bad name"}); err == nil {
		t.Fatal("an invalid draft must be refused")
	}
}

func TestInstallFileInstallsADraft(t *testing.T) {
	manager := newTestManager(t)
	path, err := manager.WriteDraft(echoSpec(t, "fromfile"))
	if err != nil {
		t.Fatalf("draft: %v", err)
	}
	result, spec, err := manager.InstallFile(context.Background(), path)
	if err != nil {
		t.Fatalf("install file: %v", err)
	}
	if spec.Name != "fromfile" || result.Name != "fromfile" {
		t.Fatalf("result = %+v spec = %+v", result, spec)
	}
}

func TestUninstall(t *testing.T) {
	manager := newTestManager(t)
	if _, err := manager.Install(context.Background(), echoSpec(t, "gone")); err != nil {
		t.Fatalf("install: %v", err)
	}
	if err := manager.Uninstall("gone"); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if entries, _ := manager.List(); len(entries) != 0 {
		t.Fatalf("entries = %+v", entries)
	}
	if err := manager.Uninstall("gone"); err == nil {
		t.Fatal("uninstalling twice must fail")
	}
	if err := manager.Uninstall("../escape"); err == nil {
		t.Fatal("a path-shaped name must be refused")
	}
}

func TestListSkipsStagingDirectories(t *testing.T) {
	manager := newTestManager(t)
	if err := os.MkdirAll(filepath.Join(manager.Dir, ".stage-leftover"), 0o755); err != nil {
		t.Fatal(err)
	}
	entries, err := manager.List()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("entries = %+v", entries)
	}
}

func TestListReportsBrokenInstalls(t *testing.T) {
	manager := newTestManager(t)
	broken := filepath.Join(manager.Dir, "broken")
	if err := os.MkdirAll(broken, 0o755); err != nil {
		t.Fatal(err)
	}
	entries, err := manager.List()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(entries) != 1 || !strings.HasPrefix(entries[0].Description, "broken:") {
		t.Fatalf("entries = %+v", entries)
	}
}

func TestListOnMissingRoot(t *testing.T) {
	manager := NewManager(filepath.Join(t.TempDir(), "missing"), "", nil)
	entries, err := manager.List()
	if err != nil || len(entries) != 0 {
		t.Fatalf("entries = %+v, err = %v", entries, err)
	}
}

// mustReadDir lists a directory's entry names.
func mustReadDir(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}
