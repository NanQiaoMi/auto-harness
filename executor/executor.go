// Package executor runs shell commands and file operations somewhere
// other than the harness process.
//
// A local executor keeps the historical behavior: commands run on the
// host and file tools touch the host filesystem. A Docker executor runs
// both inside a long-lived container whose only host mount is the
// workspace, so a command cannot reach the rest of the machine.
//
// The interface is deliberately small: the bash, read, write and edit
// tools use it, and a future SSH executor can implement the same
// contract without the tools learning a second abstraction.
package executor

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Backend names accepted by Config.Backend.
const (
	BackendLocal  = "local"
	BackendDocker = "docker"
)

// Defaults for a Docker executor.
const (
	DefaultDockerWorkspace = "/workspace"
	DefaultDockerNetwork   = "none"
	DefaultDockerCLI       = "docker"
)

// ErrClosed is returned when an operation uses a closed executor.
var ErrClosed = fmt.Errorf("executor: closed")

// Command is one shell invocation.
type Command struct {
	// Command is passed to the backend's shell as-is.
	Command string
	// Workdir is an absolute path in the executor's namespace. It is
	// empty when the caller wants the executor's default directory.
	Workdir string
	// Env adds environment variables for this command.
	Env []string
}

// Result is the outcome of a command that started successfully.
// A non-zero ExitCode is a normal result, not an error: the caller
// decides whether it matters.
type Result struct {
	Output   string
	ExitCode int
}

// ArgvRunner is an optional capability: running one program directly,
// without a shell.
//
// The tools use it for fixed binaries whose arguments may carry
// model-provided text, such as a search pattern. A shell would interpret
// that text; an argv array passes it through verbatim.
type ArgvRunner interface {
	// RunArgv runs argv in workdir (a path in the executor's own
	// namespace, empty for its default). A non-zero exit code is a
	// normal result.
	RunArgv(ctx context.Context, argv []string, workdir string) (Result, error)
}

// FileInfo is the subset of file metadata the tools use.
type FileInfo struct {
	Path    string
	Size    int64
	Mode    fs.FileMode
	ModTime time.Time
	IsDir   bool
}

// Executor runs commands and file operations for the tools.
type Executor interface {
	// Name identifies the backend: "local" or "docker".
	Name() string
	// Workspace is the directory the tools should use as their root,
	// in the executor's own path namespace. A Docker executor returns
	// the container mount point; a local executor returns the host
	// workspace.
	Workspace() string
	Run(ctx context.Context, req Command) (Result, error)
	ReadFile(ctx context.Context, path string) ([]byte, error)
	WriteFile(ctx context.Context, path string, data []byte, mode fs.FileMode) error
	Stat(ctx context.Context, path string) (FileInfo, error)
	Close() error
}

// Config describes the execution backend. The zero value is a local
// executor.
type Config struct {
	// Backend is "local" or "docker"; empty means local.
	Backend string
	// Image is the container image for the docker backend. It must
	// provide /bin/sh, cat, chmod, mkdir, wc and (ideally) stat.
	Image string
	// Network is the container's --network value. It defaults to
	// "none": a task that needs the network must opt in explicitly.
	Network string
	// CPUs and Memory are passed to docker run when non-empty.
	CPUs   string
	Memory string
	// Docker is the docker CLI executable. Empty means "docker".
	Docker string
	// Workspace is the container mount point. Empty means
	// /workspace.
	Workspace string
}

// Normalize fills the defaults.
func (c Config) Normalize() Config {
	c.Backend = strings.ToLower(strings.TrimSpace(c.Backend))
	if c.Backend == "" {
		c.Backend = BackendLocal
	}
	c.Image = strings.TrimSpace(c.Image)
	c.Network = strings.ToLower(strings.TrimSpace(c.Network))
	switch c.Network {
	case "":
		c.Network = DefaultDockerNetwork
	case "default":
		// "default" is not a docker network name; the default bridge
		// is what a user who wrote it means.
		c.Network = "bridge"
	}
	c.CPUs = strings.TrimSpace(c.CPUs)
	c.Memory = strings.TrimSpace(c.Memory)
	c.Docker = strings.TrimSpace(c.Docker)
	if c.Docker == "" {
		c.Docker = DefaultDockerCLI
	}
	c.Workspace = strings.TrimSpace(c.Workspace)
	if c.Workspace == "" {
		c.Workspace = DefaultDockerWorkspace
	}
	return c
}

// Validate checks a normalized configuration.
func (c Config) Validate() error {
	switch c.Backend {
	case BackendLocal:
		return nil
	case BackendDocker:
		if c.Image == "" {
			return fmt.Errorf("executor: backend docker requires an image (set executor.image)")
		}
		if !filepath.IsAbs(c.Workspace) {
			return fmt.Errorf("executor: workspace %q must be an absolute container path", c.Workspace)
		}
		return nil
	default:
		return fmt.Errorf("executor: unknown backend %q (use %q or %q)", c.Backend, BackendLocal, BackendDocker)
	}
}

// New builds an executor for the configured backend. hostRoot is the
// workspace directory as the harness sees it; the Docker backend bind
// mounts it at Config.Workspace.
func New(cfg Config, hostRoot string) (Executor, error) {
	cfg = cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	switch cfg.Backend {
	case BackendDocker:
		return newDocker(cfg, hostRoot)
	default:
		return NewLocal(hostRoot), nil
	}
}

// IsDocker reports whether the executor uses container paths. Tools use
// it to choose lexical path containment instead of host symlink
// resolution.
func IsDocker(e Executor) bool {
	return e != nil && e.Name() == BackendDocker
}

// absRoot returns the absolute host root, falling back to the input.
func absRoot(root string) string {
	if abs, err := filepath.Abs(root); err == nil {
		return abs
	}
	return root
}

// checkHostDir verifies that a Docker bind-mount source exists.
func checkHostDir(root string) (string, error) {
	if strings.TrimSpace(root) == "" {
		return "", fmt.Errorf("executor: docker backend requires a workspace directory")
	}
	abs := absRoot(root)
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("executor: workspace %s: %w", abs, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("executor: workspace %s is not a directory", abs)
	}
	return abs, nil
}
