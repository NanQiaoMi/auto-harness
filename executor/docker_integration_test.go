package executor

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// dockerTestImage returns an image that is already present locally. The
// test never pulls: an evaluation machine without network access should
// skip, not hang. Set AH_TEST_DOCKER_IMAGE to choose another image.
func dockerTestImage(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping docker integration test in -short mode")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker CLI is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "docker", "info", "--format", "{{.ServerVersion}}").Run(); err != nil {
		t.Skipf("docker daemon is not available: %v", err)
	}
	image := os.Getenv("AH_TEST_DOCKER_IMAGE")
	if image == "" {
		image = "alpine:3.20"
	}
	if err := exec.CommandContext(ctx, "docker", "image", "inspect", image).Run(); err != nil {
		t.Skipf("docker image %s is not present locally (docker pull %s or set AH_TEST_DOCKER_IMAGE)", image, image)
	}
	return image
}

// TestDockerExecutorMatchesLocal is the P2-1 acceptance check: the same
// file and command operations produce the same result in both backends.
func TestDockerExecutorMatchesLocal(t *testing.T) {
	image := dockerTestImage(t)

	localRoot := t.TempDir()
	local := NewLocal(localRoot)
	defer local.Close()

	dockerRoot := t.TempDir()
	dockerExec, err := New(Config{
		Backend: BackendDocker,
		Image:   image,
	}, dockerRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer dockerExec.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	type backend struct {
		name string
		ex   Executor
		root string
		path string
	}
	backends := []backend{
		{name: "local", ex: local, root: localRoot, path: localRoot + "/nested/a.txt"},
		{name: "docker", ex: dockerExec, root: dockerExec.Workspace(), path: dockerExec.Workspace() + "/nested/a.txt"},
	}
	for _, b := range backends {
		if err := b.ex.WriteFile(ctx, b.path, []byte("hello\n"), 0o644); err != nil {
			t.Fatalf("%s write: %v", b.name, err)
		}
		data, err := b.ex.ReadFile(ctx, b.path)
		if err != nil || string(data) != "hello\n" {
			t.Fatalf("%s read = %q, %v", b.name, data, err)
		}
		info, err := b.ex.Stat(ctx, b.path)
		if err != nil || info.IsDir || info.Size != 6 {
			t.Fatalf("%s stat = %+v, %v", b.name, info, err)
		}
		res, err := b.ex.Run(ctx, Command{Command: "cat nested/a.txt", Workdir: b.root})
		if err != nil || res.ExitCode != 0 || strings.TrimSpace(res.Output) != "hello" {
			t.Fatalf("%s run = %+v, %v", b.name, res, err)
		}
		res, err = b.ex.Run(ctx, Command{Command: "exit 9", Workdir: b.root})
		if err != nil || res.ExitCode != 9 {
			t.Fatalf("%s exit = %+v, %v", b.name, res, err)
		}
	}

	hostData, err := os.ReadFile(dockerRoot + "/nested/a.txt")
	if err != nil || string(hostData) != "hello\n" {
		t.Fatalf("docker write did not reach the bind mount: %q, %v", hostData, err)
	}
	if err := dockerExec.Close(); err != nil {
		t.Fatalf("docker close: %v", err)
	}
}
