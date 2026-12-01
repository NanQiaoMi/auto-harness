package executor

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// sshLogLines reads the fake-CLI call log. Every line is one call with the
// argv joined by \x1f.
func sshLogLines(t *testing.T, log string) []string {
	t.Helper()
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("log: %v", err)
	}
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "\n")
}

// firstCallWith returns the first logged call that contains every needle.
func firstCallWith(lines []string, needles ...string) string {
	for _, line := range lines {
		matched := true
		for _, needle := range needles {
			if !strings.Contains(line, needle) {
				matched = false
				break
			}
		}
		if matched {
			return line
		}
	}
	return ""
}

// controlPathOf pulls the ControlPath value out of a logged ssh call.
func controlPathOf(t *testing.T, line string) string {
	t.Helper()
	for _, field := range strings.Split(line, "\x1f") {
		if strings.HasPrefix(field, "ControlPath=") {
			return strings.TrimPrefix(field, "ControlPath=")
		}
	}
	t.Fatalf("no ControlPath in call %q", line)
	return ""
}

// TestSSHMultiplexEnabledByDefault asserts the connection-reuse options and
// their lifecycle: a private socket directory, the same socket for ssh and
// rsync, and removal on Close.
func TestSSHMultiplexEnabledByDefault(t *testing.T) {
	sshExecutor, _, log := newFakeSSH(t, nil)
	ctx := context.Background()
	if _, err := sshExecutor.Run(ctx, Command{Command: "true"}); err != nil {
		t.Fatalf("run: %v", err)
	}

	lines := sshLogLines(t, log)
	sshCall := firstCallWith(lines, "BatchMode=yes")
	if sshCall == "" {
		t.Fatalf("no ssh call was logged: %v", lines)
	}
	for _, want := range []string{"ControlMaster=auto", "ControlPath=", "ControlPersist=" + DefaultSSHControlPersist} {
		if !strings.Contains(sshCall, want) {
			t.Fatalf("ssh call %q lacks %q", sshCall, want)
		}
	}
	socket := controlPathOf(t, sshCall)
	if !filepath.IsAbs(socket) {
		t.Fatalf("control path %q is not absolute", socket)
	}
	if len(socket) > maxControlSocketPath {
		t.Fatalf("control path %q is longer than a Unix socket allows", socket)
	}
	dir := filepath.Dir(socket)
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("control directory: %v", err)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		t.Fatalf("control directory %s is group/world accessible: %o", dir, perm)
	}

	// rsync rides the same master instead of opening its own connection.
	rsyncCall := firstCallWith(lines, "rsync", "ControlPath="+socket)
	if rsyncCall == "" {
		t.Fatalf("rsync did not reuse the control socket: %v", lines)
	}

	// The fake ssh does not create a socket, so stand one in for it and
	// prove Close removes both the socket and its directory.
	if err := os.WriteFile(socket, []byte("fake socket"), 0o600); err != nil {
		t.Fatalf("fake socket: %v", err)
	}
	// Close is asserted before the second executor exists: every fake
	// executor rewrites the shared helper environment, so the log has to
	// be read while it still belongs to this one.
	if err := sshExecutor.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := os.Stat(socket); !os.IsNotExist(err) {
		t.Fatalf("the control socket survived Close: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the control directory survived Close: %v", err)
	}
	if firstCallWith(sshLogLines(t, log), "-O", "exit") == "" {
		t.Fatal("Close did not ask the master to exit")
	}

	// Two executors never share a socket.
	other, _, otherLog := newFakeSSH(t, nil)
	defer other.Close()
	if _, err := other.Run(ctx, Command{Command: "true"}); err != nil {
		t.Fatalf("run: %v", err)
	}
	otherSocket := controlPathOf(t, firstCallWith(sshLogLines(t, otherLog), "BatchMode=yes"))
	if otherSocket == socket {
		t.Fatalf("two executors share the control path %q", socket)
	}
}

// TestSSHMultiplexDisabled asserts the explicit switch: no control options
// reach ssh or rsync and no master is asked to exit.
func TestSSHMultiplexDisabled(t *testing.T) {
	disabled := false
	sshExecutor, _, log := newFakeSSHWith(t, func(cfg *Config) { cfg.SSHMultiplex = &disabled })
	defer sshExecutor.Close()
	ctx := context.Background()
	if _, err := sshExecutor.Run(ctx, Command{Command: "true"}); err != nil {
		t.Fatalf("run: %v", err)
	}
	if err := sshExecutor.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	lines := sshLogLines(t, log)
	if len(lines) == 0 {
		t.Fatal("no calls were logged")
	}
	for _, line := range lines {
		for _, forbidden := range []string{"ControlMaster", "ControlPath", "ControlPersist", "-O\x1fexit"} {
			if strings.Contains(line, forbidden) {
				t.Fatalf("disabled multiplexing still emitted %q: %q", forbidden, line)
			}
		}
	}
}

// TestSSHCancelEndsRemoteProcess asserts the cancellation path: the local
// client is killed, a second ssh call ends the remote process group, and the
// recorded remote pid is gone afterwards.
func TestSSHCancelEndsRemoteProcess(t *testing.T) {
	sshExecutor, fakeRoot, log := newFakeSSH(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	runDir := fakeRoot + sshRunDirSuffix
	type outcome struct {
		result Result
		err    error
	}
	finished := make(chan outcome, 1)
	go func() {
		res, err := sshExecutor.Run(ctx, Command{Command: "sleep 5"})
		finished <- outcome{result: res, err: err}
	}()

	pid := waitForRemotePID(t, runDir, 30*time.Second)
	cancel()

	select {
	case got := <-finished:
		if !errors.Is(got.err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", got.err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Run did not return after the context was cancelled")
	}

	lines := sshLogLines(t, log)
	killCall := firstCallWith(lines, "kill -TERM -")
	if killCall == "" {
		t.Fatalf("no remote kill was issued: %v", lines)
	}
	for _, want := range []string{"kill -TERM -", "kill -KILL -", "pgid=$1", "/tmp/auto-harness-test.ah-run/run-"} {
		if !strings.Contains(killCall, want) {
			t.Fatalf("kill script %q lacks %q", killCall, want)
		}
	}
	if firstCallWith(lines, "pkill") != "" {
		t.Fatal("the remote cleanup must not pattern-match processes")
	}
	waitForProcessExit(t, pid, 10*time.Second)
	if err := sshExecutor.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

// waitForRemotePID waits for the tracked run to publish its pid and returns
// it. The pid file lives next to the fake remote root, exactly where the
// translated script writes it.
func waitForRemotePID(t *testing.T, runDir string, timeout time.Duration) int {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		entries, err := os.ReadDir(runDir)
		if err == nil {
			for _, entry := range entries {
				if !strings.HasSuffix(entry.Name(), ".pid") {
					continue
				}
				data, readErr := os.ReadFile(filepath.Join(runDir, entry.Name()))
				if readErr != nil {
					continue
				}
				fields := strings.Fields(string(data))
				if len(fields) == 0 {
					continue
				}
				pid, convErr := strconv.Atoi(fields[0])
				if convErr == nil && pid > 0 {
					return pid
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no remote pid file appeared in %s", runDir)
	return 0
}

// waitForProcessExit polls until the pid is gone.
func waitForProcessExit(t *testing.T, pid int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if err := exec.Command("kill", "-0", strconv.Itoa(pid)).Run(); err != nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("remote process %d is still alive after cancellation", pid)
}

// TestSSHCancelKillsProcessGroupWithSetsid exercises the primary cleanup
// path: a remote that has setsid starts the job in its own session, so the
// recorded pid is a process-group id and one signal reaches the whole group.
//
// The test fakes setsid with perl's POSIX::setsid so the branch is real
// instead of assumed; it is skipped where perl is missing.
func TestSSHCancelKillsProcessGroupWithSetsid(t *testing.T) {
	perl, err := exec.LookPath("perl")
	if err != nil {
		t.Skip("perl is needed for a real setsid shim")
	}
	binDir := t.TempDir()
	shim := "#!/bin/sh\nexec " + perl + " -e 'use POSIX qw(setsid); setsid() or die \"setsid: $!\\n\"; " +
		"exec @ARGV; die \"exec: $!\\n\"' -- \"$@\"\n"
	if err := os.WriteFile(filepath.Join(binDir, "setsid"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	sshExecutor, fakeRoot, log := newFakeSSH(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	type outcome struct {
		result Result
		err    error
	}
	finished := make(chan outcome, 1)
	go func() {
		// The grandchild stays in the job's process group, so only a
		// group kill reaches it.
		res, err := sshExecutor.Run(ctx, Command{Command: "sleep 30 & echo $! > grandchild.pid; wait"})
		finished <- outcome{result: res, err: err}
	}()

	leader := waitForRemotePID(t, fakeRoot+sshRunDirSuffix, 30*time.Second)
	grandchild := waitForFilePID(t, filepath.Join(fakeRoot, "grandchild.pid"), 30*time.Second)
	cancel()

	select {
	case got := <-finished:
		if !errors.Is(got.err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", got.err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Run did not return after the context was cancelled")
	}

	killCall := firstCallWith(sshLogLines(t, log), "kill -TERM -")
	if killCall == "" {
		t.Fatalf("no group kill was issued: %v", sshLogLines(t, log))
	}
	waitForProcessExit(t, leader, 10*time.Second)
	// A plain pid kill would leave this one running; the group kill must
	// not.
	waitForProcessExit(t, grandchild, 10*time.Second)
	if err := sshExecutor.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

// waitForFilePID waits for a file holding a single pid.
func waitForFilePID(t *testing.T, path string, timeout time.Duration) int {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(path); err == nil {
			if pid, convErr := strconv.Atoi(strings.TrimSpace(string(data))); convErr == nil && pid > 0 {
				return pid
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no pid appeared in %s", path)
	return 0
}

// TestSSHMultiplexYieldsToUserOptions keeps the configuration surface honest:
// ssh options the user wrote win, so the executor does not add a second,
// contradictory set.
func TestSSHMultiplexYieldsToUserOptions(t *testing.T) {
	cfg := Config{
		Backend: BackendSSH, SSHHost: "u@h",
		SSHOptions: []string{"ControlPath=/run/custom/sock"},
	}.Normalize()
	sshExecutor := &SSH{cfg: cfg, remoteRoot: "/tmp/x"}
	defer sshExecutor.Close()
	options := strings.Join(sshExecutor.sshOptions(), " ")
	if strings.Contains(options, "ControlMaster=auto") {
		t.Fatalf("options %q override the user's own multiplexing setup", options)
	}
	if !strings.Contains(options, "ControlPath=/run/custom/sock") {
		t.Fatalf("options %q dropped the user's control path", options)
	}
}
