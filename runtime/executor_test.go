package runtime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/executor"
)

func TestBuildExecutorDefaultsToLocal(t *testing.T) {
	ex, err := buildExecutor(&config.Config{}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer ex.Close()
	if ex.Name() != executor.BackendLocal {
		t.Fatalf("backend = %q, want local", ex.Name())
	}
}

func TestBuildExecutorDockerRequiresImage(t *testing.T) {
	_, err := buildExecutor(&config.Config{
		Executor: &config.ExecutorConfig{Backend: "docker"},
	}, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "image") {
		t.Fatalf("error = %v", err)
	}
}

func TestBuildExecutorRejectsSandboxWithDocker(t *testing.T) {
	_, err := buildExecutor(&config.Config{
		Sandbox:  true,
		Executor: &config.ExecutorConfig{Backend: "docker", Image: "alpine"},
	}, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "sandbox") {
		t.Fatalf("error = %v", err)
	}
}

func TestBuildExecutorDockerFromConfig(t *testing.T) {
	dir := t.TempDir()
	docker := filepath.Join(dir, "docker")
	if err := os.WriteFile(docker, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	ex, err := buildExecutor(&config.Config{
		Executor: &config.ExecutorConfig{
			Backend: "docker",
			Image:   "alpine:3.20",
			Network: "none",
		},
	}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer ex.Close()
	if ex.Name() != executor.BackendDocker {
		t.Fatalf("backend = %q, want docker", ex.Name())
	}
	if ex.Workspace() != executor.DefaultDockerWorkspace {
		t.Fatalf("workspace = %q", ex.Workspace())
	}
}

func TestDockerEnvironmentPromptNamesTheMount(t *testing.T) {
	prompt := dockerEnvironmentPrompt("/workspace", "golang:1.26")
	for _, want := range []string{"Docker container", "golang:1.26", "/workspace"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt does not mention %q:\n%s", want, prompt)
		}
	}
}
