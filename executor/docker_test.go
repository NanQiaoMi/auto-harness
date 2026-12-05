package executor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestDockerHelperProcess is the fake docker CLI. The test binary
// re-executes itself with -test.run pointing here, so command
// construction and path translation are exercised without a daemon.
func TestDockerHelperProcess(t *testing.T) {
	if os.Getenv("AH_DOCKER_HELPER") != "1" {
		return
	}
	os.Exit(dockerHelperMain(os.Args[1:]))
}

func dockerHelperMain(args []string) int {
	for i, arg := range args {
		if arg == "--" {
			args = args[i+1:]
			break
		}
	}
	if logPath := os.Getenv("AH_DOCKER_HELPER_LOG"); logPath != "" {
		f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err == nil {
			_, _ = fmt.Fprintln(f, strings.Join(args, "\x1f"))
			_ = f.Close()
		}
	}
	if len(args) == 0 {
		return 2
	}
	switch args[0] {
	case "run":
		fmt.Println("helper-container")
		return 0
	case "rm":
		return 0
	case "exec":
		return dockerHelperExec(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "fake docker: unsupported command %q\n", args[0])
		return 2
	}
}

func dockerHelperExec(args []string) int {
	root := os.Getenv("AH_DOCKER_HELPER_ROOT")
	workdir := ""
	env := os.Environ()
	i := 0
	for i < len(args) {
		switch args[i] {
		case "-i":
			i++
		case "-w":
			if i+1 >= len(args) {
				return 2
			}
			workdir = translateHelperPath(root, args[i+1])
			i += 2
		case "-e":
			if i+1 >= len(args) {
				return 2
			}
			env = append(env, args[i+1])
			i += 2
		default:
			// The next argument is the container id.
			i++
			goto command
		}
	}
command:
	if i >= len(args) {
		return 2
	}
	argv := make([]string, len(args)-i)
	for j, arg := range args[i:] {
		argv[j] = translateHelperPath(root, arg)
	}
	if workdir == "" {
		workdir = root
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = workdir
	cmd.Env = env
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			// When the harness signals the CLI's process group, a real
			// docker CLI dies from that signal. When only the container
			// side is killed, it exits with 128+signal (143 after a TERM)
			// instead. AH_DOCKER_HELPER_CONTAINER_EXIT forces the second
			// case; otherwise the helper re-raises the child's signal.
			// The re-raise is asynchronous, so a helper that is still
			// running afterwards falls back to the CLI's own code.
			if sig, ok := signalExitCode(exitErr); ok {
				if os.Getenv("AH_DOCKER_HELPER_CONTAINER_EXIT") != "1" {
					dieLikeTheChild(exitErr)
				}
				return sig
			}
			return exitErr.ExitCode()
		}
		fmt.Fprintf(os.Stderr, "fake docker: %v\n", err)
		return 127
	}
	return 0
}

func translateHelperPath(root, value string) string {
	if root == "" {
		return value
	}
	if value == "/workspace" {
		return root
	}
	if strings.HasPrefix(value, "/workspace/") {
		return filepath.Join(root, strings.TrimPrefix(value, "/workspace/"))
	}
	return value
}

// dockerShim writes an executable named docker that forwards to the
// test binary's helper.
func dockerShim(t *testing.T, root string) string {
	t.Helper()
	// The shim is a #!/bin/sh script and the fake container runs the
	// command through sh on the host (cat, sleep, exit codes), so the
	// whole fake needs a POSIX shell. Path handling itself is covered
	// host-independently by TestResolveRemotePath and
	// TestDockerContainerPathRejectsEscape.
	requirePOSIXShell(t, "the fake docker CLI")
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	shim := filepath.Join(dir, "docker")
	script := fmt.Sprintf("#!/bin/sh\nexec %q -test.run=TestDockerHelperProcess -- \"$@\"\n", bin)
	if err := os.WriteFile(shim, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AH_DOCKER_HELPER", "1")
	t.Setenv("AH_DOCKER_HELPER_ROOT", root)
	t.Setenv("AH_DOCKER_HELPER_LOG", filepath.Join(dir, "calls.log"))
	return shim
}

func newFakeDocker(t *testing.T) (*Docker, string) {
	t.Helper()
	root := t.TempDir()
	shim := dockerShim(t, root)
	ex, err := New(Config{
		Backend:   BackendDocker,
		Image:     "fake:latest",
		Docker:    shim,
		Workspace: DefaultDockerWorkspace,
	}, root)
	if err != nil {
		t.Fatal(err)
	}
	docker, ok := ex.(*Docker)
	if !ok {
		t.Fatalf("executor type = %T", ex)
	}
	return docker, root
}

func TestDockerExecutorRoundTrip(t *testing.T) {
	ex, root := newFakeDocker(t)
	defer ex.Close()

	ctx := context.Background()
	if err := ex.WriteFile(ctx, "/workspace/sub/a.txt", []byte("hello"), 0o640); err != nil {
		t.Fatal(err)
	}
	hostPath := filepath.Join(root, "sub", "a.txt")
	data, err := os.ReadFile(hostPath)
	if err != nil || string(data) != "hello" {
		t.Fatalf("host file = %q, %v", data, err)
	}
	info, err := os.Stat(hostPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Fatalf("mode = %v, want 0640", info.Mode().Perm())
	}

	read, err := ex.ReadFile(ctx, "/workspace/sub/a.txt")
	if err != nil || string(read) != "hello" {
		t.Fatalf("read = %q, %v", read, err)
	}
	stat, err := ex.Stat(ctx, "/workspace/sub/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if stat.IsDir || stat.Size != 5 {
		t.Fatalf("stat = %+v", stat)
	}

	res, err := ex.Run(ctx, Command{Command: "cat sub/a.txt", Workdir: "/workspace"})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 || strings.TrimSpace(res.Output) != "hello" {
		t.Fatalf("run = %+v", res)
	}
	res, err = ex.Run(ctx, Command{Command: "exit 7"})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 7 {
		t.Fatalf("exit code = %d, want 7", res.ExitCode)
	}

	if err := ex.Close(); err != nil {
		t.Fatal(err)
	}
	log := readHelperLog(t)
	if !strings.Contains(log, "run\x1f-d") {
		t.Fatalf("docker run not recorded:\n%s", log)
	}
	if !strings.Contains(log, "--network\x1fnone") {
		t.Fatalf("network none missing:\n%s", log)
	}
	if !strings.Contains(log, "-v\x1f"+root+":/workspace") {
		t.Fatalf("workspace mount missing:\n%s", log)
	}
	if !strings.Contains(log, "rm\x1f-f\x1fhelper-container") {
		t.Fatalf("container removal missing:\n%s", log)
	}
}

func TestDockerExecutorRejectsPathsOutsideWorkspace(t *testing.T) {
	ex, _ := newFakeDocker(t)
	defer ex.Close()

	_, err := ex.ReadFile(context.Background(), "/etc/passwd")
	if err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("read error = %v", err)
	}
	_, err = ex.Run(context.Background(), Command{Command: "true", Workdir: "/tmp"})
	if err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("workdir error = %v", err)
	}
}

func TestDockerExecutorStatMissing(t *testing.T) {
	ex, _ := newFakeDocker(t)
	defer ex.Close()

	_, err := ex.Stat(context.Background(), "/workspace/missing")
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("error = %v, want not-exist", err)
	}
}

func TestDockerExecutorCancellationReturnsPromptly(t *testing.T) {
	ex, _ := newFakeDocker(t)
	defer ex.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	_, err := ex.Run(ctx, Command{Command: "sleep 10"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want deadline exceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 8*time.Second {
		t.Fatalf("cancellation took %s", elapsed)
	}
}

func readHelperLog(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(os.Getenv("AH_DOCKER_HELPER_LOG"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestDockerRunArgvPassesArgumentsVerbatim(t *testing.T) {
	docker, _ := newFakeDocker(t)
	defer docker.Close()

	res, err := docker.RunArgv(context.Background(), []string{"printf", "%s", "a; echo b"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if res.Output != "a; echo b" {
		t.Fatalf("argv was reinterpreted by a shell: %q", res.Output)
	}

	res, err = docker.RunArgv(context.Background(), []string{"sh", "-c", "exit 5"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 5 {
		t.Fatalf("exit code = %d", res.ExitCode)
	}
}
