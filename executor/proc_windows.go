//go:build windows

package executor

import (
	"errors"
	"os"
	"syscall"
)

// killReportsExitCode is true on Windows: TerminateJobObject leaves the
// exit code it is given, which reads as an ordinary failure, so a
// process the harness killed is reported as -1 the way Unix reports a
// signal.
const killReportsExitCode = true

var (
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procCreateJobObjectW         = kernel32.NewProc("CreateJobObjectW")
	procAssignProcessToJobObject = kernel32.NewProc("AssignProcessToJobObject")
	procTerminateJobObject       = kernel32.NewProc("TerminateJobObject")
)

const (
	processSetQuota  = 0x0100
	processTerminate = 0x0001
	// jobKilledExitCode is what every process in a terminated job
	// exits with. Wait still reports -1 through killedByUs.
	jobKilledExitCode = 1
)

// prepare has nothing to set before start on Windows: the job is made
// and the process assigned to it right after start.
func (g *procGroup) prepare() {}

// attach creates a job object and assigns the started process to it.
// Every process it starts from then on joins the same job, so
// TerminateJobObject ends the whole tree.
//
// There is a window between start and assignment in which a child the
// process starts would escape the job. Closing it would need the
// process started suspended, which os/exec cannot do; a shell has not
// started anything within microseconds of its own creation, so the
// window is accepted.
//
// The job is created without JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE: as on
// Unix, a background process is not killed just because the harness
// exits. When the job cannot be made — an old Windows that refuses a
// nested job, say — the group degrades to killing the direct child, the
// previous behaviour.
func (g *procGroup) attach() {
	if g.cmd.Process == nil {
		return
	}
	job, _, _ := procCreateJobObjectW.Call(0, 0)
	if job == 0 {
		return
	}
	proc, err := syscall.OpenProcess(processSetQuota|processTerminate, false, uint32(g.cmd.Process.Pid))
	if err != nil {
		_ = syscall.CloseHandle(syscall.Handle(job))
		return
	}
	ok, _, _ := procAssignProcessToJobObject.Call(job, uintptr(proc))
	_ = syscall.CloseHandle(proc)
	if ok == 0 {
		_ = syscall.CloseHandle(syscall.Handle(job))
		return
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.job = job
	// A context that ended between Start and here already called
	// signal, which could only kill the direct child; end the rest.
	if g.killed {
		terminateJob(job)
	}
}

// release closes the job handle. The job has no kill-on-close limit, so
// this does not touch any process still in it.
func (g *procGroup) release() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.job != 0 {
		_ = syscall.CloseHandle(syscall.Handle(g.job))
		g.job = 0
	}
}

// signal ends the job: every process the command started. Windows has
// no SIGTERM a console child reliably receives, so graceful and forced
// stops are the same immediate termination. Before the process is in a
// job, the direct child is killed.
func (g *procGroup) signal(graceful bool) error {
	if g.cmd == nil || g.cmd.Process == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.killed = true
	if g.job != 0 && terminateJob(g.job) {
		return nil
	}
	err := g.cmd.Process.Kill()
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}

func terminateJob(job uintptr) bool {
	ok, _, _ := procTerminateJobObject.Call(job, jobKilledExitCode)
	return ok != 0
}
