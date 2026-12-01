package executor

// Capabilities describes what a backend can actually do.
//
// The tool layer supports three backends with different abilities: a local
// run can start background processes, a container usually has no network, and
// a remote host can do neither of the first two the same way. Reporting the
// matrix lets a caller degrade ("background processes are unavailable here")
// instead of discovering it as a runtime error.
type Capabilities struct {
	// Backend is the backend name.
	Backend string
	// Shell runs a command string through the backend's shell.
	Shell bool
	// Argv runs one program directly, without a shell.
	Argv bool
	// Files supports ReadFile, WriteFile and Stat.
	Files bool
	// Processes can start a long-lived background process.
	Processes bool
	// Network is where commands may reach: "host", "none", "bridge" or
	// "remote".
	Network string
}

// Capable is implemented by a backend that can describe itself.
type Capable interface {
	Capabilities() Capabilities
}

// CapabilitiesOf reports a backend's matrix, or a conservative default for a
// backend that does not implement Capable.
func CapabilitiesOf(e Executor) Capabilities {
	if e == nil {
		return Capabilities{Backend: "none"}
	}
	if capable, ok := e.(Capable); ok {
		return capable.Capabilities()
	}
	if _, ok := e.(ArgvRunner); ok {
		return Capabilities{Backend: e.Name(), Shell: true, Argv: true, Files: true, Network: "unknown"}
	}
	return Capabilities{Backend: e.Name(), Shell: true, Files: true, Network: "unknown"}
}

// Capabilities implements Capable.
func (l *Local) Capabilities() Capabilities {
	return Capabilities{Backend: BackendLocal, Shell: true, Argv: true, Files: true, Processes: true, Network: "host"}
}

// Capabilities implements Capable.
func (d *Docker) Capabilities() Capabilities {
	network := d.cfg.Network
	if network == "" {
		network = "none"
	}
	return Capabilities{Backend: BackendDocker, Shell: true, Argv: true, Files: true, Processes: true, Network: network}
}

// Capabilities implements Capable.
func (s *SSH) Capabilities() Capabilities {
	return Capabilities{Backend: BackendSSH, Shell: true, Argv: true, Files: true, Processes: false, Network: "remote"}
}

// Missing lists the capabilities a caller asked for and the backend lacks.
func (c Capabilities) Missing(want ...string) []string {
	var missing []string
	for _, name := range want {
		supported := false
		switch name {
		case "shell":
			supported = c.Shell
		case "argv":
			supported = c.Argv
		case "files":
			supported = c.Files
		case "processes":
			supported = c.Processes
		default:
			missing = append(missing, name)
			continue
		}
		if !supported {
			missing = append(missing, name)
		}
	}
	return missing
}
