package verify

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/executor"
	"github.com/NanQiaoMi/auto-harness/tools"
)

// Report phases. A round of checks emits one start report and one end
// report; only the end report carries results.
const (
	PhaseStart = "start"
	PhaseEnd   = "end"
	// PhaseFinal marks the warning that ends a failed verification loop
	// without running the checks again. It carries the previous round's
	// command results with Final set, so a consumer can tell that the run
	// ended unverified instead of still retrying.
	PhaseFinal = "final"
)

const (
	// maxCommandOutputBytes bounds one command's output kept for the
	// model and the report. The tail is kept: compilers and test
	// runners put the actionable failure last.
	maxCommandOutputBytes = 3000
	// maxInjectBytes bounds the whole verification message. It is
	// deliberately small: a failure is evidence, not a transcript.
	maxInjectBytes = 7000
	// commandWaitDelay bounds how long the output pipes may stay open
	// after a command is gone. A killed shell can leave a grandchild
	// holding the pipe; without this, reading until EOF can hang.
	commandWaitDelay = 5 * time.Second
)

// CommandResult is one check's outcome.
type CommandResult struct {
	Name       string `json:"name"`
	Command    string `json:"command"`
	ExitCode   int    `json:"exit_code"`
	TimedOut   bool   `json:"timed_out,omitempty"`
	DurationMS int64  `json:"duration_ms"`
	Passed     bool   `json:"passed"`
	Output     string `json:"output,omitempty"`
}

// Report describes one verification round.
type Report struct {
	// Phase is "start", "end", or "final" for the stop report that
	// carries the last failed results without running the checks again.
	Phase string `json:"phase"`
	// Trigger is "turn_end", "settle", or "no_progress" on a final
	// report.
	Trigger string `json:"trigger,omitempty"`
	// Attempt is the 1-based failure round this check belongs to.
	Attempt int `json:"attempt,omitempty"`
	// Passed reports whether every command succeeded. It is meaningful
	// on an end report.
	Passed bool `json:"passed"`
	// Final says the loop will not feed this failure back again. It is
	// set when attempts are exhausted or on_failure is "report".
	Final bool `json:"final,omitempty"`
	// Commands are the checks and their results.
	Commands []CommandResult `json:"commands,omitempty"`
	// DurationMS is the whole round's wall time.
	DurationMS int64 `json:"duration_ms,omitempty"`
}

// runCommands runs every check in order and reports whether they all
// passed. A failure does not stop the remaining commands: one round
// should give the model all the evidence it can use.
func runCommands(ctx context.Context, commands []config.VerificationCommand, workdir string, runner tools.SandboxRunner) ([]CommandResult, bool) {
	results := make([]CommandResult, 0, len(commands))
	passed := true
	for _, command := range commands {
		result := runCommand(ctx, command, workdir, runner)
		if !result.Passed {
			passed = false
		}
		results = append(results, result)
	}
	return results, passed
}

func runCommand(ctx context.Context, command config.VerificationCommand, workdir string, runner tools.SandboxRunner) CommandResult {
	timeout := time.Duration(command.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = config.DefaultVerificationTimeoutSeconds * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	started := time.Now()
	var output string
	var err error
	if runner != nil {
		var sandboxed bool
		output, sandboxed, err = runner(runCtx, command.Command, workdir)
		if !sandboxed {
			output += "\n[no sandbox available: the command ran unrestricted]"
		}
	} else {
		shell, shellErr := executor.ShellFor(runtime.GOOS, os.Getenv("HARNESS_SHELL"), exec.LookPath)
		if shellErr != nil {
			output = shellErr.Error()
			err = shellErr
		}
		var cmd *exec.Cmd
		if shellErr == nil {
			cmd = exec.CommandContext(runCtx, shell.Path, shell.Command(command.Command)...)
		}
		if cmd == nil {
			cmd = exec.CommandContext(runCtx, "true")
		}
		cmd.Dir = workdir
		cmd.WaitDelay = commandWaitDelay
		var data []byte
		data, err = cmd.CombinedOutput()
		output = string(data)
	}

	result := CommandResult{
		Name:       command.Name,
		Command:    command.Command,
		DurationMS: time.Since(started).Milliseconds(),
	}
	switch {
	case ctx.Err() != nil:
		result.ExitCode = -1
		output = appendLine(output, "[verification cancelled]")
	case runCtx.Err() == context.DeadlineExceeded:
		result.ExitCode = -1
		result.TimedOut = true
		output = appendLine(output, fmt.Sprintf("[command timed out after %s]", timeout))
	case err != nil:
		result.ExitCode = exitCode(err)
		if strings.TrimSpace(output) == "" {
			output = err.Error()
		}
	default:
		result.ExitCode = 0
	}
	result.Passed = err == nil && !result.TimedOut && ctx.Err() == nil
	if strings.TrimSpace(output) == "" {
		output = "(no output)"
	}
	result.Output = tailOutput(output, maxCommandOutputBytes)
	return result
}

func exitCode(err error) int {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return 1
}

// commandSummaries is the start report's command list: what will run,
// without pretending to know the result yet.
func commandSummaries(commands []config.VerificationCommand) []CommandResult {
	out := make([]CommandResult, 0, len(commands))
	for _, command := range commands {
		out = append(out, CommandResult{Name: command.Name, Command: command.Command})
	}
	return out
}

// failureBlock is the message fed back to the model after a failed
// round. It keeps the command headers and the tail of each failing
// output; passing commands are reduced to one line.
func failureBlock(report Report) string {
	failures := 0
	for _, result := range report.Commands {
		if !result.Passed {
			failures++
		}
	}
	perCommand := maxCommandOutputBytes
	if failures > 0 {
		budget := maxInjectBytes - 700
		if budget/failures < perCommand {
			perCommand = budget / failures
		}
		if perCommand < 250 {
			perCommand = 250
		}
	}

	var builder strings.Builder
	builder.WriteString("<verification_result>\n")
	fmt.Fprintf(&builder, "Verification failed (attempt %d).\n", report.Attempt)
	for _, result := range report.Commands {
		if result.Passed {
			fmt.Fprintf(&builder, "- %s: passed\n", result.Name)
			continue
		}
		fmt.Fprintf(&builder, "- %s: exit %d", result.Name, result.ExitCode)
		if result.TimedOut {
			builder.WriteString(" (timed out)")
		}
		fmt.Fprintf(&builder, " in %dms\n", result.DurationMS)
		if strings.TrimSpace(result.Output) != "" {
			text := tailOutput(result.Output, perCommand)
			builder.WriteString("```\n")
			builder.WriteString(text)
			if !strings.HasSuffix(text, "\n") {
				builder.WriteString("\n")
			}
			builder.WriteString("```\n")
		}
	}
	builder.WriteString("Fix the cause and let the harness run the checks again. Do not claim the task is complete until verification passes.\n")
	builder.WriteString("</verification_result>")
	return boundBlock(builder.String())
}

// finalWarningBlock is the last message after the feedback budget is
// spent. It does not repeat the output: the model has already seen it.
// Its job is to make an honest final answer the path of least
// resistance.
func finalWarningBlock(report Report) string {
	var builder strings.Builder
	builder.WriteString("<verification_result>\n")
	if report.Attempt > 0 {
		fmt.Fprintf(&builder, "Verification still fails after %d attempt(s).\n", report.Attempt)
	} else {
		builder.WriteString("Verification still fails.\n")
	}
	for _, result := range report.Commands {
		if result.Passed {
			continue
		}
		fmt.Fprintf(&builder, "- %s: exit %d", result.Name, result.ExitCode)
		if result.TimedOut {
			builder.WriteString(" (timed out)")
		}
		builder.WriteString("\n")
	}
	builder.WriteString("Do not claim the task is complete. Report the failing command and what remains broken honestly; if you cannot fix it, say so explicitly.\n")
	builder.WriteString("</verification_result>")
	return boundBlock(builder.String())
}

// tailOutput keeps the end of a command's output, where most tools put
// the actual failure.
func tailOutput(text string, limit int) string {
	if limit <= 0 || len(text) <= limit {
		return text
	}
	const marker = "... [earlier output omitted]\n"
	keep := limit - len(marker)
	if keep < 0 {
		keep = 0
	}
	tail := text[len(text)-keep:]
	for len(tail) > 0 && !utf8.ValidString(tail) {
		tail = tail[1:]
	}
	return marker + tail
}

// boundBlock is the final size guard. Per-command budgets normally keep
// the block within the limit; this protects against many commands or
// unusually long headers while keeping the closing tag and the last
// output visible.
func boundBlock(block string) string {
	if len(block) <= maxInjectBytes {
		return block
	}
	const marker = "\n... [verification output truncated] ...\n"
	half := (maxInjectBytes - len(marker)) / 2
	head := block[:half]
	for len(head) > 0 && !utf8.ValidString(head) {
		head = head[:len(head)-1]
	}
	tail := block[len(block)-half:]
	for len(tail) > 0 && !utf8.ValidString(tail) {
		tail = tail[1:]
	}
	return head + marker + tail
}

func appendLine(output, line string) string {
	if output == "" {
		return line
	}
	if strings.HasSuffix(output, "\n") {
		return output + line
	}
	return output + "\n" + line
}
