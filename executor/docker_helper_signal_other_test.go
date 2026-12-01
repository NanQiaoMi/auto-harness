//go:build !unix

package executor

import "os/exec"

// dieLikeTheChild is a no-op on platforms that have no signal exit
// status: there is nothing to mirror, and the child's own exit code is
// the only thing the caller can observe.
func dieLikeTheChild(*exec.ExitError) {}
