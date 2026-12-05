//go:build !unix && !windows

package executor

import (
	"errors"
	"os"
)

// killReportsExitCode is false where the platform's own exit code is
// passed through unchanged.
const killReportsExitCode = false

// prepare is a no-op on platforms without process groups or jobs.
func (g *procGroup) prepare() {}

// attach is a no-op on platforms without process groups or jobs.
func (g *procGroup) attach() {}

// release is a no-op on platforms without process groups or jobs.
func (g *procGroup) release() {}

// signal kills the direct child; there is no group to signal.
func (g *procGroup) signal(graceful bool) error {
	if g.cmd == nil || g.cmd.Process == nil {
		return nil
	}
	err := g.cmd.Process.Kill()
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}
