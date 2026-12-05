package executor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Local runs commands and file operations on the host. It is the
// historical behavior behind the tool layer.
type Local struct {
	root   string
	mu     sync.Mutex
	closed bool
}

// NewLocal returns a local executor rooted at root. An empty root keeps
// the harness's historical unconfined behavior: relative paths resolve
// from the process's working directory.
func NewLocal(root string) *Local {
	return &Local{root: root}
}

// Name implements Executor.
func (l *Local) Name() string { return BackendLocal }

// Workspace implements Executor.
func (l *Local) Workspace() string {
	if l == nil || l.root == "" {
		return ""
	}
	return absRoot(l.root)
}

// Run implements Executor. Commands run through /bin/bash, matching the
// bash tool's historical semantics. The child is placed in its own
// process group so a cancelled or timed-out call also stops the
// grandchildren a build or test command started.
func (l *Local) Run(ctx context.Context, req Command) (Result, error) {
	if err := l.check(); err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(req.Command) == "" {
		return Result{}, fmt.Errorf("executor: empty command")
	}
	shell, err := localShell()
	if err != nil {
		return Result{}, err
	}
	cmd := exec.CommandContext(ctx, shell.Path, shell.Command(req.Command)...)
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
	cmd.WaitDelay = waitDelay
	group := newProcGroup(cmd)
	group.cancelOnContext()
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out

	err = group.run()
	res := Result{Output: out.String()}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return res, ctxErr
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
			return res, nil
		}
		return res, fmt.Errorf("executor: run command: %w", err)
	}
	return res, nil
}

// RunArgv implements ArgvRunner. The program is started directly, so an
// argument is never parsed as shell syntax.
func (l *Local) RunArgv(ctx context.Context, argv []string, workdir string) (Result, error) {
	if err := l.check(); err != nil {
		return Result{}, err
	}
	if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return Result{}, fmt.Errorf("executor: empty argv")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	dir := workdir
	if dir == "" {
		dir = l.root
	} else if !filepath.IsAbs(dir) && l.root != "" {
		dir = filepath.Join(l.root, dir)
	}
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.WaitDelay = waitDelay
	group := newProcGroup(cmd)
	group.cancelOnContext()
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out

	err := group.run()
	res := Result{Output: out.String()}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return res, ctxErr
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
			return res, nil
		}
		return res, fmt.Errorf("executor: run %s: %w", argv[0], err)
	}
	return res, nil
}

// ReadFile implements Executor.
func (l *Local) ReadFile(ctx context.Context, path string) ([]byte, error) {
	if err := l.check(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

// WriteFile implements Executor. Parent directories are created.
func (l *Local) WriteFile(ctx context.Context, path string, data []byte, mode fs.FileMode) error {
	if err := l.check(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if mode == 0 {
		mode = 0o644
	}
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	// Write a sibling file and rename it into place: a cancelled or
	// failed write leaves the old content intact, not a truncated file.
	tmp, err := os.CreateTemp(dir, ".ah-write-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		// Windows cannot replace an existing file with a rename.
		os.Remove(path)
		return os.Rename(tmpName, path)
	}
	return nil
}

// Stat implements Executor.
func (l *Local) Stat(ctx context.Context, path string) (FileInfo, error) {
	if err := l.check(); err != nil {
		return FileInfo{}, err
	}
	if err := ctx.Err(); err != nil {
		return FileInfo{}, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return FileInfo{}, err
	}
	return FileInfo{
		Path:    path,
		Size:    info.Size(),
		Mode:    info.Mode(),
		ModTime: info.ModTime(),
		IsDir:   info.IsDir(),
	}, nil
}

// Close implements Executor. Nothing is held for a local executor.
func (l *Local) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	l.closed = true
	l.mu.Unlock()
	return nil
}

func (l *Local) check() error {
	if l == nil {
		return fmt.Errorf("executor: nil local executor")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return ErrClosed
	}
	return nil
}

// waitDelay bounds how long a killed command's output pipes may stay
// open when a grandchild inherited them.
const waitDelay = 2 * time.Second

// RunArgv is part of the optional ArgvRunner capability.
var _ ArgvRunner = (*Local)(nil)
