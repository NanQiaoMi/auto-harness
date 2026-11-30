package runtime

import (
	"fmt"
	"strings"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/executor"
)

// buildExecutor turns the configuration into the backend the tools use.
//
// The OS shell sandbox and the Docker backend are mutually exclusive:
// the sandbox confines a host process, while the Docker tool runs the
// docker CLI (which needs the daemon socket and, for a build, the
// network). Silently ignoring one of them would misrepresent what the
// command can reach, so the combination is an error.
func buildExecutor(cfg *config.Config, workdir string) (executor.Executor, error) {
	ec := executor.Config{}
	if cfg != nil && cfg.Executor != nil {
		ec.Backend = cfg.Executor.Backend
		ec.Image = cfg.Executor.Image
		ec.Network = cfg.Executor.Network
		ec.CPUs = cfg.Executor.CPUs
		ec.Memory = cfg.Executor.Memory
		ec.Docker = cfg.Executor.Docker
		ec.Workspace = cfg.Executor.Workspace
	}
	ec = ec.Normalize()
	if ec.Backend == executor.BackendDocker && cfg != nil && cfg.Sandbox {
		return nil, fmt.Errorf("executor: backend docker cannot be combined with sandbox; " +
			"the sandbox confines host processes and the container cannot run inside it")
	}
	return executor.New(ec, workdir)
}

func executorWorkspace(ec *config.ExecutorConfig) string {
	if ec == nil || strings.TrimSpace(ec.Workspace) == "" {
		return executor.DefaultDockerWorkspace
	}
	return ec.Workspace
}

func executorNetwork(ec *config.ExecutorConfig) string {
	if ec == nil || strings.TrimSpace(ec.Network) == "" {
		return executor.DefaultDockerNetwork
	}
	return ec.Network
}

// dockerEnvironmentPrompt tells the model where its tools run. Without
// it, a model that saw a host path in a Git result may try to read that
// path with a tool that only sees /workspace.
func dockerEnvironmentPrompt(workspace, image string) string {
	var b strings.Builder
	b.WriteString("\n\n## Execution environment\n")
	fmt.Fprintf(&b, "Shell commands and the read/write/edit tools run inside a Docker container (image %s). ", image)
	fmt.Fprintf(&b, "The project workspace is mounted at %s; use paths under %s.\n", workspace, workspace)
	b.WriteString("Only the workspace is mounted. Git and checkpoint commands run on the host against the same files.\n")
	return b.String()
}
