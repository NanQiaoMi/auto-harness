package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/egress"
)

func TestCheckSessionDirWritable(t *testing.T) {
	check := checkSessionDir(&config.Config{SessionDir: t.TempDir()})
	if check.Status != "ok" {
		t.Fatalf("check = %+v", check)
	}
}

func TestCheckSessionDirRejectsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	check := checkSessionDir(&config.Config{SessionDir: path})
	if check.Status != "fail" {
		t.Fatalf("check = %+v, want fail", check)
	}
}

func TestCheckProviderDoesNotLeakKey(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "super-secret-key")
	check := checkProvider(&config.Config{Model: "claude-haiku-5-5", Provider: "anthropic"})
	if check.Status != "ok" {
		t.Fatalf("check = %+v", check)
	}
	if strings.Contains(check.Detail, "super-secret-key") {
		t.Fatal("doctor detail leaked the API key")
	}
}

func TestCheckProviderWarnsWithoutKey(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	check := checkProvider(&config.Config{Model: "claude-haiku-5-5", Provider: "anthropic"})
	if check.Status != "warn" {
		t.Fatalf("check = %+v, want warn", check)
	}
}

func TestCheckDocumentsWarnsWithoutPDFTools(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	check := checkDocuments()
	if check.Status != "warn" || !strings.Contains(check.Detail, "no PDF tools") {
		t.Fatalf("check = %+v", check)
	}
}

// discoveredBinaryName is the file name a stub needs to be visible to
// exec.LookPath on this platform. Windows resolves only names carrying an
// extension listed in PATHEXT, so the extensionless stub that stands in
// for an installed tool on POSIX is invisible there; the real poppler
// build ships pdftotext.exe for the same reason.
//
// The stub is never executed, only probed, so the name is the whole
// difference between the two platforms.
func discoveredBinaryName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func TestCheckDocumentsReportsPartialTools(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, discoveredBinaryName("pdftotext")), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	check := checkDocuments()
	if check.Status != "warn" || !strings.Contains(check.Detail, "rendering") {
		t.Fatalf("check = %+v", check)
	}
}

func TestCheckDocumentsReportsAvailableTools(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"pdftotext", "pdftoppm"} {
		if err := os.WriteFile(filepath.Join(dir, discoveredBinaryName(name)), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	check := checkDocuments()
	if check.Status != "ok" || !strings.Contains(check.Detail, "pdftotext") || !strings.Contains(check.Detail, "pdftoppm") {
		t.Fatalf("check = %+v", check)
	}
}

func TestCheckWorkspaceDetectsGit(t *testing.T) {
	dir := t.TempDir()
	check := checkWorkspace(dir)
	if check.Status != "ok" || !strings.Contains(check.Detail, "not a git repository") {
		t.Fatalf("check = %+v", check)
	}
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	check = checkWorkspace(dir)
	if !strings.Contains(check.Detail, "git repository") {
		t.Fatalf("check = %+v, want git", check)
	}
}

// TestDoctorPrintsPluginEgressCoverage pins the coverage sentence the
// acceptance looks for: the doctor line says how far a plugin child
// process's traffic is constrained, in every mode.
func TestDoctorPrintsPluginEgressCoverage(t *testing.T) {
	var out strings.Builder
	printDoctorChecks(&out, []doctorCheck{checkPluginEgress(&config.Config{})}, true)
	if !strings.Contains(out.String(), "插件出网约束") {
		t.Fatalf("doctor output = %q, want the plugin egress coverage label", out.String())
	}
	if !strings.Contains(out.String(), "proxy env") {
		t.Fatalf("doctor output = %q, want the proxy coverage", out.String())
	}
}

// TestCheckPluginEgressIsHonestAboutThePlatform checks that the line does
// not claim OS enforcement on a platform that has none.
func TestCheckPluginEgressIsHonestAboutThePlatform(t *testing.T) {
	check := checkPluginEgress(&config.Config{})
	if check.Status == "fail" {
		t.Fatalf("coverage is informational, not a failure: %+v", check)
	}
	switch runtime.GOOS {
	case "darwin", "linux":
		if check.Status != "ok" {
			t.Fatalf("check = %+v, want the OS mechanism to be reported as available", check)
		}
		if !strings.Contains(check.Detail, "seatbelt") && !strings.Contains(check.Detail, "landlock+seccomp") {
			t.Fatalf("detail = %q, want the kernel mechanism", check.Detail)
		}
	default:
		if check.Status != "warn" {
			t.Fatalf("check = %+v, want a warning without an OS mechanism", check)
		}
		if !strings.Contains(check.Detail, "no OS network confinement") {
			t.Fatalf("detail = %q, want the missing confinement stated", check.Detail)
		}
	}
}

// TestCheckPluginEgressReportsTheConfiguredPolicy checks the line follows
// the configuration instead of being a constant.
func TestCheckPluginEgressReportsTheConfiguredPolicy(t *testing.T) {
	check := checkPluginEgress(&config.Config{
		Egress:         &config.EgressConfig{Default: "deny"},
		SandboxPlugins: true,
	})
	if !strings.Contains(check.Detail, "egress rules in effect") {
		t.Fatalf("detail = %q, want the policy mode", check.Detail)
	}
	// Where the platform cannot confine a plugin (Windows), the line must
	// say the sandbox was requested but is missing, not that it is on.
	wantSandbox := "plugin sandbox on"
	if !egress.CurrentConfinement().Enforced() {
		wantSandbox = "plugin sandbox requested but this platform has none"
	}
	if !strings.Contains(check.Detail, wantSandbox) {
		t.Fatalf("detail = %q, want %q", check.Detail, wantSandbox)
	}
	off := checkPluginEgress(&config.Config{})
	if !strings.Contains(off.Detail, "no egress rules") {
		t.Fatalf("detail = %q, want the unrestricted mode", off.Detail)
	}
}
