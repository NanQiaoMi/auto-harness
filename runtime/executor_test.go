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

// TestToolRootCoversEveryBackend keeps the file tools confined on a local
// run too. An empty root makes resolveToolPath skip containment, so a
// local `write /tmp/x` used to escape the workspace.
func TestToolRootCoversEveryBackend(t *testing.T) {
	workdir := t.TempDir()
	local, err := executor.New(executor.Config{Backend: executor.BackendLocal}, workdir)
	if err != nil {
		t.Fatal(err)
	}
	if root := toolRootFor(local, workdir); root == "" {
		t.Fatal("a local executor must root the file tools at its workspace")
	}
	if root, want := toolRootFor(local, workdir), local.Workspace(); root != want {
		t.Fatalf("root = %q, want the executor workspace %q", root, want)
	}
	// A nil executor falls back to the working directory rather than to no
	// containment at all.
	if root := toolRootFor(nil, workdir); root != workdir {
		t.Fatalf("nil executor root = %q, want %q", root, workdir)
	}
}
