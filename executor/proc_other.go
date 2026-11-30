//go:build !unix

package executor

import "os/exec"

// setProcessGroup is a no-op on platforms without Unix process groups.
func setProcessGroup(cmd *exec.Cmd) {}

// configureProcessGroup is a no-op on platforms without Unix process
// groups. CommandContext still kills the direct child.
func configureProcessGroup(cmd *exec.Cmd) {}

// signalGroup kills the direct child on platforms without Unix process
// groups; there is no group to signal.
func signalGroup(cmd *exec.Cmd, graceful bool) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	return cmd.Process.Kill()
}
