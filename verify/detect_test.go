package verify

import (
	"os"
	"path/filepath"
	"testing"
)

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDetectGoProject(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "go.mod", "module example.test\n")
	commands := Detect(dir)
	if len(commands) != 1 || commands[0].Command != "go test ./..." {
		t.Fatalf("commands = %#v", commands)
	}
}

func TestDetectNodeProject(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "package.json", `{"scripts":{"test":"node test.js"}}`)
	commands := Detect(dir)
	if len(commands) != 1 || commands[0].Command != "npm test" {
		t.Fatalf("commands = %#v", commands)
	}
}

func TestDetectNodeWithoutTestScript(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "package.json", `{"scripts":{"build":"tsc"}}`)
	if commands := Detect(dir); len(commands) != 0 {
		t.Fatalf("commands = %#v", commands)
	}
}

func TestDetectPythonProject(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "tests"), 0o755); err != nil {
		t.Fatal(err)
	}
	commands := Detect(dir)
	if len(commands) != 1 || commands[0].Command != "python3 -m pytest -q" {
		t.Fatalf("commands = %#v", commands)
	}
}

func TestDetectMakefile(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "Makefile", "build:\n\tgo build ./...\n\ntest:\n\tgo test ./...\n")
	commands := Detect(dir)
	if len(commands) != 1 || commands[0].Command != "make test" {
		t.Fatalf("commands = %#v", commands)
	}
}

func TestDetectMakefileWithoutTestTarget(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "Makefile", "build:\n\tgo build ./...\n")
	if commands := Detect(dir); len(commands) != 0 {
		t.Fatalf("commands = %#v", commands)
	}
}

func TestDetectPrefersOneEcosystem(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "go.mod", "module example.test\n")
	writeFile(t, dir, "package.json", `{"scripts":{"test":"node test.js"}}`)
	writeFile(t, dir, "Makefile", "test:\n\ttrue\n")
	commands := Detect(dir)
	if len(commands) != 1 || commands[0].Name != "go test" {
		t.Fatalf("commands = %#v, want only the Go check", commands)
	}
}

func TestDetectEmptyDirectory(t *testing.T) {
	if commands := Detect(t.TempDir()); len(commands) != 0 {
		t.Fatalf("commands = %#v", commands)
	}
}

func TestDetectNodePackageManagerFromLockfile(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "package.json", `{"scripts":{"test":"vitest"}}`)
	writeFile(t, dir, "pnpm-lock.yaml", "lockfileVersion: 9\n")
	commands := Detect(dir)
	if len(commands) != 1 || commands[0].Command != "pnpm test" || commands[0].Name != "pnpm test" {
		t.Fatalf("commands = %#v", commands)
	}
}

func TestDetectRustProject(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "Cargo.toml", "[package]\nname = \"x\"\n")
	commands := Detect(dir)
	if len(commands) != 1 || commands[0].Command != "cargo test" {
		t.Fatalf("commands = %#v", commands)
	}
}

func TestDetectPythonFromTestsDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "tests"), 0o755); err != nil {
		t.Fatal(err)
	}
	commands := Detect(dir)
	if len(commands) != 1 || commands[0].Command != "python3 -m pytest -q" || commands[0].Name != "pytest" {
		t.Fatalf("commands = %#v", commands)
	}
}
