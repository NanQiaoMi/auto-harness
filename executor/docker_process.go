package executor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// dockerProcess is a background command in the container. The docker
// exec CLI process stays alive in the harness for as long as the
// command runs: that is what keeps the output stream open. Stopping
// needs both halves — the marker scan ends the container-side process,
// and killing the CLI releases the session.
type dockerProcess struct {
	docker *Docker
	cmd    *exec.Cmd
	group  *procGroup
	id     string
	marker string
	done   chan struct{}
	// exitCode and waitErr are written before done is closed.
	exitCode int
	waitErr  error

	stopOnce sync.Once
	stopErr  error
	// stopping is set as soon as Stop begins. Stop ends the container
	// side first, and the docker CLI then often exits on its own with
	// the code the container process died with (143 after a TERM)
	// before the CLI's process group is signalled. That exit is still
	// the result of Stop, so it reports -1 like any stopped process.
	stopping atomic.Bool
}

// StartProcess implements ProcessStarter.
func (d *Docker) StartProcess(ctx context.Context, req Command, output io.Writer) (Process, error) {
	if strings.TrimSpace(req.Command) == "" {
		return nil, fmt.Errorf("executor: empty command")
	}
	if output == nil {
		output = io.Discard
	}
	id, err := d.containerID(ctx)
	if err != nil {
		return nil, err
	}
	workdir, err := d.containerPath(req.Workdir)
	if err != nil {
		return nil, err
	}
	marker := "ah-" + randomHex(8)
	args := []string{"exec", "-w", workdir, "-e", "AH_RUN_ID=" + marker}
	for _, env := range req.Env {
		if strings.TrimSpace(env) == "" {
			continue
		}
		args = append(args, "-e", env)
	}
	args = append(args, id, "/bin/sh", "-c", req.Command)

	// Not CommandContext: the process outlives the tool call. Stop ends
	// it through the marker scan and the CLI's process group.
	cmd := exec.Command(d.cfg.Docker, args...)
	cmd.Stdout = output
	cmd.Stderr = output
	group := newProcGroup(cmd)
	if err := group.start(); err != nil {
		return nil, fmt.Errorf("executor: start docker background process: %w", err)
	}
	p := &dockerProcess{
		docker:   d,
		cmd:      cmd,
		group:    group,
		id:       id,
		marker:   marker,
		done:     make(chan struct{}),
		exitCode: -1,
	}
	go p.wait()
	return p, nil
}

func (p *dockerProcess) wait() {
	err := p.cmd.Wait()
	p.group.release()
	switch {
	case p.stopping.Load() || p.group.killedByUs():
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

// PID implements Process. The command runs inside the container, so
// there is no meaningful host pid to report.
func (p *dockerProcess) PID() int { return 0 }

// Wait implements Process.
func (p *dockerProcess) Wait() (int, error) {
	<-p.done
	return p.exitCode, p.waitErr
}

// Stop implements Process. The container side is ended first so the
// session's output is not cut off before the process is gone; the CLI
// is then killed to release the stream.
func (p *dockerProcess) Stop(ctx context.Context) error {
	p.stopOnce.Do(func() {
		select {
		case <-p.done:
			return
		default:
		}
		p.stopping.Store(true)
		p.docker.stopRun(p.id, p.marker)
		_ = p.group.signal(false)
		select {
		case <-p.done:
			return
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
		}
		p.stopErr = fmt.Errorf("executor: background process %s did not stop", p.marker)
	})
	return p.stopErr
}
