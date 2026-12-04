package verify

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/NanQiaoMi/auto-harness/config"
)

// requirePOSIXShell skips a test whose verification command is a POSIX shell
// one-liner. runCommand hands the command to the platform shell, which is
// cmd.exe on Windows: printf, tr, sleep and `;` with `exit` do not exist
// there, so the command would exercise the "shell said no" path instead of
// output bounding, timeouts or exit codes.
func requirePOSIXShell(t *testing.T, commands string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skipf("needs a POSIX shell to run %s; Windows runs verification commands through cmd.exe", commands)
	}
}

func TestRunCommandsReportsEveryResult(t *testing.T) {
	requirePOSIXShell(t, "printf and `echo …; exit 3`")
	commands := []config.VerificationCommand{
		{Name: "ok", Command: "printf ok", TimeoutSeconds: 5},
		{Name: "bad", Command: "echo boom; exit 3", TimeoutSeconds: 5},
	}
	results, passed := runCommands(context.Background(), commands, t.TempDir(), nil)
	if passed {
		t.Fatal("a failing command was reported as a pass")
	}
	if len(results) != 2 {
		t.Fatalf("results = %#v", results)
	}
	if !results[0].Passed || results[0].ExitCode != 0 || results[0].Output != "ok" {
		t.Errorf("first result = %+v", results[0])
	}
	if results[1].Passed || results[1].ExitCode != 3 {
		t.Errorf("second result = %+v", results[1])
	}
	if !strings.Contains(results[1].Output, "boom") {
		t.Errorf("output = %q", results[1].Output)
	}
}

func TestRunCommandsTimesOut(t *testing.T) {
	requirePOSIXShell(t, "sleep")
	started := time.Now()
	results, passed := runCommands(context.Background(), []config.VerificationCommand{{
		Name: "slow", Command: "sleep 5", TimeoutSeconds: 1,
	}}, t.TempDir(), nil)
	if passed {
		t.Fatal("a timed-out command was reported as a pass")
	}
	if elapsed := time.Since(started); elapsed > 4*time.Second {
		t.Errorf("timeout took %s", elapsed)
	}
	if !results[0].TimedOut || results[0].ExitCode != -1 {
		t.Errorf("result = %+v", results[0])
	}
	if !strings.Contains(results[0].Output, "timed out") {
		t.Errorf("output = %q", results[0].Output)
	}
}

func TestRunCommandsBoundsOutput(t *testing.T) {
	requirePOSIXShell(t, "printf and tr")
	command := "printf '%010000d' 0 | tr '0' 'x'; exit 1"
	results, passed := runCommands(context.Background(), []config.VerificationCommand{{
		Name: "noisy", Command: command, TimeoutSeconds: 10,
	}}, t.TempDir(), nil)
	if passed {
		t.Fatal("the command should have failed")
	}
	if len(results[0].Output) > maxCommandOutputBytes {
		t.Errorf("output is %d bytes, want <= %d", len(results[0].Output), maxCommandOutputBytes)
	}
	if !strings.Contains(results[0].Output, "earlier output omitted") {
		t.Errorf("truncation marker missing:\n%s", results[0].Output)
	}

	block := failureBlock(Report{
		Phase:   PhaseEnd,
		Attempt: 1,
		Commands: []CommandResult{
			results[0],
			{Name: "noisy-2", Command: command, ExitCode: 1, Output: results[0].Output},
		},
	})
	if len(block) > maxInjectBytes {
		t.Errorf("failure block is %d bytes, want <= %d", len(block), maxInjectBytes)
	}
	if !strings.Contains(block, "</verification_result>") {
		t.Error("failure block lost its closing tag")
	}
	if !strings.Contains(block, "Verification failed (attempt 1)") {
		t.Error("failure block lost its header")
	}
}

func TestRunCommandSandboxRunner(t *testing.T) {
	called := false
	runner := func(ctx context.Context, command, workdir string) (string, bool, error) {
		called = true
		return "sandbox output", false, nil
	}
	result := runCommand(context.Background(), config.VerificationCommand{
		Name: "test", Command: "ignored", TimeoutSeconds: 5,
	}, t.TempDir(), runner)
	if !called {
		t.Fatal("the sandbox runner was not called")
	}
	if !result.Passed {
		t.Errorf("result = %+v", result)
	}
	if !strings.Contains(result.Output, "no sandbox available") {
		t.Errorf("output lost the sandbox warning: %q", result.Output)
	}
}

func TestRunCommandCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result := runCommand(ctx, config.VerificationCommand{
		Name: "test", Command: "true", TimeoutSeconds: 5,
	}, t.TempDir(), nil)
	if result.Passed {
		t.Error("a cancelled command passed")
	}
	if !strings.Contains(result.Output, "cancelled") {
		t.Errorf("output = %q", result.Output)
	}
}

func TestFinalWarningBlock(t *testing.T) {
	block := finalWarningBlock(Report{
		Phase:   PhaseEnd,
		Attempt: 3,
		Commands: []CommandResult{
			{Name: "test", ExitCode: 1},
			{Name: "vet", Passed: true},
		},
	})
	for _, want := range []string{
		"still fails after 3 attempt",
		"test: exit 1",
		"Do not claim the task is complete",
		"</verification_result>",
	} {
		if !strings.Contains(block, want) {
			t.Errorf("block missing %q:\n%s", want, block)
		}
	}
	if strings.Contains(block, "vet: exit") {
		t.Errorf("a passing command appeared as a failure:\n%s", block)
	}
	if len(block) > maxInjectBytes {
		t.Errorf("block is %d bytes", len(block))
	}
}
