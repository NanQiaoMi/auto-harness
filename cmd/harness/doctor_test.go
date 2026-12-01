package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/config"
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

func TestCheckDocumentsReportsPartialTools(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "pdftotext"), []byte("#!/bin/sh\n"), 0o755); err != nil {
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
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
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
