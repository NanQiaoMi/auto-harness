package executor

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestSSHHelperProcess is the fake ssh and rsync CLI. The shims re-execute the
// test binary with `-- ssh …` or `-- rsync …`, so argument construction,
// quoting and the sync direction are exercised without a server.
func TestSSHHelperProcess(t *testing.T) {
	if os.Getenv("AH_SSH_HELPER") != "1" {
		return
	}
	args := os.Args[1:]
	for index, arg := range args {
		if arg == "--" {
			args = args[index+1:]
			break
		}
	}
	if len(args) == 0 {
		os.Exit(2)
	}
	role, rest := args[0], args[1:]
	switch role {
	case "ssh":
		os.Exit(sshHelperMain(rest))
	case "rsync":
		os.Exit(rsyncHelperMain(rest))
	default:
		fmt.Fprintf(os.Stderr, "fake ssh: unknown role %q\n", role)
		os.Exit(2)
	}
}

// sshHelperMain parses the ssh argv, translates the remote root into the fake
// remote filesystem and runs the script with /bin/sh.
func sshHelperMain(args []string) int {
	logCall(args)
	index := 0
	host := ""
	for index < len(args) {
		arg := args[index]
		switch arg {
		case "-o", "-p", "-i":
			index += 2
			continue
		case "-l":
			index += 2
			continue
		case "-O":
			// The multiplexing control command: `-O exit`. It consumes
			// its own argument and reaches no remote command at all, so
			// the shim only logs it and returns success.
			index += 2
			if index >= len(args) {
				return 0
			}
			continue
		}
		if strings.HasPrefix(arg, "-") {
			index++
			continue
		}
		host = arg
		index++
		break
	}
	if host == "" {
		fmt.Fprintln(os.Stderr, "fake ssh: no host")
		return 2
	}
	if index >= len(args) {
		// `ssh -O … host`: the control command was handled above.
		return 0
	}
	script := strings.Join(args[index:], " ")
	remoteRoot := os.Getenv("AH_SSH_REMOTE_ROOT")
	fakeRoot := os.Getenv("AH_SSH_FAKE_ROOT")
	if remoteRoot == "" || fakeRoot == "" {
		fmt.Fprintln(os.Stderr, "fake ssh: roots are not configured")
		return 2
	}
	script = strings.ReplaceAll(script, remoteRoot, fakeRoot)
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			return exit.ExitCode()
		}
		fmt.Fprintf(os.Stderr, "fake ssh: %v\n", err)
		return 2
	}
	return 0
}

// rsyncHelperMain records the sync and copies the tree, so a test can assert
// that what the host wrote is visible on the fake remote.
func rsyncHelperMain(args []string) int {
	logCall(append([]string{"rsync"}, args...))
	remoteRoot := os.Getenv("AH_SSH_REMOTE_ROOT")
	fakeRoot := os.Getenv("AH_SSH_FAKE_ROOT")
	hostPrefix := os.Getenv("AH_SSH_HOST_PREFIX")
	translate := func(value string) string {
		if hostPrefix != "" {
			value = strings.TrimPrefix(value, hostPrefix)
		}
		return strings.ReplaceAll(value, remoteRoot, fakeRoot)
	}
	var positional []string
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			continue
		}
		positional = append(positional, arg)
	}
	if len(positional) < 2 {
		return 2
	}
	source := translate(positional[len(positional)-2])
	destination := translate(positional[len(positional)-1])
	if err := copyTree(source, destination); err != nil {
		fmt.Fprintf(os.Stderr, "fake rsync: %v\n", err)
		return 2
	}
	return 0
}

// copyTree copies a file or directory tree, skipping .git like a real sync.
func copyTree(source, destination string) error {
	info, err := os.Stat(source)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		data, err := os.ReadFile(source)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
			return err
		}
		return os.WriteFile(destination, data, info.Mode().Perm())
	}
	return filepath.Walk(source, func(path string, walkInfo os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		if relative == ".git" {
			return filepath.SkipDir
		}
		target := filepath.Join(destination, relative)
		if walkInfo.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, walkInfo.Mode().Perm())
	})
}

// logCall appends one call to the helper log.
func logCall(args []string) {
	path := os.Getenv("AH_SSH_HELPER_LOG")
	if path == "" {
		return
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer file.Close()
	_, _ = fmt.Fprintln(file, strings.Join(args, "\x1f"))
}

// sshShims writes the fake ssh and rsync executables.
func sshShims(t *testing.T, remoteRoot, fakeRoot string) (string, string, string) {
	t.Helper()
	requirePOSIXShell(t, "the fake ssh and rsync are #!/bin/sh shims that re-execute the test binary")
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name, role string) string {
		path := filepath.Join(dir, name)
		script := fmt.Sprintf("#!/bin/sh\nexec %q -test.run=TestSSHHelperProcess -- %s \"$@\"\n", bin, role)
		if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	ssh := write("ssh", "ssh")
	rsync := write("rsync", "rsync")
	log := filepath.Join(dir, "calls.log")
	t.Setenv("AH_SSH_HELPER", "1")
	t.Setenv("AH_SSH_REMOTE_ROOT", remoteRoot)
	t.Setenv("AH_SSH_FAKE_ROOT", fakeRoot)
	t.Setenv("AH_SSH_HELPER_LOG", log)
	t.Setenv("AH_SSH_HOST_PREFIX", "tester@example.test:")
	return ssh, rsync, log
}

// newFakeSSH builds an ssh executor over a fake remote filesystem.
func newFakeSSH(t *testing.T, pullBack *bool) (*SSH, string, string) {
	t.Helper()
	return newFakeSSHWith(t, func(cfg *Config) { cfg.SSHPullBack = pullBack })
}

// newFakeSSHWith is newFakeSSH with a hook to change the configuration before
// the executor is built.
func newFakeSSHWith(t *testing.T, mutate func(*Config)) (*SSH, string, string) {
	t.Helper()
	hostRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(hostRoot, "local.txt"), []byte("local"), 0o644); err != nil {
		t.Fatal(err)
	}
	fakeRoot := t.TempDir()
	remoteRoot := "/tmp/auto-harness-test"
	ssh, rsync, log := sshShims(t, remoteRoot, fakeRoot)
	cfg := Config{
		Backend:    BackendSSH,
		SSHHost:    "tester@example.test",
		SSH:        ssh,
		Rsync:      rsync,
		RemoteRoot: remoteRoot,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	ex, err := New(cfg, hostRoot)
	if err != nil {
		t.Fatal(err)
	}
	sshExecutor, ok := ex.(*SSH)
	if !ok {
		t.Fatalf("executor type = %T", ex)
	}
	return sshExecutor, fakeRoot, log
}

func TestSSHRunAndFiles(t *testing.T) {
	sshExecutor, fakeRoot, _ := newFakeSSH(t, nil)
	defer sshExecutor.Close()
	ctx := context.Background()

	if got := sshExecutor.Name(); got != BackendSSH {
		t.Fatalf("name = %q", got)
	}
	if got := sshExecutor.Workspace(); got != "/tmp/auto-harness-test" {
		t.Fatalf("workspace = %q", got)
	}

	res, err := sshExecutor.Run(ctx, Command{Command: "echo remote-ok"})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.ExitCode != 0 || !strings.Contains(res.Output, "remote-ok") {
		t.Fatalf("result = %+v", res)
	}

	// The push ran before the command: the host file is visible remotely.
	res, err = sshExecutor.Run(ctx, Command{Command: "cat local.txt"})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if strings.TrimSpace(res.Output) != "local" {
		t.Fatalf("output = %q", res.Output)
	}

	if err := sshExecutor.WriteFile(ctx, "notes/a.txt", []byte("written"), 0o640); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := os.Stat(filepath.Join(fakeRoot, "notes", "a.txt")); err != nil {
		t.Fatalf("the file is not on the fake remote: %v", err)
	}
	data, err := sshExecutor.ReadFile(ctx, "notes/a.txt")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(data) != "written" {
		t.Fatalf("read = %q", data)
	}
	info, err := sshExecutor.Stat(ctx, "notes/a.txt")
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Size != int64(len("written")) {
		t.Fatalf("size = %d", info.Size)
	}
	dirInfo, err := sshExecutor.Stat(ctx, "notes")
	if err != nil {
		t.Fatalf("stat dir: %v", err)
	}
	if dirInfo.Path == "" {
		t.Fatalf("dir info = %+v", dirInfo)
	}

	// A failing command is a normal result, not an error.
	res, err = sshExecutor.Run(ctx, Command{Command: "exit 7"})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.ExitCode != 7 {
		t.Fatalf("exit = %d", res.ExitCode)
	}
}

func TestSSHRunArgvQuoting(t *testing.T) {
	sshExecutor, fakeRoot, _ := newFakeSSH(t, nil)
	defer sshExecutor.Close()
	ctx := context.Background()
	// `sh -c` with a payload proves the argument is one word, not a command:
	// if quoting were wrong the shell would run `touch escaping`.
	res, err := sshExecutor.RunArgv(ctx, []string{"/bin/sh", "-c", "echo \"$1\" > quoted.txt", "sh", "touch escaping"}, "")
	if err != nil {
		t.Fatalf("run argv: %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("result = %+v", res)
	}
	if _, err := os.Stat(filepath.Join(fakeRoot, "escaping")); err == nil {
		t.Fatal("the argument was interpreted as a command")
	}
	data, err := os.ReadFile(filepath.Join(fakeRoot, "quoted.txt"))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if strings.TrimSpace(string(data)) != "touch escaping" {
		t.Fatalf("quoted = %q", data)
	}
}

func TestSSHPathEscapeRejected(t *testing.T) {
	sshExecutor, _, _ := newFakeSSH(t, nil)
	defer sshExecutor.Close()
	ctx := context.Background()
	if _, err := sshExecutor.ReadFile(ctx, "../../etc/passwd"); err == nil {
		t.Fatal("a path outside the workspace must be refused")
	}
	if _, err := sshExecutor.Run(ctx, Command{Command: "true", Workdir: "/etc"}); err == nil {
		t.Fatal("an absolute workdir outside the workspace must be refused")
	}
}

func TestSSHClosePullsBackOnce(t *testing.T) {
	sshExecutor, _, log := newFakeSSH(t, nil)
	ctx := context.Background()
	if _, err := sshExecutor.Run(ctx, Command{Command: "true"}); err != nil {
		t.Fatalf("run: %v", err)
	}
	if err := sshExecutor.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	// Close is idempotent and does not sync twice.
	if err := sshExecutor.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	var syncs []string
	for _, line := range lines {
		if strings.HasPrefix(line, "rsync") {
			syncs = append(syncs, line)
		}
	}
	if len(syncs) != 2 {
		t.Fatalf("want a push and a pull, got %d: %v", len(syncs), syncs)
	}
	if !strings.Contains(syncs[0], "--delete") {
		t.Fatalf("the push should mirror the workspace: %v", syncs[0])
	}
	if strings.Contains(syncs[1], "--delete") {
		t.Fatalf("the pull must not delete host files: %v", syncs[1])
	}
	if !strings.HasPrefix(syncs[1], "rsync\x1f-a") || !strings.Contains(syncs[1], "tester@example.test:/tmp/auto-harness-test/") {
		t.Fatalf("pull = %q", syncs[1])
	}
	for _, sync := range syncs {
		if !strings.Contains(sync, ".git/") {
			t.Fatalf("the repository state must stay on the host: %q", sync)
		}
	}
}

func TestSSHCloseSkipsPullWhenDisabled(t *testing.T) {
	disabled := false
	sshExecutor, _, log := newFakeSSH(t, &disabled)
	ctx := context.Background()
	if _, err := sshExecutor.Run(ctx, Command{Command: "true"}); err != nil {
		t.Fatalf("run: %v", err)
	}
	if err := sshExecutor.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	data, _ := os.ReadFile(log)
	if strings.Count(string(data), "rsync") != 1 {
		t.Fatalf("log = %q", data)
	}
}

func TestSSHConfigValidation(t *testing.T) {
	cases := map[string]Config{
		"missing host":           {Backend: BackendSSH, SSH: "ssh", Rsync: "rsync"},
		"host looks like a flag": {Backend: BackendSSH, SSHHost: "-oProxyCommand=evil", SSH: "ssh", Rsync: "rsync"},
		"host with space":        {Backend: BackendSSH, SSHHost: "user @host", SSH: "ssh", Rsync: "rsync"},
		"relative remote":        {Backend: BackendSSH, SSHHost: "h", RemoteRoot: "tmp/x", SSH: "ssh", Rsync: "rsync"},
	}
	for name, cfg := range cases {
		cfg = cfg.Normalize()
		if err := cfg.Validate(); err == nil {
			t.Fatalf("%s: expected a validation error", name)
		}
	}
}

func TestSSHOptionsBuiltFromConfig(t *testing.T) {
	cfg := Config{
		Backend: BackendSSH, SSHHost: "u@h", SSHPort: "2222", SSHIdentity: "/key",
		SSHConnectTimeout: 5, SSHOptions: []string{"ServerAliveInterval=30"},
	}.Normalize()
	sshExecutor := &SSH{cfg: cfg, remoteRoot: "/tmp/x"}
	// The control directory is created lazily by sshOptions; Close removes
	// it so the test leaves nothing in the temp directory.
	defer sshExecutor.Close()
	options := strings.Join(sshExecutor.sshOptions(), " ")
	for _, want := range []string{"BatchMode=yes", "StrictHostKeyChecking=accept-new", "-p 2222", "-i /key", "ConnectTimeout=5", "ServerAliveInterval=30"} {
		if !strings.Contains(options, want) {
			t.Fatalf("options %q lack %q", options, want)
		}
	}
}

func TestShellQuote(t *testing.T) {
	cases := map[string]string{
		"":            "''",
		"plain":       "plain",
		"a b":         "'a b'",
		"it's":        `'it'\''s'`,
		"$HOME;rm":    "'$HOME;rm'",
		"path/to/x.y": "path/to/x.y",
	}
	for input, want := range cases {
		if got := shellQuote(input); got != want {
			t.Fatalf("shellQuote(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestSSHStatMissingFile(t *testing.T) {
	sshExecutor, _, _ := newFakeSSH(t, nil)
	defer sshExecutor.Close()
	if _, err := sshExecutor.Stat(context.Background(), "nope.txt"); err == nil {
		t.Fatal("a missing file must be an error")
	}
}

// TestSSHHelperEcho keeps the helper's stdin path honest: WriteFile relies on
// it.
func TestSSHWriteFileUsesStdin(t *testing.T) {
	sshExecutor, fakeRoot, _ := newFakeSSH(t, nil)
	defer sshExecutor.Close()
	payload := strings.Repeat("data\n", 1000)
	if err := sshExecutor.WriteFile(context.Background(), "big.txt", []byte(payload), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	info, err := os.Stat(filepath.Join(fakeRoot, "big.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != int64(len(payload)) {
		t.Fatalf("size = %d, want %d", info.Size(), len(payload))
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("mode = %o", got)
	}
}
