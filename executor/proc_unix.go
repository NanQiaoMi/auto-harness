//go:build unix

package executor

import (
	"errors"
	"syscall"
)

// killReportsExitCode is false on Unix: a process ended by a signal
// already reports exit code -1.
const killReportsExitCode = false

// prepare starts the command in its own process group.
func (g *procGroup) prepare() {
	g.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// attach has nothing to do on Unix: Setpgid made the group at start.
func (g *procGroup) attach() {}

// release has nothing to hold on Unix.
func (g *procGroup) release() {}

// signal sends SIGTERM (graceful) or SIGKILL to the process group. A
// group that is already gone is not an error: the caller is stopping a
// process that may have exited on its own.
func (g *procGroup) signal(graceful bool) error {
	if g.cmd == nil || g.cmd.Process == nil {
		return nil
	}
	sig := syscall.SIGKILL
	if graceful {
		sig = syscall.SIGTERM
	}
	g.mu.Lock()
	g.killed = true
	g.mu.Unlock()
	err := syscall.Kill(-g.cmd.Process.Pid, sig)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}
