//go:build unix

package executor

import (
	"os"
	"os/exec"
	"syscall"
)

// dieLikeTheChild makes the fake docker CLI die the way the real one
// does: from the same signal that ended the container-side command.
//
// Without this the helper returns exitErr.ExitCode(), which is -1 for a
// signaled child; os.Exit(-1) surfaces as 255, and the caller can no
// longer tell "the CLI was killed" from "the CLI failed".
func dieLikeTheChild(err *exec.ExitError) {
	status, ok := err.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() {
		return
	}
	_ = syscall.Kill(os.Getpid(), status.Signal())
}
