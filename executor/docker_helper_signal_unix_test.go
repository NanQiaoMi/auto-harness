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

// signalExitCode reports the code a real docker CLI exits with when the
// container-side command was ended by a signal: 128 plus the signal.
func signalExitCode(err *exec.ExitError) (int, bool) {
	status, ok := err.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() {
		return 0, false
	}
	return 128 + int(status.Signal()), true
}
