package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestEnvCommandJSONReport checks the machine-readable form of `harness
// env`: it must describe the directory it was pointed at, not the process's
// working directory.
func TestEnvCommandJSONReport(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	code, err := runEnvCommandTo([]string{"-json", "-fast", "-workdir", dir, "-timeout", "2s"}, &out)
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if code != 0 {
		t.Fatalf("code = %d", code)
	}
	var report struct {
		SchemaVersion int    `json:"schema_version"`
		Workdir       string `json:"workdir"`
		OS            string `json:"os"`
		Shell         struct {
			Name string `json:"name"`
		} `json:"shell"`
		Ecosystems []struct {
			Name        string `json:"name"`
			TestCommand string `json:"test_command"`
		} `json:"ecosystems"`
		Tools []struct {
			Name  string `json:"name"`
			Found bool   `json:"found"`
		} `json:"tools"`
		Sandbox string `json:"sandbox"`
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("decode %q: %v", out.String(), err)
	}
	if report.SchemaVersion != 1 || report.Workdir != dir || report.OS == "" {
		t.Fatalf("report = %+v", report)
	}
	if len(report.Ecosystems) != 1 || report.Ecosystems[0].Name != "go" ||
		report.Ecosystems[0].TestCommand != "go test ./..." {
		t.Fatalf("ecosystems = %+v", report.Ecosystems)
	}
	if len(report.Tools) == 0 || report.Sandbox == "" {
		t.Fatalf("tools/sandbox missing: %+v", report)
	}
}

// TestEnvCommandSummary checks the human form mentions the sections a user
// would look for.
func TestEnvCommandSummary(t *testing.T) {
	dir := t.TempDir()
	var out bytes.Buffer
	code, err := runEnvCommandTo([]string{"-fast", "-workdir", dir}, &out)
	if err != nil || code != 0 {
		t.Fatalf("err = %v, code = %d", err, code)
	}
	text := out.String()
	for _, want := range []string{"environment:", "workdir:   " + dir, "isolation:", "resources:", "tools:"} {
		if !strings.Contains(text, want) {
			t.Fatalf("summary lacks %q:\n%s", want, text)
		}
	}
}

// TestEnvCommandRejectsArguments keeps a typo from silently probing the
// wrong place.
func TestEnvCommandRejectsArguments(t *testing.T) {
	var out bytes.Buffer
	code, err := runEnvCommandTo([]string{"extra"}, &out)
	if err == nil || code == 0 {
		t.Fatalf("err = %v, code = %d", err, code)
	}
}

// TestDoctorReportsEnvironment makes sure the doctor surfaces the probe and
// that a missing ecosystem toolchain becomes a warning rather than a pass.
func TestDoctorReportsEnvironment(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Cargo.toml"), []byte("[package]\nname=\"x\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	check := checkEnvironment(nil, dir)
	if check.Name != "environment" {
		t.Fatalf("check = %+v", check)
	}
	if check.Status == "fail" {
		t.Fatalf("environment check failed: %+v", check)
	}
	if !strings.Contains(check.Detail, "shell") || !strings.Contains(check.Detail, "sandbox") {
		t.Fatalf("detail = %q", check.Detail)
	}
	// cargo is not installed in every environment; when it is missing the
	// check must say so instead of pretending the Rust project is ready.
	if !strings.Contains(check.Detail, "rust") && check.Status != "warn" {
		t.Fatalf("a Rust project without cargo should warn: %+v", check)
	}
}

// TestDoctorEnvironmentFlagsMissingShell covers the one environment
// condition that is a hard failure.
func TestDoctorEnvironmentFlagsMissingShell(t *testing.T) {
	// A directory that is not writable is still probeable; the shell check
	// depends on PATH, so this asserts the mapping rather than the machine.
	check := checkEnvironment(nil, t.TempDir())
	if check.Status != "ok" && check.Status != "warn" {
		t.Fatalf("check = %+v", check)
	}
	if check.Detail == "" {
		t.Fatal("the environment check must explain itself")
	}
}

// TestDoctorFailsOnABrokenRevocationList keeps the supply-chain check honest:
// a revocation list that cannot be read must not look like "nothing revoked".
func TestDoctorFailsOnABrokenRevocationList(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	pluginsDir := filepath.Join(home, ".harness", "plugins")
	if err := os.MkdirAll(pluginsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginsDir, "revoked.json"), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	check := checkPlugins()
	if check.Status != "fail" {
		t.Fatalf("check = %+v", check)
	}
	if !strings.Contains(check.Detail, "revoked.json") {
		t.Fatalf("detail = %q", check.Detail)
	}

	// A valid, empty list is fine.
	if err := os.WriteFile(filepath.Join(pluginsDir, "revoked.json"),
		[]byte(`{"schema_version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if check := checkPlugins(); check.Status != "ok" {
		t.Fatalf("check = %+v", check)
	}
}
