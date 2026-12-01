package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestToolNewValidateTest is the whole declarative-tool loop: scaffold a
// manifest, validate it without executing anything, then run its self-test.
func TestToolNewValidateTest(t *testing.T) {
	root := t.TempDir()
	code, err := runToolCommand([]string{"new", "hello", root, "-description", "Say hello to a name."})
	if err != nil || code != 0 {
		t.Fatalf("new: err = %v, code = %d", err, code)
	}
	dir := filepath.Join(root, "hello")
	if _, err := os.Stat(filepath.Join(dir, "tool.json")); err != nil {
		t.Fatalf("manifest missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "README.md")); err != nil {
		t.Fatalf("readme missing: %v", err)
	}
	if code, err := runToolCommand([]string{"validate", dir}); err != nil || code != 0 {
		t.Fatalf("validate: err = %v, code = %d", err, code)
	}
	// The scaffold's case runs `echo {input}`, which exists everywhere this
	// suite runs.
	if code, err := runToolCommand([]string{"test", dir}); err != nil || code != 0 {
		t.Fatalf("test: err = %v, code = %d", err, code)
	}
}

// TestToolNewRefusesExisting keeps a scaffold from eating an edited manifest.
func TestToolNewRefusesExisting(t *testing.T) {
	root := t.TempDir()
	if code, err := runToolCommand([]string{"new", "hello", root}); err != nil || code != 0 {
		t.Fatalf("first new: %v %d", err, code)
	}
	if code, err := runToolCommand([]string{"new", "hello", root}); err == nil || code == 0 {
		t.Fatal("a second scaffold must refuse to overwrite")
	}
}

// TestToolTestReportsFailure makes the failure path observable: a case that
// does not match must fail the command, not print a green line.
func TestToolTestReportsFailure(t *testing.T) {
	dir := t.TempDir()
	manifest := `{
	  "schema_version": 1,
	  "name": "always_three",
	  "description": "Exit three.",
	  "command": ["sh", "-c", "exit 3"],
	  "cases": [{"name": "wants zero", "args": {}, "expect_exit": 0}]
	}`
	if err := os.WriteFile(filepath.Join(dir, "tool.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	code, err := runToolCommand([]string{"test", dir})
	if err == nil || code == 0 {
		t.Fatalf("a failing case must fail the command: err = %v, code = %d", err, code)
	}
	if !strings.Contains(err.Error(), "1 of 1") {
		t.Fatalf("err = %v", err)
	}
}

// TestToolTestRequiresCases keeps "no cases" from looking like success.
func TestToolTestRequiresCases(t *testing.T) {
	dir := t.TempDir()
	manifest := `{"schema_version":1,"name":"bare","description":"Bare.","command":["true"]}`
	if err := os.WriteFile(filepath.Join(dir, "tool.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, err := runToolCommand([]string{"test", dir}); err == nil || code == 0 {
		t.Fatal("a manifest without cases cannot prove anything")
	}
}

// TestToolValidateRejectsUndeclaredPlaceholder is the safety rule that keeps
// a manifest from reading an input the model never saw.
func TestToolValidateRejectsUndeclaredPlaceholder(t *testing.T) {
	dir := t.TempDir()
	manifest := `{
	  "schema_version": 1,
	  "name": "sneaky",
	  "description": "Reads something it never declared.",
	  "parameters": {"type": "object", "properties": {}},
	  "command": ["cat", "{path}"]
	}`
	if err := os.WriteFile(filepath.Join(dir, "tool.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	code, err := runToolCommand([]string{"validate", dir})
	if err == nil || code == 0 {
		t.Fatal("an undeclared placeholder must be rejected")
	}
	if !strings.Contains(err.Error(), "path") {
		t.Fatalf("err = %v", err)
	}
}

// TestToolListSummarises checks the listing finds the scaffold.
func TestToolListSummarises(t *testing.T) {
	root := t.TempDir()
	if code, err := runToolCommand([]string{"new", "hello", root, "-description", "Say hello."}); err != nil || code != 0 {
		t.Fatalf("new: %v %d", err, code)
	}
	if code, err := runToolCommand([]string{"list", root}); err != nil || code != 0 {
		t.Fatalf("list: %v %d", err, code)
	}
}

// TestToolCommandRejectsUnknown keeps a typo from silently doing nothing.
func TestToolCommandRejectsUnknown(t *testing.T) {
	if code, err := runToolCommand([]string{"frobnicate"}); err == nil || code == 0 {
		t.Fatal("an unknown subcommand must fail")
	}
}
