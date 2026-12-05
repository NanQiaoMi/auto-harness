package executor

import (
	"os/exec"
	"sync"
)

// procGroup ties a command to the OS construct that lets the harness end
// everything the command started, not just the command itself: a process
// group on Unix, a job object on Windows. Killing only the direct child
// would leave a build's compiler, or the program a cmd.exe /C wrapper
// launched, running after a timeout or a Stop — and on Windows that
// orphan keeps the output pipe and the log file open, so Wait never
// returns and the file cannot be removed.
//
// The lifecycle is newProcGroup before Start, start instead of
// cmd.Start, signal to end the group, and release once cmd.Wait has
// returned.
type procGroup struct {
	cmd *exec.Cmd

	mu sync.Mutex
	// job is the Windows job object handle; zero elsewhere and before
	// start attaches the process.
	job uintptr
	// killed records that signal ended the group, for the platforms
	// whose exit code does not say so on its own (see killedByUs).
	killed bool
}

// newProcGroup prepares cmd to run in its own group. Call it before
// start; it sets cmd.SysProcAttr on Unix.
func newProcGroup(cmd *exec.Cmd) *procGroup {
	g := &procGroup{cmd: cmd}
	g.prepare()
	return g
}

// cancelOnContext makes a CommandContext command kill the whole group
// when its context ends.
func (g *procGroup) cancelOnContext() {
	g.cmd.Cancel = func() error { return g.signal(false) }
}

// start starts the command and puts it in its group.
func (g *procGroup) start() error {
	if err := g.cmd.Start(); err != nil {
		return err
	}
	g.attach()
	return nil
}

// run starts the command in its group, waits for it, and releases the
// group: the grouped equivalent of cmd.Run.
func (g *procGroup) run() error {
	if err := g.start(); err != nil {
		return err
	}
	err := g.cmd.Wait()
	g.release()
	return err
}

// killedByUs reports whether signal ended a process whose exit code
// would otherwise look like an ordinary failure. On Unix a killed
// process already reports -1, so this is only ever true on Windows,
// where TerminateJobObject leaves exit code 1.
func (g *procGroup) killedByUs() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.killed && killReportsExitCode
}
