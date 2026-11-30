//go:build unix

package executor

import (
	"errors"
	"os/exec"
	"syscall"
)

// setProcessGroup starts the command in its own process group. A
// background process uses it without a Cancel, because it is meant to
// outlive its start context.
func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// configureProcessGroup starts the command in its own process group and
// kills the whole group when the context ends. Killing only the direct
// child would leave a build's compiler processes running after a
// timeout.
func configureProcessGroup(cmd *exec.Cmd) {
	setProcessGroup(cmd)
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return err
	}
}

// signalGroup sends SIGTERM (graceful) or SIGKILL to the command's
// process group. A group that is already gone is not an error: the
// caller is stopping a process that may have exited on its own.
func signalGroup(cmd *exec.Cmd, graceful bool) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	sig := syscall.SIGKILL
	if graceful {
		sig = syscall.SIGTERM
	}
	err := syscall.Kill(-cmd.Process.Pid, sig)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}
