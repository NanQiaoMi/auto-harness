package executor

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Docker runs commands and file operations in a long-lived container.
//
// The container is started on first use and removed by Close. Only the
// workspace is bind mounted, so a command cannot read the host's home
// directory, credentials or other projects. The container has no
// network by default and gets a fresh /tmp; installed packages survive
// for the lifetime of the harness process, which is what makes a
// multi-step build practical.
type Docker struct {
	cfg       Config
	hostRoot  string
	container string // container id, set after start
	name      string // container name, for diagnostics
	mu        sync.Mutex
	closed    bool
}

func newDocker(cfg Config, hostRoot string) (*Docker, error) {
	root, err := checkHostDir(hostRoot)
	if err != nil {
		return nil, err
	}
	cli := cfg.Docker
	if _, err := exec.LookPath(cli); err != nil {
		return nil, fmt.Errorf("executor: docker CLI %q not found: %w", cli, err)
	}
	return &Docker{
		cfg:      cfg,
		hostRoot: root,
		name:     "auto-harness-" + randomHex(6),
	}, nil
}

// Name implements Executor.
func (d *Docker) Name() string { return BackendDocker }

// Workspace implements Executor. It is the container mount point, not
// the host directory.
func (d *Docker) Workspace() string { return d.cfg.Workspace }

// Run implements Executor. Each command runs through /bin/sh in the
// container. The workspace directory is the default working directory.
//
// Cancellation is best effort but thorough: the exec session is killed
// and a marker scan stops every process that inherited the run's
// environment, so a cancelled test run does not keep compiling in the
// background.
func (d *Docker) Run(ctx context.Context, req Command) (Result, error) {
	if strings.TrimSpace(req.Command) == "" {
		return Result{}, fmt.Errorf("executor: empty command")
	}
	id, err := d.containerID(ctx)
	if err != nil {
		return Result{}, err
	}
	workdir, err := d.containerPath(req.Workdir)
	if err != nil {
		return Result{}, err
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

	cmd := exec.CommandContext(ctx, d.cfg.Docker, args...)
	cmd.WaitDelay = waitDelay
	// Kill the CLI's whole process group: a wrapper script or a fake
	// CLI may have started the command as a child, and that child would
	// otherwise keep the output pipe open after the CLI is gone.
	configureProcessGroup(cmd)
	out, err := cmd.CombinedOutput()
	res := Result{Output: string(out)}
	if ctxErr := ctx.Err(); ctxErr != nil {
		d.stopRun(id, marker)
		return res, ctxErr
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
			return res, nil
		}
		return res, fmt.Errorf("executor: docker exec: %w", err)
	}
	return res, nil
}

// RunArgv implements ArgvRunner. The program runs inside the container
// without a shell between the harness and the argument list.
func (d *Docker) RunArgv(ctx context.Context, argv []string, workdir string) (Result, error) {
	if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return Result{}, fmt.Errorf("executor: empty argv")
	}
	id, err := d.containerID(ctx)
	if err != nil {
		return Result{}, err
	}
	wd, err := d.containerPath(workdir)
	if err != nil {
		return Result{}, err
	}
	marker := "ah-" + randomHex(8)
	args := []string{"exec", "-w", wd, "-e", "AH_RUN_ID=" + marker, id}
	args = append(args, argv...)

	cmd := exec.CommandContext(ctx, d.cfg.Docker, args...)
	cmd.WaitDelay = waitDelay
	configureProcessGroup(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	res := Result{Output: stdout.String()}
	if ctxErr := ctx.Err(); ctxErr != nil {
		d.stopRun(id, marker)
		res.Output += stderr.String()
		return res, ctxErr
	}
	if err != nil {
		res.Output += stderr.String()
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
			return res, nil
		}
		return res, fmt.Errorf("executor: docker exec: %w", err)
	}
	return res, nil
}

// ReadFile implements Executor.
func (d *Docker) ReadFile(ctx context.Context, path string) ([]byte, error) {
	path, err := d.containerPath(path)
	if err != nil {
		return nil, err
	}
	id, err := d.containerID(ctx)
	if err != nil {
		return nil, err
	}
	res, err := d.execIn(ctx, nil, "-w", d.cfg.Workspace, id,
		"/bin/sh", "-c", `cat "$1"`, "sh", path)
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("executor: read %s: %s", path, outputError(res.Output))
	}
	return []byte(res.Output), nil
}

// WriteFile implements Executor. Parent directories are created and the
// requested mode is applied after the write.
func (d *Docker) WriteFile(ctx context.Context, path string, data []byte, mode fs.FileMode) error {
	path, err := d.containerPath(path)
	if err != nil {
		return err
	}
	if mode == 0 {
		mode = 0o644
	}
	id, err := d.containerID(ctx)
	if err != nil {
		return err
	}
	// Write a sibling temp file and rename: a cancelled write leaves the
	// old content intact instead of a truncated file.
	script := `d=${1%/*}; [ -n "$d" ] && mkdir -p "$d" || exit 1
t="$1.tmp.$$"
cat > "$t" && chmod "$2" "$t" && mv "$t" "$1" || { rm -f "$t"; exit 1; }`
	res, err := d.execIn(ctx, bytes.NewReader(data), "-w", d.cfg.Workspace, id,
		"/bin/sh", "-c", script, "sh", path, fmt.Sprintf("%04o", mode.Perm()))
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("executor: write %s: %s", path, outputError(res.Output))
	}
	return nil
}

// Stat implements Executor.
//
// The file kind and size come from the shell itself; permission and
// modification time use stat(1) when the image provides it. A missing
// stat(1) is not an error: the read path only needs the size, and the
// read cache treats content as authoritative.
func (d *Docker) Stat(ctx context.Context, path string) (FileInfo, error) {
	path, err := d.containerPath(path)
	if err != nil {
		return FileInfo{}, err
	}
	id, err := d.containerID(ctx)
	if err != nil {
		return FileInfo{}, err
	}
	script := `p=$1
if [ -d "$p" ]; then k=dir; elif [ -e "$p" ]; then k=file; else exit 4; fi
if [ "$k" = dir ]; then size=0; else size=$(wc -c < "$p") || exit 5; fi
meta=$(stat -c '%a %Y' "$p" 2>/dev/null) || meta='- 0'
printf '%s %s %s\n' "$k" "$size" "$meta"`
	res, err := d.execIn(ctx, nil, "-w", d.cfg.Workspace, id,
		"/bin/sh", "-c", script, "sh", path)
	if err != nil {
		return FileInfo{}, err
	}
	if res.ExitCode == 4 {
		return FileInfo{}, fmt.Errorf("executor: stat %s: %w", path, fs.ErrNotExist)
	}
	if res.ExitCode != 0 {
		return FileInfo{}, fmt.Errorf("executor: stat %s: %s", path, outputError(res.Output))
	}
	fields := strings.Fields(res.Output)
	if len(fields) < 4 {
		return FileInfo{}, fmt.Errorf("executor: stat %s: unexpected output %q", path, strings.TrimSpace(res.Output))
	}
	size, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil {
		return FileInfo{}, fmt.Errorf("executor: stat %s: size %q: %w", path, fields[1], err)
	}
	info := FileInfo{Path: path, Size: size, IsDir: fields[0] == "dir"}
	if info.IsDir {
		info.Mode = fs.ModeDir | 0o755
	} else {
		info.Mode = 0o644
	}
	if fields[2] != "-" {
		if mode, parseErr := strconv.ParseUint(fields[2], 8, 32); parseErr == nil {
			info.Mode = fs.FileMode(mode)
			if info.IsDir {
				info.Mode |= fs.ModeDir
			}
		}
	}
	if epoch, parseErr := strconv.ParseInt(fields[3], 10, 64); parseErr == nil && epoch > 0 {
		info.ModTime = time.Unix(epoch, 0)
	}
	return info, nil
}

// Close implements Executor. It removes the container if one was
// started; a process that never ran a command has nothing to clean up.
func (d *Docker) Close() error {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	id := d.container
	d.container = ""
	d.closed = true
	d.mu.Unlock()
	if id == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, d.cfg.Docker, "rm", "-f", id).CombinedOutput()
	if err != nil {
		return fmt.Errorf("executor: remove container %s: %w: %s", id, err, outputError(string(out)))
	}
	return nil
}

// containerPath maps an executor path to a path inside the container.
// Relative paths resolve from the workspace mount. Anything outside the
// mount is rejected before docker sees it.
func (d *Docker) containerPath(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return d.cfg.Workspace, nil
	}
	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) {
		clean = filepath.Join(d.cfg.Workspace, clean)
	}
	rel, err := filepath.Rel(d.cfg.Workspace, clean)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("executor: path %s is outside the container workspace %s", path, d.cfg.Workspace)
	}
	return clean, nil
}

// containerID returns the running container, starting it on first use.
func (d *Docker) containerID(ctx context.Context) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return "", ErrClosed
	}
	if d.container != "" {
		return d.container, nil
	}
	if err := d.startLocked(ctx); err != nil {
		return "", err
	}
	return d.container, nil
}

// startLocked runs the session container. The caller holds d.mu.
func (d *Docker) startLocked(ctx context.Context) error {
	args := []string{
		"run", "-d", "--rm", "--init",
		"--name", d.name,
		"--label", "auto-harness.executor=1",
		"--security-opt", "no-new-privileges",
		"--network", d.cfg.Network,
		"-v", d.hostRoot + ":" + d.cfg.Workspace,
		"-w", d.cfg.Workspace,
	}
	if d.cfg.CPUs != "" {
		args = append(args, "--cpus", d.cfg.CPUs)
	}
	if d.cfg.Memory != "" {
		args = append(args, "--memory", d.cfg.Memory)
	}
	args = append(args, d.cfg.Image, "/bin/sh", "-c", "while :; do sleep 3600; done")

	out, err := exec.CommandContext(ctx, d.cfg.Docker, args...).CombinedOutput()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if err != nil {
		return fmt.Errorf("executor: start docker container (image %s): %w: %s",
			d.cfg.Image, err, outputError(string(out)))
	}
	id := strings.TrimSpace(string(out))
	if id == "" {
		return fmt.Errorf("executor: docker run returned no container id")
	}
	d.container = id
	return nil
}

// execIn runs one docker exec session. stdin is attached only when it
// is non-nil. stdout and stderr are collected separately and returned
// concatenated so an error message keeps the daemon's explanation.
func (d *Docker) execIn(ctx context.Context, stdin io.Reader, args ...string) (Result, error) {
	full := []string{"exec"}
	if stdin != nil {
		full = append(full, "-i")
	}
	full = append(full, args...)
	cmd := exec.CommandContext(ctx, d.cfg.Docker, full...)
	cmd.WaitDelay = waitDelay
	configureProcessGroup(cmd)
	cmd.Stdin = stdin
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	res := Result{Output: stdout.String()}
	if ctxErr := ctx.Err(); ctxErr != nil {
		res.Output += stderr.String()
		return res, ctxErr
	}
	if err != nil {
		// A daemon warning on a successful read would otherwise become
		// part of the file content; stderr is appended only when the
		// operation failed.
		res.Output += stderr.String()
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
			return res, nil
		}
		return res, fmt.Errorf("executor: docker exec: %w", err)
	}
	return res, nil
}

// stopRun terminates every process inside the container that inherited
// the run's marker. The marker is set with docker exec -e, so children
// inherit it; scanning /proc avoids depending on process groups or a
// session leader that the image may not provide.
func (d *Docker) stopRun(id, marker string) {
	script := `for p in /proc/[0-9]*; do
  if [ -r "$p/environ" ] && tr '\0' '\n' < "$p/environ" 2>/dev/null | grep -qx "AH_RUN_ID=$1"; then
    kill -TERM "${p#/proc/}" 2>/dev/null
  fi
done
sleep 1
for p in /proc/[0-9]*; do
  if [ -r "$p/environ" ] && tr '\0' '\n' < "$p/environ" 2>/dev/null | grep -qx "AH_RUN_ID=$1"; then
    kill -KILL "${p#/proc/}" 2>/dev/null
  fi
done
exit 0`
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, d.cfg.Docker, "exec", id, "/bin/sh", "-c", script, "sh", marker).Run()
}

func outputError(output string) string {
	text := strings.TrimSpace(output)
	if text == "" {
		return "no output"
	}
	return text
}

func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		// The only consumer is a container name and a run marker;
		// fall back to a time-based value rather than fail a command.
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

// RunArgv is part of the optional ArgvRunner capability.
var _ ArgvRunner = (*Docker)(nil)
