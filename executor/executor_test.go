package executor

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigNormalizeAndValidate(t *testing.T) {
	cfg := Config{}.Normalize()
	if cfg.Backend != BackendLocal {
		t.Fatalf("backend = %q", cfg.Backend)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}

	docker := Config{Backend: "docker"}.Normalize()
	if err := docker.Validate(); err == nil || !strings.Contains(err.Error(), "image") {
		t.Fatalf("missing image error = %v", err)
	}
	docker.Image = "alpine"
	if err := docker.Validate(); err != nil {
		t.Fatal(err)
	}
	if docker.Workspace != DefaultDockerWorkspace || docker.Network != DefaultDockerNetwork {
		t.Fatalf("docker defaults = %+v", docker)
	}

	bad := Config{Backend: "podman"}.Normalize()
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "unknown backend") {
		t.Fatalf("unknown backend error = %v", err)
	}
}

func TestNewRejectsDockerWithoutWorkspace(t *testing.T) {
	_, err := New(Config{Backend: BackendDocker, Image: "alpine"}, "")
	if err == nil || !strings.Contains(err.Error(), "workspace") {
		t.Fatalf("error = %v", err)
	}
}

func TestNewLocalFromConfig(t *testing.T) {
	root := t.TempDir()
	ex, err := New(Config{}, root)
	if err != nil {
		t.Fatal(err)
	}
	defer ex.Close()
	if ex.Name() != BackendLocal {
		t.Fatalf("name = %q", ex.Name())
	}
	if ex.Workspace() != root {
		t.Fatalf("workspace = %q, want %q", ex.Workspace(), root)
	}
}

func TestDockerContainerPathRejectsEscape(t *testing.T) {
	d := &Docker{cfg: Config{Workspace: "/workspace"}}
	cases := map[string]string{
		"":                    "/workspace",
		"/workspace/a":        "/workspace/a",
		"a/b":                 "/workspace/a/b",
		"/workspace/../etc/x": "",
		"/etc/passwd":         "",
		`a\b`:                 "/workspace/a/b",
		`C:\Users\me\x`:       "",
		"../escape":           "",
	}
	for input, want := range cases {
		got, err := d.containerPath(input)
		if want == "" {
			if err == nil || !strings.Contains(err.Error(), "outside") {
				t.Fatalf("containerPath(%q) error = %v", input, err)
			}
			continue
		}
		if err != nil || got != want {
			t.Fatalf("containerPath(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
	if got, err := d.containerPath(filepath.Join("/workspace", "x")); err != nil || got != "/workspace/x" {
		t.Fatalf("nested path = %q, %v", got, err)
	}
}
