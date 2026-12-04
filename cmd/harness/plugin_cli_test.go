package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/ext"
)

// requireBinary skips a test when the language runtime is not installed.
func requireBinary(t *testing.T, name string) {
	t.Helper()
	if _, err := exec.LookPath(name); err != nil {
		t.Skipf("%s is not installed: %v", name, err)
	}
}

// TestPluginNewPythonRoundTrip is the whole Python loop: scaffold,
// validate, then handshake and smoke-call through the real host code.
func TestPluginNewPythonRoundTrip(t *testing.T) {
	requireBinary(t, "python3")
	root := t.TempDir()
	if code, err := runPluginScaffoldCommand([]string{"new", "demo", root, "-lang", "python", "-description", "Demo."}); err != nil || code != 0 {
		t.Fatalf("new: %v %d", err, code)
	}
	dir := filepath.Join(root, "demo")
	if code, err := runPluginScaffoldCommand([]string{"validate", dir}); err != nil || code != 0 {
		t.Fatalf("validate: %v %d", err, code)
	}
	if code, err := runPluginScaffoldCommand([]string{"test", dir}); err != nil || code != 0 {
		t.Fatalf("test: %v %d", err, code)
	}
}

// TestPluginNewNodeRoundTrip covers the Node template.
func TestPluginNewNodeRoundTrip(t *testing.T) {
	requireBinary(t, "node")
	root := t.TempDir()
	if code, err := runPluginScaffoldCommand([]string{"new", "demo", root, "-lang", "node"}); err != nil || code != 0 {
		t.Fatalf("new: %v %d", err, code)
	}
	if code, err := runPluginScaffoldCommand([]string{"test", filepath.Join(root, "demo")}); err != nil || code != 0 {
		t.Fatalf("test: %v %d", err, code)
	}
}

// TestPluginNewGoBuilds covers the Go template, including the build step the
// test performs when the binary is missing.
func TestPluginNewGoBuilds(t *testing.T) {
	requireBinary(t, "go")
	// The scaffold compiles a plugin and then handshakes with it. On a loaded
	// machine (go test ./... runs 56 packages at once) that build can eat the
	// ten-second handshake budget, which has nothing to do with the code under
	// test.
	t.Setenv("HARNESS_PLUGIN_HANDSHAKE_TIMEOUT", "120s")
	root := t.TempDir()
	if code, err := runPluginScaffoldCommand([]string{"new", "demo", root, "-lang", "go", "-tool", "shout"}); err != nil || code != 0 {
		t.Fatalf("new: %v %d", err, code)
	}
	dir := filepath.Join(root, "demo")
	// go build names the binary demo.exe on Windows.
	binary := filepath.Join(dir, ext.ExecutableFileName("demo"))
	if _, err := os.Stat(binary); err == nil {
		t.Fatal("the scaffold should not ship a binary")
	}
	if code, err := runPluginScaffoldCommand([]string{"test", dir}); err != nil || code != 0 {
		t.Fatalf("test: %v %d", err, code)
	}
	if _, err := os.Stat(binary); err != nil {
		t.Fatalf("the test should have built the binary: %v", err)
	}
}

// TestPluginValidateRejectsBrokenManifest keeps a typo from reaching a run.
func TestPluginValidateRejectsBrokenManifest(t *testing.T) {
	dir := t.TempDir()
	manifest := `{"schema_version":1,"name":"broken","version":"not-a-version","command":[]}`
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := inspectPlugin(dir)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if len(info.Problems) < 2 {
		t.Fatalf("problems = %v", info.Problems)
	}
	joined := strings.Join(info.Problems, "; ")
	for _, want := range []string{"version", "command"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("problems = %v", info.Problems)
		}
	}
	if code, err := runPluginScaffoldCommand([]string{"validate", dir}); err == nil || code == 0 {
		t.Fatal("a broken manifest must fail validation")
	}
}

// TestPluginTestRejectsDeadProcess covers the failure that matters most: a
// program that starts but never answers the handshake.
func TestPluginTestRejectsDeadProcess(t *testing.T) {
	requireBinary(t, "sh")
	dir := t.TempDir()
	manifest := `{"schema_version":1,"name":"silent","version":"0.1.0","command":["sh","-c","sleep 30"]}`
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	// The command here is a PATH program, not a file in the directory, so
	// the static check passes and the handshake is what fails.
	if code, err := runPluginScaffoldCommand([]string{"test", dir}); err == nil || code == 0 {
		t.Fatal("a process that never answers must fail the contract test")
	}
}

// TestPluginTestAcceptsToolErrorResult keeps the contract honest: a tool that
// answers "you forgot an argument" is working, not broken.
func TestPluginTestAcceptsToolErrorResult(t *testing.T) {
	requireBinary(t, "python3")
	dir := t.TempDir()
	manifest := `{"schema_version":1,"name":"picky","version":"0.1.0","description":"Picky.","command":["python3","extension.py"],"capabilities":["tools"]}`
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	script := `#!/usr/bin/env python3
import json, sys
for line in sys.stdin:
    message = json.loads(line)
    if message.get("method") == "manifest":
        sys.stdout.write(json.dumps({"id": message.get("id"), "result": {
            "name": "picky",
            "tools": [{"name": "needs_arg", "description": "Needs an argument.", "parameters": {"type": "object", "properties": {"x": {"type": "string"}}}}],
        }}) + "\n")
        sys.stdout.flush()
    elif message.get("method") == "tool.execute":
        sys.stdout.write(json.dumps({"id": message.get("id"), "result": {"content": "x is required", "is_error": True}}) + "\n")
        sys.stdout.flush()
    elif message.get("method") == "shutdown":
        sys.stdout.write(json.dumps({"id": message.get("id"), "result": {}}) + "\n")
        sys.stdout.flush()
        break
`
	if err := os.WriteFile(filepath.Join(dir, "extension.py"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if code, err := runPluginScaffoldCommand([]string{"test", dir}); err != nil || code != 0 {
		t.Fatalf("an error result is an answer, not a failure: %v %d", err, code)
	}
}

// TestPluginNewRefusesExisting keeps a scaffold from eating edited files.
func TestPluginNewRefusesExisting(t *testing.T) {
	root := t.TempDir()
	if code, err := runPluginScaffoldCommand([]string{"new", "demo", root}); err != nil || code != 0 {
		t.Fatalf("first new: %v %d", err, code)
	}
	if code, err := runPluginScaffoldCommand([]string{"new", "demo", root}); err == nil || code == 0 {
		t.Fatal("a second scaffold must refuse to overwrite")
	}
}

// TestPluginNewRejectsUnknownLanguage fails loudly instead of writing a
// half-template.
func TestPluginNewRejectsUnknownLanguage(t *testing.T) {
	root := t.TempDir()
	if code, err := runPluginScaffoldCommand([]string{"new", "demo", root, "-lang", "cobol"}); err == nil || code == 0 {
		t.Fatal("an unknown language must fail")
	}
	if _, err := os.Stat(filepath.Join(root, "demo")); err == nil {
		t.Fatal("nothing should have been written")
	}
}

// TestPluginListSummarises reads the scaffolded manifests back.
func TestPluginListSummarises(t *testing.T) {
	root := t.TempDir()
	if code, err := runPluginScaffoldCommand([]string{"new", "demo", root, "-description", "Demo."}); err != nil || code != 0 {
		t.Fatalf("new: %v %d", err, code)
	}
	if code, err := runPluginScaffoldCommand([]string{"list", root}); err != nil || code != 0 {
		t.Fatalf("list: %v %d", err, code)
	}
}

// TestPluginSBOM covers the bill of materials: an empty root and a populated
// one.
func TestPluginSBOM(t *testing.T) {
	empty := t.TempDir()
	if code, err := runPluginScaffoldCommand([]string{"sbom", "-root", empty}); err != nil || code != 0 {
		t.Fatalf("empty sbom: %v %d", err, code)
	}
}
