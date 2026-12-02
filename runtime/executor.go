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

// remoteEnvironmentPrompt tells the model where its tools run.
//
// A model that saw a host path in a Git result may try to read that path with
// a tool that only sees the remote workspace, so the backend is stated once,
// in the static part of the prompt.
func remoteEnvironmentPrompt(exec executor.Executor, cfg *config.Config) string {
	if exec == nil {
		return ""
	}
	switch exec.Name() {
	case executor.BackendDocker:
		image := ""
		if cfg != nil && cfg.Executor != nil {
			image = cfg.Executor.Image
		}
		return dockerEnvironmentPrompt(exec.Workspace(), image)
	case executor.BackendSSH:
		host := ""
		if target, ok := exec.(interface{ RemoteHost() string }); ok {
			host = target.RemoteHost()
		}
		return sshEnvironmentPrompt(host, exec.Workspace())
	}
	return ""
}

// sshEnvironmentPrompt describes a remote run.
func sshEnvironmentPrompt(host, workspace string) string {
	var b strings.Builder
	b.WriteString("\n\n## Execution environment\n")
	fmt.Fprintf(&b, "Shell commands and the read/write/edit tools run on the remote host %s, in %s. ", host, workspace)
	fmt.Fprintf(&b, "Use paths under %s; host paths are not the remote filesystem.\n", workspace)
	b.WriteString("The workspace is copied there when the first command runs and copied back when the run ends. ")
	b.WriteString("Git, checkpoints, delegated agents and verification commands run on the host against the host copy, ")
	b.WriteString("so remote changes are not visible to them until the run ends.\n")
	return b.String()
}

// toolRootFor returns the root the file tools are confined to.
//
// Every backend gets one: a local run is rooted at its workspace just like
// a container run is rooted at the mount point. An empty root is not a
// neutral default — resolveToolPath treats it as "no containment", which
// is how an absolute path outside the workspace used to be writable.
func toolRootFor(ex executor.Executor, workdir string) string {
	if ex != nil {
		if root := ex.Workspace(); root != "" {
			return root
		}
	}
	return workdir
}
