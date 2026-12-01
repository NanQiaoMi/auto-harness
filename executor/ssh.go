package executor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// BackendSSH runs commands and file operations on a remote machine over the
// user's own ssh binary.
//
// The model of operation is "sync, then work, then sync back": the workspace
// is copied to a private directory on the remote host when the executor is
// first used, every command runs there, and Close copies the result back.
// That keeps the tools' paths absolute and stable (they see the remote
// directory) without mounting anything or requiring a daemon on the far side
// — the only requirements are ssh and rsync.
type SSH struct {
	cfg        Config
	hostRoot   string
	remoteRoot string
	mu         sync.Mutex
	opened     bool
	closed     bool
}

// newSSH validates the configuration without touching the network, so a bad
// host fails at assembly time rather than on the first command.
func newSSH(cfg Config, hostRoot string) (*SSH, error) {
	root, err := checkHostDir(hostRoot)
	if err != nil {
		return nil, err
	}
	host := strings.TrimSpace(cfg.SSHHost)
	if host == "" {
		return nil, fmt.Errorf("executor: backend ssh requires ssh_host")
	}
	if strings.HasPrefix(host, "-") {
		return nil, fmt.Errorf("executor: ssh_host %q must not start with '-'", host)
	}
	remote := strings.TrimSpace(cfg.RemoteRoot)
	if remote == "" {
		remote = DefaultSSHRemoteRoot + randomHex(6)
	}
	if !path.IsAbs(remote) {
		return nil, fmt.Errorf("executor: remote_root %q must be an absolute POSIX path", remote)
	}
	if strings.Contains(remote, "..") {
		return nil, fmt.Errorf("executor: remote_root %q must not contain '..'", remote)
	}
	if _, err := exec.LookPath(cfg.SSH); err != nil {
		return nil, fmt.Errorf("executor: ssh CLI %q not found: %w", cfg.SSH, err)
	}
	if _, err := exec.LookPath(cfg.Rsync); err != nil {
		return nil, fmt.Errorf("executor: rsync CLI %q not found: %w", cfg.Rsync, err)
	}
	return &SSH{cfg: cfg, hostRoot: root, remoteRoot: path.Clean(remote)}, nil
}

// Name implements Executor.
func (s *SSH) Name() string { return BackendSSH }

// Workspace implements Executor: the remote directory the tools see.
func (s *SSH) Workspace() string { return s.remoteRoot }

// RemoteHost is the destination the executor talks to, without credentials.
func (s *SSH) RemoteHost() string { return s.cfg.SSHHost }

// Run implements Executor. The command runs under /bin/sh on the remote host
// with the workspace as its working directory.
func (s *SSH) Run(ctx context.Context, req Command) (Result, error) {
	if strings.TrimSpace(req.Command) == "" {
		return Result{}, fmt.Errorf("executor: empty command")
	}
	workdir, err := s.remotePath(req.Workdir)
	if err != nil {
		return Result{}, err
	}
	if err := s.open(ctx); err != nil {
		return Result{}, err
	}
	script := "cd " + shellQuote(workdir) + " && exec /bin/sh -c " + shellQuote(req.Command)
	return s.execRemote(ctx, nil, script)
}

// RunArgv implements ArgvRunner: the program and its arguments are quoted
// one by one, so an argument is never re-parsed by the remote shell.
func (s *SSH) RunArgv(ctx context.Context, argv []string, workdir string) (Result, error) {
	if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return Result{}, fmt.Errorf("executor: empty argv")
	}
	dir, err := s.remotePath(workdir)
	if err != nil {
		return Result{}, err
	}
	if err := s.open(ctx); err != nil {
		return Result{}, err
	}
	quoted := make([]string, 0, len(argv))
	for _, item := range argv {
		quoted = append(quoted, shellQuote(item))
	}
	script := "cd " + shellQuote(dir) + " && exec " + strings.Join(quoted, " ")
	return s.execRemote(ctx, nil, script)
}

// ReadFile implements Executor.
func (s *SSH) ReadFile(ctx context.Context, target string) ([]byte, error) {
	remote, err := s.remotePath(target)
	if err != nil {
		return nil, err
	}
	if err := s.open(ctx); err != nil {
		return nil, err
	}
	res, err := s.execRemote(ctx, nil, "cat "+shellQuote(remote))
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("executor: read %s: %s", remote, outputError(res.Output))
	}
	return []byte(res.Output), nil
}

// WriteFile implements Executor.
func (s *SSH) WriteFile(ctx context.Context, target string, data []byte, mode fs.FileMode) error {
	remote, err := s.remotePath(target)
	if err != nil {
		return err
	}
	if err := s.open(ctx); err != nil {
		return err
	}
	script := "mkdir -p " + shellQuote(path.Dir(remote)) +
		" && cat > " + shellQuote(remote) +
		" && chmod " + strconv.FormatUint(uint64(mode.Perm()), 8) + " " + shellQuote(remote)
	res, err := s.execRemote(ctx, bytes.NewReader(data), script)
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("executor: write %s: %s", remote, outputError(res.Output))
	}
	return nil
}

// Stat implements Executor.
func (s *SSH) Stat(ctx context.Context, target string) (FileInfo, error) {
	remote, err := s.remotePath(target)
	if err != nil {
		return FileInfo{}, err
	}
	if err := s.open(ctx); err != nil {
		return FileInfo{}, err
	}
	// One round trip answers "does it exist, is it a directory, how big".
	script := "if [ -d " + shellQuote(remote) + " ]; then echo dir; else wc -c < " +
		shellQuote(remote) + " || exit 3; fi"
	res, err := s.execRemote(ctx, nil, script)
	if err != nil {
		return FileInfo{}, err
	}
	if res.ExitCode != 0 {
		return FileInfo{}, fmt.Errorf("executor: stat %s: %s", remote, outputError(res.Output))
	}
	trimmed := strings.TrimSpace(res.Output)
	if trimmed == "dir" {
		return FileInfo{Path: remote}, nil
	}
	size, convErr := strconv.ParseInt(trimmed, 10, 64)
	if convErr != nil {
		return FileInfo{}, fmt.Errorf("executor: stat %s: %q is not a size", remote, trimmed)
	}
	return FileInfo{Path: remote, Size: size}, nil
}

// Close copies the remote workspace back and forgets the executor.
//
// The pull runs in the same direction as the push: what the model changed on
// the far side lands in the host workspace at the end of the run. Local edits
// made during the run can be overwritten by it, which is why the workspace
// checkpoints exist; a run that never wrote anything pulls back what it
// pushed.
func (s *SSH) Close() error {
	s.mu.Lock()
	closed, opened := s.closed, s.opened
	s.closed = true
	s.mu.Unlock()
	if closed {
		return nil
	}
	if !opened || !s.cfg.PullBack() {
		return nil
	}
	ctx := context.Background()
	if err := s.sync(ctx, false); err != nil {
		return err
	}
	return nil
}

// open pushes the workspace to the remote host once.
func (s *SSH) open(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	if s.opened {
		return nil
	}
	init, err := s.execRemote(ctx, nil, "mkdir -p "+shellQuote(s.remoteRoot))
	if err != nil {
		return err
	}
	if init.ExitCode != 0 {
		return fmt.Errorf("executor: prepare %s: %s", s.remoteRoot, outputError(init.Output))
	}
	if err := s.sync(ctx, true); err != nil {
		return err
	}
	s.opened = true
	return nil
}

// sync copies the workspace one way with rsync.
//
// The push deletes files the host no longer has, so the remote tree mirrors
// the project instead of accumulating stale files; .git is excluded because
// the repository state (refs, index, hooks) belongs to the machine that runs
// the harness.
func (s *SSH) sync(ctx context.Context, push bool) error {
	source := s.hostRoot + string(filepath.Separator)
	destination := s.cfg.SSHHost + ":" + s.remoteRoot + "/"
	if !push {
		source, destination = destination, s.hostRoot+string(filepath.Separator)
	}
	args := []string{"-a", "--exclude", ".git/"}
	if push {
		args = append(args, "--delete")
	}
	args = append(args, "-e", s.rsyncShell(), source, destination)
	cmd := exec.CommandContext(ctx, s.cfg.Rsync, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	cmd.WaitDelay = waitDelay
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("executor: rsync: %v: %s", err, outputError(out.String()))
	}
	return nil
}

// rsyncShell is the ssh command rsync uses for the transport, with the same
// options the direct calls use.
func (s *SSH) rsyncShell() string {
	parts := []string{s.cfg.SSH}
	parts = append(parts, s.sshOptions()...)
	return strings.Join(parts, " ")
}

// execRemote runs one script on the far side.
func (s *SSH) execRemote(ctx context.Context, stdin io.Reader, script string) (Result, error) {
	args := append(s.sshOptions(), s.cfg.SSHHost, script)
	cmd := exec.CommandContext(ctx, s.cfg.SSH, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if stdin != nil {
		cmd.Stdin = stdin
	}
	cmd.WaitDelay = waitDelay
	err := cmd.Run()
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
		return res, fmt.Errorf("executor: ssh: %w", err)
	}
	return res, nil
}

// sshOptions is the non-interactive option set.
//
// BatchMode makes a missing key a fast failure instead of a password prompt
// that would hang the run; accept-new keeps the first connection working while
// refusing a changed host key.
func (s *SSH) sshOptions() []string {
	options := []string{"-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=accept-new"}
	if s.cfg.SSHPort != "" {
		options = append(options, "-p", s.cfg.SSHPort)
	}
	if s.cfg.SSHIdentity != "" {
		options = append(options, "-i", s.cfg.SSHIdentity)
	}
	if s.cfg.SSHConnectTimeout > 0 {
		options = append(options, "-o", fmt.Sprintf("ConnectTimeout=%d", s.cfg.SSHConnectTimeout))
	}
	for _, extra := range s.cfg.SSHOptions {
		options = append(options, "-o", extra)
	}
	return options
}

// remotePath maps a tool path into the remote workspace.
//
// The mapping is lexical on purpose: the remote root is not a local path, so
// symlink resolution cannot answer the question. A relative path resolves
// inside the root; an absolute one must already be inside it.
func (s *SSH) remotePath(value string) (string, error) {
	if strings.TrimSpace(value) == "" {
		return s.remoteRoot, nil
	}
	if strings.ContainsRune(value, '\x00') {
		return "", fmt.Errorf("executor: invalid path")
	}
	cleaned := path.Clean(strings.ReplaceAll(value, "\\", "/"))
	if !path.IsAbs(cleaned) {
		cleaned = path.Join(s.remoteRoot, cleaned)
	}
	if cleaned != s.remoteRoot && !strings.HasPrefix(cleaned, s.remoteRoot+"/") {
		return "", fmt.Errorf("executor: path %q is outside the workspace %s", value, s.remoteRoot)
	}
	return cleaned, nil
}

// shellQuote renders one POSIX shell word.
func shellQuote(value string) string {
	if value == "" {
		return "''"
	}
	safe := true
	for _, char := range value {
		switch {
		case char >= 'a' && char <= 'z', char >= 'A' && char <= 'Z',
			char >= '0' && char <= '9', strings.ContainsRune("@%_+=:,./-", char):
		default:
			safe = false
		}
	}
	if safe {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}
