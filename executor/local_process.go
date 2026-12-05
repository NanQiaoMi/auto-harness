package executor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// localProcess is a background command on the host. It keeps the
// process group so Stop also ends the children a build or a dev server
// started.
type localProcess struct {
	cmd   *exec.Cmd
	group *procGroup
	done  chan struct{}
	// exitCode and waitErr are written before done is closed.
	exitCode int
	waitErr  error
}

// StartProcess implements ProcessStarter.
func (l *Local) StartProcess(ctx context.Context, req Command, output io.Writer) (Process, error) {
	if err := l.check(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.Command) == "" {
		return nil, fmt.Errorf("executor: empty command")
	}
	if output == nil {
		output = io.Discard
	}
	// Not CommandContext: the process is meant to outlive the tool call
	// that started it. Stop is what ends it.
	shell, err := localShell()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(shell.Path, shell.Command(req.Command)...)
	dir := req.Workdir
	if dir == "" {
		dir = l.root
	} else if !filepath.IsAbs(dir) && l.root != "" {
		dir = filepath.Join(l.root, dir)
	}
	if dir != "" {
		cmd.Dir = dir
	}
	if len(req.Env) > 0 {
		cmd.Env = append(os.Environ(), req.Env...)
	}
	cmd.Stdout = output
	cmd.Stderr = output
	group := newProcGroup(cmd)
	if err := group.start(); err != nil {
		return nil, fmt.Errorf("executor: start background process: %w", err)
	}
	p := &localProcess{cmd: cmd, group: group, done: make(chan struct{}), exitCode: -1}
	go p.wait()
	return p, nil
}

func (p *localProcess) wait() {
	err := p.cmd.Wait()
	p.group.release()
	switch {
	case p.group.killedByUs():
		p.exitCode = -1
	case err == nil:
		p.exitCode = 0
	default:
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			p.exitCode = exitErr.ExitCode()
		} else {
			p.waitErr = err
		}
	}
	close(p.done)
}

// PID implements Process.
func (p *localProcess) PID() int {
	if p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

// Wait implements Process.
func (p *localProcess) Wait() (int, error) {
	<-p.done
	return p.exitCode, p.waitErr
}

// Stop implements Process. It asks the whole group to terminate, then
// kills it when ctx ends.
func (p *localProcess) Stop(ctx context.Context) error {
	select {
	case <-p.done:
		return nil
	default:
	}
	_ = p.group.signal(true)
	select {
	case <-p.done:
		return nil
	case <-ctx.Done():
	}
	_ = p.group.signal(false)
	select {
	case <-p.done:
		return nil
	case <-time.After(2 * time.Second):
		return fmt.Errorf("executor: background process %d did not stop", p.PID())
	}
}
