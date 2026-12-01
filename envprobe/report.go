package envprobe

import (
	"encoding/json"
	"fmt"
	"strings"
)

// promptToolLimit and promptMissingLimit bound the environment block so it
// stays a few hundred tokens no matter how many binaries a machine has.
const (
	promptToolLimit    = 12
	promptMissingLimit = 8
)

// JSON renders the report for machines.
func (r Report) JSON() ([]byte, error) {
	return json.MarshalIndent(r, "", "  ")
}

// Summary renders the report for a human reading a terminal.
func (r Report) Summary() string {
	var b strings.Builder
	fmt.Fprintf(&b, "environment: %s/%s", r.OS, r.Arch)
	if r.Kernel != "" {
		fmt.Fprintf(&b, " (%s)", r.Kernel)
	}
	if r.Fast {
		b.WriteString(" [fast probe]")
	}
	b.WriteString("\n")
	fmt.Fprintf(&b, "  workdir:   %s\n", r.Workdir)
	if r.Shell.Path != "" {
		fmt.Fprintf(&b, "  shell:     %s (%s) [%s]\n", r.Shell.Name, r.Shell.Path, r.Shell.Source)
	} else {
		b.WriteString("  shell:     none found\n")
	}
	if r.Terminal != "" {
		fmt.Fprintf(&b, "  terminal:  %s\n", r.Terminal)
	}
	fmt.Fprintf(&b, "  isolation: container=%s ci=%s sandbox=%s\n", containerName(r.Container), valueOr(r.CI, "none"), r.Sandbox)
	if r.Resources.MemoryBytes > 0 || r.Resources.DiskFreeBytes > 0 {
		fmt.Fprintf(&b, "  resources: %d cpus, %s memory, %s free disk\n",
			r.Resources.CPUs, humanBytes(r.Resources.MemoryBytes), humanBytes(r.Resources.DiskFreeBytes))
	} else {
		fmt.Fprintf(&b, "  resources: %d cpus\n", r.Resources.CPUs)
	}
	if r.Executor != nil {
		fmt.Fprintf(&b, "  executor:  %s (%s)", r.Executor.Backend, capabilityList(*r.Executor))
		if r.Executor.Workspace != "" {
			fmt.Fprintf(&b, " workspace=%s", r.Executor.Workspace)
		}
		b.WriteString("\n")
	}
	if r.Git != nil {
		where := "branch=" + valueOr(r.Git.Branch, "detached")
		if r.Git.Detached {
			where = "detached@" + r.Git.Commit
		}
		fmt.Fprintf(&b, "  git:       root=%s %s", r.Git.Root, where)
		if r.Git.RemoteHost != "" {
			fmt.Fprintf(&b, " remote=%s", r.Git.RemoteHost)
		}
		b.WriteString("\n")
	} else {
		b.WriteString("  git:       none\n")
	}
	if len(r.Ecosystems) > 0 {
		parts := make([]string, 0, len(r.Ecosystems))
		for _, ecosystem := range r.Ecosystems {
			description := ecosystem.Name + " (" + ecosystem.Marker + ")"
			if ecosystem.TestCommand != "" {
				description += " -> " + ecosystem.TestCommand
			} else {
				description += " -> no test command"
			}
			parts = append(parts, description)
		}
		fmt.Fprintf(&b, "  ecosystems: %s\n", strings.Join(parts, ", "))
	} else {
		b.WriteString("  ecosystems: none detected\n")
	}
	fmt.Fprintf(&b, "  network:   proxy=%s offline=%t\n", proxyName(r.Proxy), r.Offline)
	b.WriteString("  tools:\n")
	for _, tool := range r.Tools {
		if !tool.Found {
			continue
		}
		version := tool.Version
		if version == "" {
			version = "(version unknown)"
		}
		fmt.Fprintf(&b, "    %-10s %-14s %s\n", tool.Name, version, tool.Path)
	}
	if missing := r.MissingTools(); len(missing) > 0 {
		fmt.Fprintf(&b, "  missing:   %s\n", strings.Join(missing, ", "))
	}
	if len(r.Warnings) > 0 {
		for _, warning := range r.Warnings {
			fmt.Fprintf(&b, "  warning:   %s\n", warning)
		}
	}
	return b.String()
}

// PromptBlock is the bounded form that rides in the system prompt. It
// answers "where am I" for the model: the shell it can rely on, whether a
// sandbox is active, the repository, the project's own test command and
// which binaries exist. The block is derived only from the report, so it
// is stable for a session and does not move the prompt-cache prefix.
func (r Report) PromptBlock() string {
	// A zero report has nothing to say. Without this guard a disabled or
	// failed probe would still inject an empty `<environment>` block and
	// tell the model its OS is "".
	if r.OS == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("<environment>\n")
	fmt.Fprintf(&b, "os: %s/%s; shell: %s", r.OS, r.Arch, valueOr(r.Shell.Name, "unknown"))
	if r.Shell.Path != "" {
		fmt.Fprintf(&b, " (%s)", r.Shell.Path)
	}
	if r.Resources.CPUs > 0 {
		fmt.Fprintf(&b, "; cpus: %d", r.Resources.CPUs)
	}
	b.WriteString("\n")
	fmt.Fprintf(&b, "isolation: container=%s; ci=%s; sandbox=%s\n",
		containerName(r.Container), valueOr(r.CI, "none"), r.Sandbox)
	if r.Executor != nil {
		fmt.Fprintf(&b, "executor: %s (%s)\n", r.Executor.Backend, capabilityList(*r.Executor))
	}
	if r.Git != nil {
		state := "branch=" + valueOr(r.Git.Branch, "detached")
		if r.Git.Detached {
			state = "detached@" + r.Git.Commit
		}
		fmt.Fprintf(&b, "git: root=%s; %s", r.Git.Root, state)
		if r.Git.RemoteHost != "" {
			fmt.Fprintf(&b, "; remote=%s", r.Git.RemoteHost)
		}
		b.WriteString("\n")
	}
	if len(r.Ecosystems) > 0 {
		parts := make([]string, 0, len(r.Ecosystems))
		for _, ecosystem := range r.Ecosystems {
			description := ecosystem.Name
			if ecosystem.TestCommand != "" {
				description += " [" + ecosystem.TestCommand + "]"
			}
			parts = append(parts, description)
		}
		fmt.Fprintf(&b, "ecosystems: %s\n", strings.Join(parts, "; "))
	}
	if found := r.ToolNames(); len(found) > 0 {
		described := make([]string, 0, len(found))
		for index, name := range found {
			if index >= promptToolLimit {
				described = append(described, fmt.Sprintf("+%d more", len(found)-promptToolLimit))
				break
			}
			if version := r.Version(name); version != "" {
				described = append(described, name+" "+version)
			} else {
				described = append(described, name)
			}
		}
		fmt.Fprintf(&b, "tools: %s\n", strings.Join(described, ", "))
	}
	if missing := r.MissingTools(); len(missing) > 0 {
		shown := missing
		suffix := ""
		if len(shown) > promptMissingLimit {
			suffix = fmt.Sprintf(" (+%d more)", len(shown)-promptMissingLimit)
			shown = shown[:promptMissingLimit]
		}
		fmt.Fprintf(&b, "missing: %s%s\n", strings.Join(shown, ", "), suffix)
	}
	if r.Proxy.HTTP || r.Proxy.HTTPS {
		fmt.Fprintf(&b, "network: proxy in use; offline=%t\n", r.Offline)
	} else if r.Offline {
		fmt.Fprintf(&b, "network: offline\n")
	}
	b.WriteString("</environment>")
	return b.String()
}

// capabilityList renders the executor's abilities compactly.
func capabilityList(info ExecutorInfo) string {
	var parts []string
	for _, item := range []struct {
		name string
		on   bool
	}{
		{"shell", info.Shell}, {"argv", info.Argv}, {"files", info.Files}, {"processes", info.Processes},
	} {
		if item.on {
			parts = append(parts, item.name)
		}
	}
	if info.Network != "" {
		parts = append(parts, "network="+info.Network)
	}
	if len(parts) == 0 {
		return "no shell access"
	}
	return strings.Join(parts, ", ")
}

// containerName is the runtime name, or "none" when the probe found no
// container markers.
func containerName(container Container) string {
	if !container.Detected {
		return "none"
	}
	if container.Runtime == "" {
		return "unknown"
	}
	return container.Runtime
}

// proxyName summarises the proxy flags.
func proxyName(proxy Proxy) string {
	switch {
	case proxy.HTTP && proxy.HTTPS:
		return "http+https"
	case proxy.HTTPS:
		return "https"
	case proxy.HTTP:
		return "http"
	}
	return "none"
}

// valueOr returns value, or fallback when value is empty.
func valueOr(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// humanBytes formats a byte count for the summary.
func humanBytes(bytes uint64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	div, exp := uint64(unit), 0
	for n := bytes / unit; n >= unit && exp < 4; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(bytes)/float64(div), "KMGTP"[exp])
}
