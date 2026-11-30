package executor

import (
	"context"
	"io"
)

// Process is a command running in the background.
//
// It outlives the call that started it: cancelling the start context
// once StartProcess has returned does not stop it. Stop is how a caller
// ends it, and the process tool's manager stops everything it started
// when the run ends.
type Process interface {
	// PID is the backend's process id for diagnostics: the host pid for
	// a local executor, and zero when the backend has no host process.
	PID() int
	// Wait blocks until the process exits and returns its exit code.
	// The code is -1 when the process was killed by a signal or the
	// backend could not report one.
	Wait() (int, error)
	// Stop terminates the process and everything it started. It is
	// idempotent and safe to call after the process exited. ctx bounds
	// the graceful phase; the process is killed when ctx ends.
	Stop(ctx context.Context) error
}

// ProcessStarter is the optional Executor capability for background
// processes. Executors that can keep a command running implement it; the
// process tool reports a clear error for a backend that does not, so a
// future SSH backend can ship before it supports background work.
type ProcessStarter interface {
	// StartProcess starts req and streams its merged stdout and stderr
	// to output. It returns as soon as the process is running. The
	// command is not tied to ctx after that point: Stop and the owning
	// manager end it.
	StartProcess(ctx context.Context, req Command, output io.Writer) (Process, error)
}
