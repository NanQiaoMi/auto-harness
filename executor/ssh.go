package executor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Remote process cleanup and multiplexing timeouts.
const (
	// remoteCleanupTimeout bounds the second connection that ends a
	// cancelled command's remote process group. It is deliberately short:
	// the run is already being abandoned.
	remoteCleanupTimeout = 10 * time.Second
	// controlExitTimeout bounds the best-effort "ssh -O exit" in Close.
	controlExitTimeout = 5 * time.Second
	// sshControlSocket is the socket file name inside the per-executor
	// multiplexing directory.
	sshControlSocket = "cm"
	// sshRunDirSuffix names the per-workspace directory that holds the
	// remote pid files. It sits next to the workspace instead of inside
	// it, so the rsync push does not delete it and the pull does not copy
	// stale pid files onto the host.
	sshRunDirSuffix = ".ah-run"
	// maxControlSocketPath keeps the control socket under the smallest
	// common sun_path limit: 104 bytes on macOS and 108 on Linux. The
	// directory name adds a few bytes, so a hard limit of 100 for the full
	// socket path leaves room for the file name and a trailing NUL. It is
	// declared here rather than in the unix file so tests can assert the
	// bound on every platform.
	maxControlSocketPath = 100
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
//
// Every invocation shares one OpenSSH master connection by default, so the
// first command pays for the handshake and the rest reuse it. Command
// cancellations are handled on both ends: the local client is killed, and the
// remote command's process group is ended through a pid file the job itself
// wrote, because killing the client leaves a detached remote process running.
type SSH struct {
	cfg        Config
	hostRoot   string
	remoteRoot string
	runDir     string
	instance   string
	nextRunID  atomic.Uint64
	mu         sync.Mutex
	opened     bool
	closed     bool

	// ctrlMu guards the lazily created multiplexing socket. It is a
	// separate lock because sshOptions runs while mu is held by open.
	ctrlMu   sync.Mutex
	ctrlDir  string
	ctrlPath string
	ctrlDone bool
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
	// An explicit request that the platform cannot honor is an error, not
	// a silent downgrade: a caller that asks for multiplexing wants the
	// reuse and deserves to know it is unavailable. The default (nil)
	// simply turns off where it cannot work.
	if cfg.SSHMultiplex != nil && *cfg.SSHMultiplex && !sshMultiplexSupported() {
		return nil, fmt.Errorf("executor: ssh multiplexing is not supported on this platform; set Config.SSHMultiplex to false")
	}
	if _, err := exec.LookPath(cfg.SSH); err != nil {
		return nil, fmt.Errorf("executor: ssh CLI %q not found: %w", cfg.SSH, err)
	}
	if _, err := exec.LookPath(cfg.Rsync); err != nil {
		return nil, fmt.Errorf("executor: rsync CLI %q not found: %w", cfg.Rsync, err)
	}
	remote = path.Clean(remote)
	return &SSH{
		cfg:        cfg,
		hostRoot:   root,
		remoteRoot: remote,
		runDir:     remote + sshRunDirSuffix,
		instance:   randomHex(6),
	}, nil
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
	return s.execRemote(ctx, nil, script, true)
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
	return s.execRemote(ctx, nil, script, true)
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
	res, err := s.execRemote(ctx, nil, "cat "+shellQuote(remote), false)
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
	res, err := s.execRemote(ctx, bytes.NewReader(data), script, false)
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
	res, err := s.execRemote(ctx, nil, script, false)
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

// Close copies the remote workspace back, closes the multiplexing socket and
// forgets the executor.
//
// The pull runs in the same direction as the push: what the model changed on
// the far side lands in the host workspace at the end of the run. Local edits
// made during the run can be overwritten by it, which is why the workspace
// checkpoints exist; a run that never wrote anything pulls back what it
// pushed.
//
// Close must not race with an in-flight Run: the socket it removes is the one
// the run would connect through.
func (s *SSH) Close() error {
	s.mu.Lock()
	closed, opened := s.closed, s.opened
	s.closed = true
	s.mu.Unlock()
	if closed {
		return nil
	}
	var pullErr error
	if opened && s.cfg.PullBack() {
		pullErr = s.sync(context.Background(), false)
	}
	s.closeControl()
	return pullErr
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
	init, err := s.execRemote(ctx, nil, "mkdir -p "+shellQuote(s.remoteRoot)+" "+shellQuote(s.runDir), false)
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
// the harness. The pid directory is a sibling of the workspace, so neither
// direction touches it.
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
// options the direct calls use — including the multiplexing socket, so the
// copy rides the master connection instead of opening its own.
func (s *SSH) rsyncShell() string {
	parts := []string{s.cfg.SSH}
	parts = append(parts, s.sshOptions()...)
	for index, part := range parts {
		if strings.ContainsAny(part, " \t\"'") {
			// rsync splits -e with its own shell-like parser.
			parts[index] = "'" + strings.ReplaceAll(part, "'", `'\''`) + "'"
		}
	}
	return strings.Join(parts, " ")
}

// execRemote runs one script on the far side.
//
// tracked=true wraps the script so the remote job reports its own pid; that
// is the only reliable way to end the job after the local client is killed,
// because the multiplexing master keeps the ssh connection (and therefore the
// remote login session) alive.
func (s *SSH) execRemote(ctx context.Context, stdin io.Reader, script string, tracked bool) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	pidFile := ""
	if tracked {
		pidFile = s.nextPIDFile()
		script = s.trackedScript(script, pidFile)
	}
	args := append(s.sshOptions(), s.cfg.SSHHost, script)
	cmd := exec.Command(s.cfg.SSH, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if stdin != nil {
		cmd.Stdin = stdin
	}
	cmd.WaitDelay = waitDelay
	if err := cmd.Start(); err != nil {
		return Result{}, fmt.Errorf("executor: ssh: %w", err)
	}
	done := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		// Kill the local client first; the remote job runs in its own
		// session and outlives it, so it needs its own kill. Waiting for
		// Wait afterwards drains the pipes under WaitDelay.
		_ = cmd.Process.Kill()
		if pidFile != "" {
			s.killRemote(pidFile)
		}
		<-done
		return Result{Output: out.String()}, ctx.Err()
	}
	res := Result{Output: out.String()}
	if err := ctx.Err(); err != nil {
		// The context ended at the same moment the command did; report
		// the cancellation the same way the select branch does.
		return res, err
	}
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
			return res, nil
		}
		return res, fmt.Errorf("executor: ssh: %w", waitErr)
	}
	return res, nil
}

// nextPIDFile names one tracked run. The instance suffix keeps concurrent
// executors that share a workspace apart, and the counter keeps concurrent
// commands inside one executor apart.
func (s *SSH) nextPIDFile() string {
	return path.Join(s.runDir, fmt.Sprintf("run-%s-%d.pid", s.instance, s.nextRunID.Add(1)))
}

// trackedScript wraps a command so its process group can be ended later.
//
// The wrapper starts the command in a new session (setsid) and the command's
// shell writes its own pid into the run file before exec'ing the work. Under
// setsid that pid is the session and process-group id, so "kill -TERM -<pid>"
// reaches the command and everything it forked without fuzzy pkill matching.
// setsid execs in place for an ordinary background child (it is not a process
// group leader), so $! is that pid; if some implementation forks, the pid file
// still names the real session leader.
//
// Hosts without setsid (macOS has no such binary) fall back to a plain
// background child and record "nogroup": the pid file then only promises the
// direct child can be killed. The remote login session still ends with the
// connection, which covers most leftovers.
func (s *SSH) trackedScript(script, pidFile string) string {
	quotedPID := shellQuote(pidFile)
	groupInit := "printf '%s\n' \"$$\" > " + quotedPID + "; " + script
	plainInit := "printf '%s nogroup\n' \"$$\" > " + quotedPID + "; " + script
	return "if command -v setsid >/dev/null 2>&1; then " +
		"setsid /bin/sh -c " + shellQuote(groupInit) + " & " +
		"else " +
		"/bin/sh -c " + shellQuote(plainInit) + " & " +
		"fi; " +
		"child=$!; " +
		"wait \"$child\"; " +
		"status=$?; " +
		"rm -f " + quotedPID + "; " +
		"exit \"$status\""
}

// killRemote ends the process group of a cancelled run.
//
// It runs on its own bounded context: the caller's context is already
// cancelled, and the cleanup must not be cancelled with it. Failures are
// ignored — there is nobody left to report to, and the local kill already
// happened.
func (s *SSH) killRemote(pidFile string) {
	ctx, cancel := context.WithTimeout(context.Background(), remoteCleanupTimeout)
	defer cancel()
	_, _ = s.execRemote(ctx, nil, remoteKillScript(pidFile), false)
}

// remoteKillScript is the far-side cleanup command.
//
// It waits briefly for the pid file in case the cancellation raced the job's
// start, validates that the file holds a number, then signals the process
// group (or the bare pid when the job could not create one) and escalates to
// SIGKILL after a one second grace period. The pid file is removed either
// way. No pattern matching: the pid came from the job itself.
func remoteKillScript(pidFile string) string {
	quoted := shellQuote(pidFile)
	return "p=" + quoted + "; " +
		"i=0; " +
		"while [ ! -s \"$p\" ]; do i=$((i+1)); [ \"$i\" -gt 5 ] && break; sleep 0.1 2>/dev/null || sleep 1; done; " +
		"line=$(cat \"$p\" 2>/dev/null); " +
		"set -- $line; " +
		"pgid=$1; mode=$2; " +
		"case \"$pgid\" in ''|*[!0-9]*) rm -f \"$p\"; exit 0;; esac; " +
		"if [ \"$mode\" = nogroup ]; then " +
		"kill -TERM \"$pgid\" 2>/dev/null; " +
		"sleep 1 2>/dev/null; " +
		"kill -KILL \"$pgid\" 2>/dev/null; " +
		"else " +
		"kill -TERM -\"$pgid\" 2>/dev/null || kill -TERM \"$pgid\" 2>/dev/null; " +
		"sleep 1 2>/dev/null; " +
		"kill -KILL -\"$pgid\" 2>/dev/null || kill -KILL \"$pgid\" 2>/dev/null; " +
		"fi; " +
		"rm -f \"$p\"; " +
		"exit 0"
}

// sshOptions is the non-interactive option set.
//
// BatchMode makes a missing key a fast failure instead of a password prompt
// that would hang the run; accept-new keeps the first connection working while
// refusing a changed host key. Multiplexing adds the control options when the
// platform and the configuration allow it.
func (s *SSH) sshOptions() []string {
	options := []string{"-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=accept-new"}
	if socket := s.controlPath(); socket != "" {
		options = append(options,
			"-o", "ControlMaster=auto",
			"-o", "ControlPath="+socket,
			"-o", "ControlPersist="+DefaultSSHControlPersist)
	}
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

// controlPath lazily creates the multiplexing socket path.
//
// The directory is not created until the first ssh invocation, so an executor
// that is built and never used leaves nothing behind. A failure to create it
// downgrades this executor to a fresh connection per call instead of failing
// every command: multiplexing is an optimization, not a requirement.
func (s *SSH) controlPath() string {
	s.ctrlMu.Lock()
	defer s.ctrlMu.Unlock()
	if s.ctrlDone {
		return s.ctrlPath
	}
	s.ctrlDone = true
	if !s.multiplexEnabled() {
		return ""
	}
	dir, err := newSSHControlDir()
	if err != nil {
		return ""
	}
	s.ctrlDir = dir
	s.ctrlPath = filepath.Join(dir, sshControlSocket)
	return s.ctrlPath
}

// multiplexEnabled reports whether multiplexing is both wanted and possible.
// A caller who already set ControlMaster, ControlPath or ControlPersist in
// SSHOptions keeps control of the transport; adding a second, conflicting set
// of options would make it ambiguous which one wins.
func (s *SSH) multiplexEnabled() bool {
	return s.cfg.Multiplex() && sshMultiplexSupported() && !s.userControlsMultiplexing()
}

// userControlsMultiplexing reports whether SSHOptions already configures the
// multiplexing options.
func (s *SSH) userControlsMultiplexing() bool {
	for _, extra := range s.cfg.SSHOptions {
		key := extra
		if index := strings.IndexByte(key, '='); index >= 0 {
			key = key[:index]
		}
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "controlmaster", "controlpath", "controlpersist":
			return true
		}
	}
	return false
}

// closeControl ends the master and removes the socket directory. It is
// idempotent: Close is allowed to run more than once.
func (s *SSH) closeControl() {
	s.ctrlMu.Lock()
	dir, socket := s.ctrlDir, s.ctrlPath
	s.ctrlDir, s.ctrlPath = "", ""
	s.ctrlDone = true
	s.ctrlMu.Unlock()
	if socket == "" {
		return
	}
	s.exitMaster(socket)
	if dir != "" {
		_ = os.RemoveAll(dir)
	}
}

// exitMaster asks the master to exit so no background ssh process outlives
// the executor. It uses the socket path directly rather than sshOptions,
// which would otherwise create a new control directory.
func (s *SSH) exitMaster(socket string) {
	ctx, cancel := context.WithTimeout(context.Background(), controlExitTimeout)
	defer cancel()
	args := []string{"-o", "BatchMode=yes", "-o", "ControlPath=" + socket, "-O", "exit", s.cfg.SSHHost}
	cmd := exec.CommandContext(ctx, s.cfg.SSH, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	cmd.WaitDelay = waitDelay
	_ = cmd.Run()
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
