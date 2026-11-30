//go:build !unix

package executor

import "os/exec"

// configureProcessGroup is a no-op on platforms without Unix process
// groups. CommandContext still kills the direct child.
func configureProcessGroup(cmd *exec.Cmd) {}
