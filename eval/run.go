package eval

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/jsonout"
	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/perm"
	"github.com/NanQiaoMi/auto-harness/verify"
)

// Options configures one suite run.
type Options struct {
	// Dir is the suite directory (searched recursively for task.json).
	Dir string
	// ReportPath is the JSON report. Empty disables the file.
	ReportPath string
	// MarkdownPath is the human-readable report. Empty disables it.
	MarkdownPath string
	// Parallel bounds concurrent task runs. The default is 1.
	Parallel int
	// Repeats overrides each task's repeat count when positive.
	Repeats int
	// Filter keeps tasks whose id, name, suite, domain or tags contain
	// the string.
	Filter string
	// KeepWorkspace leaves each run's temporary workspace on disk.
	KeepWorkspace bool
	// HarnessPath is the binary to run. It defaults to the current
	// executable.
	HarnessPath string
	// HarnessVersion is copied into the report.
	HarnessVersion string
	// ExtraArgs are passed to every child run before the prompt. A pack
	// suite uses this for its activation flag.
	ExtraArgs []string
	// Env adds environment variables to every child run.
	Env []string
	// UseUserConfig keeps the user's ~/.harness/config.json. The
	// default isolates each run with a temporary config that allows
	// tools and keeps the built-in deny rules.
	UseUserConfig bool
	// Verify enables auto-detected verification in the isolated child
	// config, so the suite measures the verification loop even when the
	// task profile does not mention it.
	Verify bool
	// JudgeModel is the model used by judge checks that name neither
	// their own model nor a task model. The harness fills it from
	// routing.utility_model, so judging does not burn the primary model
	// by default.
	JudgeModel string
	// ModelAllowlist is the deployment's model allowlist
	// (config's model_allowlist). The judge provider is guarded with it,
	// and the isolated child config carries it, so an eval run cannot
	// call a model the deployment forbids: not the judge's
	// check.Model/task.Model, and not a child run's -model.
	ModelAllowlist []string
	// Out receives progress lines. It defaults to stderr.
	Out io.Writer
	// TraceMode says which runs keep their event stream on disk:
	// TraceFailed (the default when empty), TraceAll or TraceNone. A kept
	// stream is what `harness skill draft --from-report` reads.
	TraceMode TraceMode
	// TraceDir is where the streams are written, one <run_id>.jsonl per
	// run. Empty means <dir of ReportPath>/traces; with no ReportPath
	// either, nothing is written, because there is no report to find
	// them from.
	TraceDir string
	// TraceBase is the directory trace paths in the report are relative
	// to. Empty means the directory of ReportPath. A matrix sets both
	// TraceDir and TraceBase for its suites, whose own ReportPath is
	// empty.
	TraceBase string
}

// CheckResult is one assertion's outcome.
type CheckResult struct {
	Type   string `json:"type"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail,omitempty"`
}

// RunResult is one repetition of one task.
//
// RunID names the repetition: a workflow run writes its state under it, and a
// later pass (a skill draft) uses it to point back at the run that failed. It
// is optional because reports written before the field existed have none.
type RunResult struct {
	TaskID     string        `json:"task_id"`
	TaskName   string        `json:"task_name,omitempty"`
	Suite      string        `json:"suite,omitempty"`
	Domain     string        `json:"domain,omitempty"`
	Model      string        `json:"model,omitempty"`
	Repeat     int           `json:"repeat"`
	RunID      string        `json:"run_id,omitempty"`
	Success    bool          `json:"success"`
	ExitCode   int           `json:"exit_code"`
	TimedOut   bool          `json:"timed_out,omitempty"`
	Settled    bool          `json:"settled"`
	Aborted    bool          `json:"aborted,omitempty"`
	OverBudget bool          `json:"over_budget,omitempty"`
	Checks     []CheckResult `json:"checks,omitempty"`
	Turns      int           `json:"turns"`
	ToolCalls  int           `json:"tool_calls"`
	ToolErrors int           `json:"tool_errors,omitempty"`
	// TodoUpdates counts todo_update events. A run with at least one
	// update used the task plan.
	TodoUpdates int `json:"todo_updates,omitempty"`
	// VerificationRuns counts completed verification rounds and
	// VerificationFailures counts the failed ones. Verified says the
	// last round passed; it is meaningful when VerificationRuns > 0.
	VerificationRuns     int  `json:"verification_runs,omitempty"`
	VerificationFailures int  `json:"verification_failures,omitempty"`
	Verified             bool `json:"verified,omitempty"`
	// StopReason is the harness run's final reason: completed,
	// max_turns, budget, loop, stalled, aborted or error.
	StopReason string `json:"stop_reason,omitempty"`
	// GuardReminders and GuardStops count guard_triggered events. A
	// stopped run is not automatically a failed task: the checks still
	// decide success, but the stop is visible in the report.
	GuardReminders    int       `json:"guard_reminders,omitempty"`
	GuardStops        int       `json:"guard_stops,omitempty"`
	Retries           int       `json:"retries,omitempty"`
	Fallbacks         int       `json:"fallbacks,omitempty"`
	FallbackModels    []string  `json:"fallback_models,omitempty"`
	Compaction        int       `json:"compactions,omitempty"`
	Usage             llm.Usage `json:"usage"`
	CostUSD           float64   `json:"cost_usd,omitempty"`
	CostKnown         bool      `json:"cost_known"`
	CacheHitRate      float64   `json:"cache_hit_rate"`
	CacheSavingsUSD   float64   `json:"cache_savings_usd,omitempty"`
	CacheSavingsKnown bool      `json:"cache_savings_known,omitempty"`
	DurationMS        int64     `json:"duration_ms"`
	Workspace         string    `json:"workspace,omitempty"`
	// TracePath is the run's event stream, relative to the report's
	// directory (absolute when the report has none). Optional: empty when
	// the run's trace was not kept, and absent from older reports.
	TracePath string `json:"trace_path,omitempty"`
	Error     string `json:"error,omitempty"`
	Stderr    string `json:"stderr,omitempty"`
}

// TaskSummary aggregates the repetitions of one task.
type TaskSummary struct {
	TaskID   string  `json:"task_id"`
	TaskName string  `json:"task_name,omitempty"`
	Suite    string  `json:"suite,omitempty"`
	Domain   string  `json:"domain,omitempty"`
	Runs     int     `json:"runs"`
	Passed   int     `json:"passed"`
	Failed   int     `json:"failed"`
	PassRate float64 `json:"pass_rate"`
	// FailedRunIDs lists the run ids of the failed repetitions, in repeat
	// order. It is what makes a failing task traceable: a downstream tool
	// can name the exact runs to look at instead of the whole task. Optional
	// and empty when every repetition passed, or in reports written before
	// the field existed.
	FailedRunIDs []string `json:"failed_run_ids,omitempty"`
	// FailedTraces maps a failed run id to its kept event stream, with the
	// same relative path as RunResult.TracePath. A matrix report carries no
	// runs[], so this is where its traces are named. Optional.
	FailedTraces map[string]string `json:"failed_traces,omitempty"`
	// HeldOut marks a task that is reported separately from the gate.
	HeldOut          bool    `json:"held_out,omitempty"`
	AvgTurns         float64 `json:"avg_turns"`
	AvgCostUSD       float64 `json:"avg_cost_usd,omitempty"`
	AvgDuration      int64   `json:"avg_duration_ms"`
	TotalCostUSD     float64 `json:"total_cost_usd,omitempty"`
	InputTokens      int     `json:"input_tokens,omitempty"`
	OutputTokens     int     `json:"output_tokens,omitempty"`
	CacheReadTokens  int     `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int     `json:"cache_write_tokens,omitempty"`
	CacheHitRate     float64 `json:"cache_hit_rate"`
	CacheSavingsUSD  float64 `json:"cache_savings_usd,omitempty"`
	TodoUpdates      int     `json:"todo_updates,omitempty"`
	PlannedRuns      int     `json:"planned_runs,omitempty"`

	VerificationRuns     int `json:"verification_runs,omitempty"`
	VerificationFailures int `json:"verification_failures,omitempty"`
	VerifiedRuns         int `json:"verified_runs,omitempty"`

	GuardReminders int `json:"guard_reminders,omitempty"`
	GuardStops     int `json:"guard_stops,omitempty"`
	StoppedRuns    int `json:"stopped_runs,omitempty"`
}

// Summary aggregates the whole suite.
type Summary struct {
	Tasks                 int     `json:"tasks"`
	Runs                  int     `json:"runs"`
	Passed                int     `json:"passed"`
	Failed                int     `json:"failed"`
	PassRate              float64 `json:"pass_rate"`
	TimedOut              int     `json:"timed_out"`
	CostKnownRuns         int     `json:"cost_known_runs"`
	UnknownCostRuns       int     `json:"unknown_cost_runs"`
	TotalCostUSD          float64 `json:"total_cost_usd,omitempty"`
	InputTokens           int     `json:"input_tokens,omitempty"`
	OutputTokens          int     `json:"output_tokens,omitempty"`
	CacheReadTokens       int     `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens      int     `json:"cache_write_tokens,omitempty"`
	CacheHitRate          float64 `json:"cache_hit_rate"`
	CacheSavingsUSD       float64 `json:"cache_savings_usd,omitempty"`
	CacheSavingsKnownRuns int     `json:"cache_savings_known_runs,omitempty"`
	AvgDurationMS         int64   `json:"avg_duration_ms"`
	TodoUpdates           int     `json:"todo_updates,omitempty"`
	PlannedRuns           int     `json:"planned_runs,omitempty"`

	VerificationRuns     int `json:"verification_runs,omitempty"`
	VerificationFailures int `json:"verification_failures,omitempty"`
	VerifiedRuns         int `json:"verified_runs,omitempty"`

	GuardReminders int `json:"guard_reminders,omitempty"`
	GuardStops     int `json:"guard_stops,omitempty"`
	StoppedRuns    int `json:"stopped_runs,omitempty"`
}

// Report is the complete result of a suite run.
type Report struct {
	SchemaVersion  string        `json:"schema_version"`
	GeneratedAt    string        `json:"generated_at"`
	HarnessVersion string        `json:"harness_version,omitempty"`
	SuiteDir       string        `json:"suite_dir"`
	Summary        Summary       `json:"summary"`
	Tasks          []TaskSummary `json:"tasks"`
	Runs           []RunResult   `json:"runs"`
}

type runner struct {
	opts Options
	out  io.Writer
	mu   sync.Mutex
	// traces writes kept event streams; nil when none are kept.
	traces *traceWriter
}

// RunSuite discovers, runs and reports a suite.
func RunSuite(ctx context.Context, opts Options) (*Report, error) {
	if opts.Dir == "" {
		return nil, fmt.Errorf("eval: suite directory is required")
	}
	if opts.Parallel <= 0 {
		opts.Parallel = 1
	}
	if opts.Out == nil {
		opts.Out = os.Stderr
	}
	if opts.HarnessPath == "" {
		exe, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("eval: locate harness binary: %w", err)
		}
		opts.HarnessPath = exe
	}
	if !filepath.IsAbs(opts.HarnessPath) {
		absolute, err := filepath.Abs(opts.HarnessPath)
		if err != nil {
			return nil, fmt.Errorf("eval: harness path: %w", err)
		}
		opts.HarnessPath = absolute
	}

	tasks, err := Discover(opts.Dir)
	if err != nil {
		return nil, err
	}
	selected := make([]Task, 0, len(tasks))
	for _, task := range tasks {
		if task.Match(opts.Filter) {
			selected = append(selected, task)
		}
	}
	if len(selected) == 0 {
		return nil, fmt.Errorf("eval: filter %q matched no tasks", opts.Filter)
	}

	type job struct {
		task   Task
		repeat int
	}
	var jobs []job
	for _, task := range selected {
		repeats := task.Repeats
		if opts.Repeats > 0 {
			repeats = opts.Repeats
		}
		if repeats <= 0 {
			repeats = 1
		}
		for i := 1; i <= repeats; i++ {
			jobs = append(jobs, job{task: task, repeat: i})
		}
	}

	traces, err := newTraceWriter(opts)
	if err != nil {
		return nil, err
	}
	r := &runner{opts: opts, out: opts.Out, traces: traces}
	results := make([]RunResult, len(jobs))
	semaphore := make(chan struct{}, opts.Parallel)
	var wait sync.WaitGroup
	for i := range jobs {
		index := i
		wait.Add(1)
		go func() {
			defer wait.Done()
			select {
			case semaphore <- struct{}{}:
				defer func() { <-semaphore }()
			case <-ctx.Done():
				results[index] = RunResult{
					TaskID: jobs[index].task.ID,
					Repeat: jobs[index].repeat,
					Error:  ctx.Err().Error(),
				}
				return
			}
			results[index] = r.runOne(ctx, jobs[index].task, jobs[index].repeat)
			r.progress(results[index], index+1, len(jobs))
		}()
	}
	wait.Wait()

	report := buildReport(selected, results, opts)
	if err := writeReport(report, opts.ReportPath, opts.MarkdownPath); err != nil {
		return report, err
	}
	return report, nil
}

func (r *runner) progress(result RunResult, done, total int) {
	status := "FAIL"
	if result.Success {
		status = "PASS"
	}
	cost := "cost n/a"
	if result.CostKnown {
		cost = fmt.Sprintf("$%.4f", result.CostUSD)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	fmt.Fprintf(r.out, "[eval] %-30s %d/%d %s %5.1fs %s\n",
		result.TaskID, done, total, status, float64(result.DurationMS)/1000, cost)
}

func (r *runner) runOne(ctx context.Context, task Task, repeat int) (result RunResult) {
	started := time.Now()
	result = RunResult{
		TaskID:   task.ID,
		TaskName: task.Name,
		Suite:    task.Suite,
		Domain:   task.Domain,
		Repeat:   repeat,
		RunID:    evalRunID(task.ID, repeat),
	}
	defer func() {
		result.DurationMS = time.Since(started).Milliseconds()
	}()

	base, workspace, err := r.prepareWorkspace(task)
	if err != nil {
		result.Error = err.Error()
		return result
	}
	if r.opts.KeepWorkspace {
		result.Workspace = workspace
	} else {
		defer os.RemoveAll(base)
	}

	if err := runSetup(ctx, workspace, task.Setup); err != nil {
		result.Error = err.Error()
		return result
	}

	env := append([]string{}, r.opts.Env...)
	sessionDir := filepath.Join(base, "sessions")
	if err := os.MkdirAll(sessionDir, 0o700); err != nil {
		result.Error = fmt.Sprintf("create session dir: %v", err)
		return result
	}
	env = append(env, "HARNESS_SESSION_DIR="+sessionDir)
	if !r.opts.UseUserConfig {
		configPath := filepath.Join(base, "harness-config.json")
		data, err := isolatedConfigJSON(r.opts.Verify, r.opts.ModelAllowlist)
		if err != nil {
			result.Error = fmt.Sprintf("build isolated config: %v", err)
			return result
		}
		if err := os.WriteFile(configPath, data, 0o600); err != nil {
			result.Error = fmt.Sprintf("write isolated config: %v", err)
			return result
		}
		env = append(env, "HARNESS_CONFIG="+configPath)
	}

	// A workflow task runs the definition, not a prompt: the steps and
	// gates are the task, and the model only fills the agent steps inside.
	var args []string
	if strings.TrimSpace(task.Workflow) != "" {
		definition := task.Workflow
		if !filepath.IsAbs(definition) {
			definition = filepath.Join(task.Dir, definition)
		}
		args = []string{"workflow", "run", definition,
			"-dir", filepath.Join(base, "workflow-state"),
			"-run-id", result.RunID,
			"-workdir", workspace,
			"-yes", "-quiet", "-json"}
		if task.Limits.TimeoutSeconds > 0 {
			args = append(args, "-max-parallel", "1")
		}
		args = append(args, r.opts.ExtraArgs...)
	} else {
		args = []string{"--mode", "json", "-quiet"}
	}
	if task.Model != "" {
		args = append(args, "-model", task.Model)
	}
	if task.Provider != "" {
		args = append(args, "-provider", task.Provider)
	}
	if task.BaseURL != "" {
		args = append(args, "-base-url", task.BaseURL)
	}
	if task.Profile != "" {
		args = append(args, "-profile", task.Profile)
	}
	args = append(args, r.opts.ExtraArgs...)
	if strings.TrimSpace(task.Workflow) == "" {
		if task.Limits.MaxTurns > 0 {
			args = append(args, "-max-turns", strconv.Itoa(task.Limits.MaxTurns))
		}
		args = append(args, "--", task.Prompt)
	}

	runCtx, cancel := context.WithTimeout(ctx, time.Duration(task.Timeout())*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, r.opts.HarnessPath, args...)
	cmd.Dir = workspace
	cmd.Env = mergeEnv(os.Environ(), env)
	stdout := &cappedBuffer{max: 64 << 20}
	stderr := &cappedBuffer{max: 4 << 20}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	runErr := cmd.Run()
	result.ExitCode = 0
	if runErr != nil {
		var exitErr *exec.ExitError
		switch {
		case errors.As(runErr, &exitErr):
			result.ExitCode = exitErr.ExitCode()
		case runCtx.Err() == context.DeadlineExceeded:
			result.ExitCode = -1
			result.TimedOut = true
		case ctx.Err() != nil:
			result.ExitCode = -1
			result.Error = ctx.Err().Error()
		default:
			result.ExitCode = -1
			result.Error = runErr.Error()
		}
	}
	if runCtx.Err() == context.DeadlineExceeded {
		result.TimedOut = true
	}
	if stdout.Truncated() {
		result.Error = joinError(result.Error, "stdout exceeded the capture limit")
	}
	result.Stderr = truncate(stderr.String(), 4000)

	stats := parseStream(stdout.Bytes())
	result.Settled = stats.Settled
	result.Aborted = stats.Aborted
	result.Turns = stats.Turns
	result.ToolCalls = stats.ToolCalls
	result.ToolErrors = stats.ToolErrors
	result.TodoUpdates = stats.TodoUpdates
	result.VerificationRuns = stats.VerificationRuns
	result.VerificationFailures = stats.VerificationFailures
	result.Verified = stats.Verified
	result.StopReason = stats.StopReason
	result.GuardReminders = stats.GuardReminders
	result.GuardStops = stats.GuardStops
	result.Retries = stats.Retries
	result.Fallbacks = stats.Fallbacks
	result.FallbackModels = stats.FallbackModels
	result.Compaction = stats.Compactions
	result.Usage = stats.Usage
	result.CacheHitRate = stats.Usage.CacheHitRate()

	model := task.Model
	if model == "" {
		model = stats.Model
	}
	result.Model = model
	if model != "" {
		if cost, known := stats.Usage.CostUSD(model); known {
			result.CostUSD = cost
			result.CostKnown = true
			if task.Limits.MaxUSD > 0 && cost > task.Limits.MaxUSD {
				result.OverBudget = true
			}
		}
		if stats.Usage.CacheReadTokens > 0 || stats.Usage.CacheWriteTokens > 0 {
			if savings, known := stats.Usage.CacheSavingsUSD(model); known {
				result.CacheSavingsUSD = savings
				result.CacheSavingsKnown = true
			}
		}
	}

	result.Checks = runChecks(ctx, task, workspace, stats.FinalText, r.opts.JudgeModel, r.opts.ModelAllowlist)
	checksPassed := true
	for _, check := range result.Checks {
		if !check.Passed {
			checksPassed = false
			break
		}
	}
	result.Success = result.ExitCode == 0 && !result.TimedOut && stats.Settled && !stats.Aborted &&
		checksPassed && result.Error == ""
	if stats.Malformed > 0 {
		result.Error = joinError(result.Error, fmt.Sprintf("%d malformed JSON record(s) on stdout", stats.Malformed))
		result.Success = false
	}
	// A workflow task's stdout is the workflow's step events, not an agent
	// event stream, so there is no trace of the agent to keep here.
	if strings.TrimSpace(task.Workflow) == "" {
		r.keepTrace(&result, stdout.Bytes())
	}
	return result
}

func (r *runner) prepareWorkspace(task Task) (base, workspace string, err error) {
	base, err = os.MkdirTemp("", "harness-eval-")
	if err != nil {
		return "", "", fmt.Errorf("create workspace: %w", err)
	}
	workspace = filepath.Join(base, "workspace")
	source := task.WorkspacePath()
	info, statErr := os.Stat(source)
	switch {
	case statErr == nil && info.IsDir():
		if err := copyTree(source, workspace); err != nil {
			os.RemoveAll(base)
			return "", "", err
		}
	case statErr == nil:
		os.RemoveAll(base)
		return "", "", fmt.Errorf("workspace %s is not a directory", source)
	case os.IsNotExist(statErr):
		if err := os.MkdirAll(workspace, 0o755); err != nil {
			os.RemoveAll(base)
			return "", "", err
		}
	default:
		os.RemoveAll(base)
		return "", "", statErr
	}
	return base, workspace, nil
}

func runSetup(ctx context.Context, workspace string, commands []string) error {
	for _, command := range commands {
		setupCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		cmd := exec.CommandContext(setupCtx, "bash", "-c", command)
		cmd.Dir = workspace
		cmd.Env = os.Environ()
		output, err := cmd.CombinedOutput()
		cancel()
		if err != nil {
			return fmt.Errorf("setup %q failed: %v\n%s", command, err, truncate(string(output), 2000))
		}
	}
	return nil
}

func copyTree(source, destination string) error {
	return filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		target := filepath.Join(destination, relative)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("fixture contains a symlink: %s", path)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		mode := info.Mode().Perm()
		if mode == 0 {
			mode = 0o644
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return os.WriteFile(target, data, mode)
	})
}

type streamStats struct {
	Header               bool
	Settled              bool
	Aborted              bool
	Turns                int
	ToolCalls            int
	ToolErrors           int
	TodoUpdates          int
	VerificationRuns     int
	VerificationFailures int
	Verified             bool
	StopReason           string
	GuardReminders       int
	GuardStops           int
	Retries              int
	Fallbacks            int
	FallbackModels       []string
	Compactions          int
	Malformed            int
	Events               int
	Usage                llm.Usage
	Model                string
	FinalText            string
}

func parseStream(data []byte) streamStats {
	var stats streamStats
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var record jsonout.Record
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			stats.Malformed++
			continue
		}
		stats.Events++
		switch record.Type {
		case "session":
			stats.Header = true
		case "turn_end":
			stats.Turns++
		case "tool_execution_start":
			if record.ToolCall != nil {
				stats.ToolCalls++
			}
		case "tool_execution_end":
			if record.ToolResult != nil && record.ToolResult.IsError {
				stats.ToolErrors++
			}
		case "todo_update":
			stats.TodoUpdates++
		case "verification":
			if record.Verification != nil && record.Verification.Phase == verify.PhaseEnd {
				stats.VerificationRuns++
				stats.Verified = record.Verification.Passed
				if !record.Verification.Passed {
					stats.VerificationFailures++
				}
			}
		case "guard_triggered":
			if record.Guard != nil {
				if record.Guard.Action == "stop" {
					stats.GuardStops++
				} else {
					stats.GuardReminders++
				}
			}
		case "retry":
			stats.Retries++
		case "fallback":
			if record.Fallback != nil && !record.Fallback.Skipped && record.Fallback.To != "" {
				stats.Fallbacks++
				if !containsString(stats.FallbackModels, record.Fallback.To) {
					stats.FallbackModels = append(stats.FallbackModels, record.Fallback.To)
				}
			}
		case "session_compact":
			stats.Compactions++
		case "agent_end":
			if record.Usage != nil {
				stats.Usage.Add(llm.Usage{
					InputTokens:      record.Usage.InputTokens,
					OutputTokens:     record.Usage.OutputTokens,
					CacheReadTokens:  record.Usage.CacheReadTokens,
					CacheWriteTokens: record.Usage.CacheWriteTokens,
				})
			}
		case "run_finished":
			// A workflow task's terminal record. The harness's own settle
			// event does not exist in that mode, and "no more work is
			// coming" is exactly what this means.
			// A cancelled workflow exits non-zero, which the runner already
			// treats as a failure; the stream only needs the settled flag.
			stats.Settled = true
		case "agent_settled":
			stats.Settled = true
			stats.Aborted = record.Aborted
			stats.StopReason = record.StopReason
		case "message_end":
			if record.Message != nil && record.Message.Role == "assistant" && record.Message.Content != "" {
				stats.FinalText = record.Message.Content
			}
		case "request_start":
			if record.Request != nil && record.Request.Model != "" {
				stats.Model = record.Request.Model
			}
		}
	}
	if scanner.Err() != nil {
		stats.Malformed++
	}
	return stats
}

// isolatedConfigJSON is the configuration an eval child runs with.
//
// The default action alone is not enough: the built-in rules ask before
// shell commands and file writes, and a one-shot child has nobody to
// answer, so every mutating tool call would be blocked. The explicit
// allow rules come before those built-ins and let the agent act; the
// built-in deny rules are evaluated first regardless, so the safety
// floor still bounds the run.
func isolatedConfigJSON(verifyChecks bool, allowlist []string) ([]byte, error) {
	var verification *config.VerificationConfig
	if verifyChecks {
		verification = &config.VerificationConfig{AutoDetect: true}
	}
	cfg := struct {
		Permissions               *perm.Set                  `json:"permissions"`
		Telemetry                 bool                       `json:"telemetry"`
		Verification              *config.VerificationConfig `json:"verification,omitempty"`
		ModelAllowlist            []string                   `json:"model_allowlist,omitempty"`
		MaxRetries                int                        `json:"max_retries,omitempty"`
		RetryMaxDelayMs           int                        `json:"retry_max_delay_ms,omitempty"`
		RateLimitRetries          int                        `json:"rate_limit_retries,omitempty"`
		RateLimitRetryBaseDelayMs int                        `json:"rate_limit_retry_base_delay_ms,omitempty"`
		RateLimitRetryBudgetMs    int                        `json:"rate_limit_retry_budget_ms,omitempty"`
	}{
		Permissions: &perm.Set{
			Default: perm.ActionAllow,
			Rules: []perm.Rule{
				{Name: "eval: shell commands", Tools: []string{"bash"}, Action: perm.ActionAllow},
				{Name: "eval: file writes", Tools: []string{"write", "edit"}, Action: perm.ActionAllow},
				{Name: "eval: git commands", Tools: []string{"git"}, Action: perm.ActionAllow},
				{Name: "eval: workspace checkpoints", Tools: []string{"checkpoint"}, Action: perm.ActionAllow},
			},
		},
		Verification:   verification,
		ModelAllowlist: allowlist,
		// A real model behind a real gateway throttles per minute and per
		// concurrency slot. An eval run that dies of one 429 is not a
		// failed task, so the isolated child gets a longer retry budget
		// than an interactive session: up to 8 throttled retries starting
		// at 5s, with a 5-minute ceiling on waiting for one request.
		MaxRetries:                3,
		RetryMaxDelayMs:           60000,
		RateLimitRetries:          8,
		RateLimitRetryBaseDelayMs: 5000,
		RateLimitRetryBudgetMs:    300000,
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func runChecks(ctx context.Context, task Task, workspace, finalText, judgeModel string, allowlist []string) []CheckResult {
	results := make([]CheckResult, 0, len(task.Checks))
	for _, check := range task.Checks {
		results = append(results, runCheck(ctx, task, check, workspace, finalText, judgeModel, allowlist))
	}
	return results
}

func runCheck(ctx context.Context, task Task, check Check, workspace, finalText, judgeModel string, allowlist []string) CheckResult {
	switch check.Type {
	case "command":
		return runCommandCheck(ctx, workspace, check)
	case "file_exists":
		path, err := safePath(workspace, check.Path)
		if err != nil {
			return CheckResult{Type: check.Type, Detail: err.Error()}
		}
		info, err := os.Stat(path)
		if err != nil {
			return CheckResult{Type: check.Type, Detail: fmt.Sprintf("%s: %v", check.Path, err)}
		}
		if info.IsDir() {
			return CheckResult{Type: check.Type, Detail: check.Path + " is a directory"}
		}
		return CheckResult{Type: check.Type, Passed: true, Detail: check.Path + " exists"}
	case "file_contains", "file_not_contains":
		return runFileMatchCheck(workspace, check)
	case "judge":
		return runJudgeCheck(ctx, task, check, finalText, judgeModel, allowlist)
	default:
		return CheckResult{Type: check.Type, Detail: "unknown check type"}
	}
}

func runCommandCheck(ctx context.Context, workspace string, check Check) CheckResult {
	expect := 0
	if check.ExpectExit != nil {
		expect = *check.ExpectExit
	}
	timeout := check.TimeoutSeconds
	if timeout <= 0 {
		timeout = 120
	}
	commandCtx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(commandCtx, "bash", "-c", check.Command)
	cmd.Dir = workspace
	cmd.Env = os.Environ()
	output, err := cmd.CombinedOutput()
	exit := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exit = exitErr.ExitCode()
		} else {
			exit = -1
		}
		if commandCtx.Err() == context.DeadlineExceeded {
			exit = -1
		}
	}
	detail := fmt.Sprintf("exit %d (want %d)", exit, expect)
	if exit != expect {
		detail += ": " + truncate(string(output), 1200)
		return CheckResult{Type: check.Type, Detail: detail}
	}
	if check.Pattern != "" {
		pattern, err := regexp.Compile(check.Pattern)
		if err != nil {
			return CheckResult{Type: check.Type, Detail: "invalid pattern: " + err.Error()}
		}
		if !pattern.Match(output) {
			return CheckResult{Type: check.Type, Detail: fmt.Sprintf("output did not match %q: %s", check.Pattern, truncate(string(output), 1200))}
		}
		detail += fmt.Sprintf("; output matched %q", check.Pattern)
	}
	return CheckResult{Type: check.Type, Passed: true, Detail: detail}
}

func runFileMatchCheck(workspace string, check Check) CheckResult {
	path, err := safePath(workspace, check.Path)
	if err != nil {
		return CheckResult{Type: check.Type, Detail: err.Error()}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return CheckResult{Type: check.Type, Detail: fmt.Sprintf("%s: %v", check.Path, err)}
	}
	pattern, err := regexp.Compile(check.Pattern)
	if err != nil {
		return CheckResult{Type: check.Type, Detail: "invalid pattern: " + err.Error()}
	}
	matched := pattern.Match(data)
	want := check.Type == "file_contains"
	if matched != want {
		if want {
			return CheckResult{Type: check.Type, Detail: fmt.Sprintf("%s did not match %q", check.Path, check.Pattern)}
		}
		return CheckResult{Type: check.Type, Detail: fmt.Sprintf("%s unexpectedly matched %q", check.Path, check.Pattern)}
	}
	return CheckResult{Type: check.Type, Passed: true, Detail: fmt.Sprintf("%s %s %q", check.Path, map[bool]string{true: "matches", false: "does not match"}[want], check.Pattern)}
}

// judgeModelFor picks the judge model. An explicit check model wins, then
// the task's model; the routing utility model is the fallback so an
// unspecified judge does not silently spend the primary model.
func judgeModelFor(checkModel, taskModel, utilityModel string) string {
	if checkModel != "" {
		return checkModel
	}
	if taskModel != "" {
		return taskModel
	}
	return strings.TrimSpace(utilityModel)
}

func runJudgeCheck(ctx context.Context, task Task, check Check, finalText, judgeModel string, allowlist []string) CheckResult {
	model := judgeModelFor(check.Model, task.Model, judgeModel)
	protocol := task.Provider
	if check.Model == "" && task.Model == "" {
		// The utility model may live on another provider than the task's
		// primary, so its protocol comes from the model ID.
		protocol = ""
	}
	if model == "" {
		return CheckResult{Type: check.Type, Detail: "judge check needs a model (check.model, task.model or routing.utility_model)"}
	}
	// check.Model and task.Model are suite input, so the deployment
	// allowlist bounds the judge too. The refusal is reported here, by
	// name, before a provider is built or a request is attempted.
	if !llm.AllowsModel(allowlist, model) {
		return CheckResult{Type: check.Type, Detail: fmt.Sprintf("judge model %q is not in the allowlist (allowed: %s)",
			model, strings.Join(allowlist, ", "))}
	}
	switch protocol {
	case "openai", "anthropic", "gemini":
	default:
		protocol = llm.GuessProvider(model)
	}
	provider, err := llm.NewProvider(protocol, task.BaseURL, "")
	if err != nil {
		return CheckResult{Type: check.Type, Detail: "judge provider: " + err.Error()}
	}
	// This provider is built outside the runtime registry, so it gets the
	// same guard by hand: the judge path must not be the one place a
	// forbidden model can still be called.
	provider = llm.NewGuarded(provider, allowlist)

	system := "You are a strict grader for an agent evaluation. " +
		"Decide whether the agent's final answer satisfies the rubric."
	user := fmt.Sprintf("Task prompt:\n%s\n\nRubric:\n%s\n\nAgent final answer:\n%s\n",
		task.Prompt, check.Rubric, truncate(finalText, 8000))
	judgeCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	// The verdict is structured output rather than "please reply with
	// JSON": the provider constrains it where it can, and CompleteJSON
	// repairs one malformed answer before the check fails.
	schema := &llm.ResponseSchema{
		Name: "judge_verdict",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"pass":   map[string]any{"type": "boolean", "description": "true when the answer satisfies the rubric"},
				"reason": map[string]any{"type": "string", "description": "one sentence explaining the verdict"},
			},
			"required":             []string{"pass", "reason"},
			"additionalProperties": false,
		},
	}
	var verdict struct {
		Pass   bool   `json:"pass"`
		Reason string `json:"reason"`
	}
	if _, err := llm.CompleteJSON(judgeCtx, provider, llm.ChatRequest{
		Model:     model,
		System:    system,
		Messages:  []llm.Message{{Role: llm.RoleUser, Content: user}},
		MaxTokens: 512,
	}, schema, &verdict); err != nil {
		return CheckResult{Type: check.Type, Detail: "judge: " + err.Error()}
	}
	reason := strings.TrimSpace(verdict.Reason)
	if reason == "" {
		reason = "judge returned no reason"
	}
	return CheckResult{Type: check.Type, Passed: verdict.Pass, Detail: reason}
}

func safePath(root, name string) (string, error) {
	if strings.TrimSpace(name) == "" {
		return "", fmt.Errorf("path is required")
	}
	if filepath.IsAbs(name) {
		return "", fmt.Errorf("path must be relative: %s", name)
	}
	clean := filepath.Clean(name)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes the workspace: %s", name)
	}
	full := filepath.Join(root, clean)
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		realRoot = root
	}
	if real, err := filepath.EvalSymlinks(full); err == nil {
		relative, err := filepath.Rel(realRoot, real)
		if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("path escapes the workspace: %s", name)
		}
	}
	return full, nil
}

func mergeEnv(base, extra []string) []string {
	keys := map[string]bool{}
	for _, item := range extra {
		if index := strings.IndexByte(item, '='); index > 0 {
			keys[item[:index]] = true
		}
	}
	merged := make([]string, 0, len(base)+len(extra))
	for _, item := range base {
		if index := strings.IndexByte(item, '='); index > 0 && keys[item[:index]] {
			continue
		}
		merged = append(merged, item)
	}
	return append(merged, extra...)
}

func joinError(existing, addition string) string {
	if existing == "" {
		return addition
	}
	return existing + "; " + addition
}

func truncate(text string, limit int) string {
	if limit <= 0 || len(text) <= limit {
		return text
	}
	return text[:limit] + "\n[truncated]"
}

type cappedBuffer struct {
	buffer    bytes.Buffer
	max       int
	truncated bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	remaining := b.max - b.buffer.Len()
	if remaining <= 0 {
		b.truncated = true
		return len(p), nil
	}
	if len(p) > remaining {
		b.truncated = true
		_, _ = b.buffer.Write(p[:remaining])
		return len(p), nil
	}
	return b.buffer.Write(p)
}

func (b *cappedBuffer) Bytes() []byte   { return b.buffer.Bytes() }
func (b *cappedBuffer) String() string  { return b.buffer.String() }
func (b *cappedBuffer) Truncated() bool { return b.truncated }

func buildReport(tasks []Task, results []RunResult, opts Options) *Report {
	// The task file says whether it is held out; a run result does not.
	heldOut := make(map[string]bool, len(tasks))
	for _, task := range tasks {
		heldOut[task.ID] = task.HeldOut
	}
	report := &Report{
		SchemaVersion:  SchemaVersion,
		GeneratedAt:    time.Now().UTC().Format(time.RFC3339),
		HarnessVersion: opts.HarnessVersion,
		SuiteDir:       opts.Dir,
		Runs:           results,
	}
	byTask := map[string]*TaskSummary{}
	var totalDuration int64
	for _, result := range results {
		summary, ok := byTask[result.TaskID]
		if !ok {
			summary = &TaskSummary{
				TaskID:   result.TaskID,
				TaskName: result.TaskName,
				Suite:    result.Suite,
				Domain:   result.Domain,
				HeldOut:  heldOut[result.TaskID],
			}
			byTask[result.TaskID] = summary
		}
		summary.Runs++
		if result.Success {
			summary.Passed++
			report.Summary.Passed++
		} else {
			summary.Failed++
			report.Summary.Failed++
			// Keep the run ids of the failed repetitions so a report reader
			// can name the exact runs, not just the task.
			if result.RunID != "" {
				summary.FailedRunIDs = append(summary.FailedRunIDs, result.RunID)
				if result.TracePath != "" {
					if summary.FailedTraces == nil {
						summary.FailedTraces = map[string]string{}
					}
					summary.FailedTraces[result.RunID] = result.TracePath
				}
			}
		}
		if result.TimedOut {
			report.Summary.TimedOut++
		}
		summary.AvgTurns += float64(result.Turns)
		summary.AvgDuration += result.DurationMS
		summary.TodoUpdates += result.TodoUpdates
		report.Summary.TodoUpdates += result.TodoUpdates
		if result.TodoUpdates > 0 {
			summary.PlannedRuns++
			report.Summary.PlannedRuns++
		}
		summary.VerificationRuns += result.VerificationRuns
		summary.VerificationFailures += result.VerificationFailures
		report.Summary.VerificationRuns += result.VerificationRuns
		report.Summary.VerificationFailures += result.VerificationFailures
		if result.Verified {
			summary.VerifiedRuns++
			report.Summary.VerifiedRuns++
		}
		summary.GuardReminders += result.GuardReminders
		summary.GuardStops += result.GuardStops
		report.Summary.GuardReminders += result.GuardReminders
		report.Summary.GuardStops += result.GuardStops
		if result.StopReason == "loop" || result.StopReason == "stalled" {
			summary.StoppedRuns++
			report.Summary.StoppedRuns++
		}
		if result.CostKnown {
			summary.TotalCostUSD += result.CostUSD
			report.Summary.TotalCostUSD += result.CostUSD
			report.Summary.CostKnownRuns++
		} else {
			report.Summary.UnknownCostRuns++
		}
		summary.InputTokens += result.Usage.InputTokens
		summary.OutputTokens += result.Usage.OutputTokens
		summary.CacheReadTokens += result.Usage.CacheReadTokens
		summary.CacheWriteTokens += result.Usage.CacheWriteTokens
		report.Summary.InputTokens += result.Usage.InputTokens
		report.Summary.OutputTokens += result.Usage.OutputTokens
		report.Summary.CacheReadTokens += result.Usage.CacheReadTokens
		report.Summary.CacheWriteTokens += result.Usage.CacheWriteTokens
		summary.CacheSavingsUSD += result.CacheSavingsUSD
		report.Summary.CacheSavingsUSD += result.CacheSavingsUSD
		if result.CacheSavingsKnown {
			report.Summary.CacheSavingsKnownRuns++
		}
		totalDuration += result.DurationMS
	}
	report.Summary.Tasks = len(tasks)
	report.Summary.Runs = len(results)
	if report.Summary.Runs > 0 {
		report.Summary.PassRate = float64(report.Summary.Passed) / float64(report.Summary.Runs)
		report.Summary.AvgDurationMS = totalDuration / int64(report.Summary.Runs)
	}
	report.Summary.CacheHitRate = (llm.Usage{
		InputTokens:      report.Summary.InputTokens,
		CacheReadTokens:  report.Summary.CacheReadTokens,
		CacheWriteTokens: report.Summary.CacheWriteTokens,
	}).CacheHitRate()
	for _, summary := range byTask {
		if summary.Runs > 0 {
			summary.PassRate = float64(summary.Passed) / float64(summary.Runs)
			summary.AvgTurns /= float64(summary.Runs)
			summary.AvgDuration /= int64(summary.Runs)
			summary.AvgCostUSD = summary.TotalCostUSD / float64(summary.Runs)
		}
		summary.CacheHitRate = (llm.Usage{
			InputTokens:      summary.InputTokens,
			CacheReadTokens:  summary.CacheReadTokens,
			CacheWriteTokens: summary.CacheWriteTokens,
		}).CacheHitRate()
		report.Tasks = append(report.Tasks, *summary)
	}
	sort.Slice(report.Tasks, func(i, j int) bool { return report.Tasks[i].TaskID < report.Tasks[j].TaskID })
	sort.Slice(report.Runs, func(i, j int) bool {
		if report.Runs[i].TaskID != report.Runs[j].TaskID {
			return report.Runs[i].TaskID < report.Runs[j].TaskID
		}
		return report.Runs[i].Repeat < report.Runs[j].Repeat
	})
	return report
}

func writeReport(report *Report, jsonPath, markdownPath string) error {
	if jsonPath != "" {
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return fmt.Errorf("eval: encode report: %w", err)
		}
		if err := os.MkdirAll(filepath.Dir(jsonPath), 0o755); err != nil {
			return fmt.Errorf("eval: report directory: %w", err)
		}
		if err := os.WriteFile(jsonPath, append(data, '\n'), 0o644); err != nil {
			return fmt.Errorf("eval: write report: %w", err)
		}
	}
	if markdownPath != "" {
		if err := os.MkdirAll(filepath.Dir(markdownPath), 0o755); err != nil {
			return fmt.Errorf("eval: markdown directory: %w", err)
		}
		if err := os.WriteFile(markdownPath, []byte(markdownReport(report)), 0o644); err != nil {
			return fmt.Errorf("eval: write markdown report: %w", err)
		}
	}
	return nil
}

func markdownReport(report *Report) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "# Eval report\n\n")
	fmt.Fprintf(&builder, "- Generated: %s\n", report.GeneratedAt)
	if report.HarnessVersion != "" {
		fmt.Fprintf(&builder, "- Harness: %s\n", report.HarnessVersion)
	}
	fmt.Fprintf(&builder, "- Suite: `%s`\n", report.SuiteDir)
	fmt.Fprintf(&builder, "- Runs: %d, passed: %d, failed: %d, pass rate: %.0f%%\n",
		report.Summary.Runs, report.Summary.Passed, report.Summary.Failed, report.Summary.PassRate*100)
	if report.Summary.TodoUpdates > 0 {
		fmt.Fprintf(&builder, "- Plan usage: %d run(s) updated a todo list, %d update(s)\n",
			report.Summary.PlannedRuns, report.Summary.TodoUpdates)
	}
	if report.Summary.VerificationRuns > 0 {
		fmt.Fprintf(&builder, "- Verification: %d round(s), %d failure(s), %d run(s) ended verified\n",
			report.Summary.VerificationRuns, report.Summary.VerificationFailures, report.Summary.VerifiedRuns)
	}
	if report.Summary.GuardReminders > 0 || report.Summary.GuardStops > 0 {
		fmt.Fprintf(&builder, "- Guard: %d reminder(s), %d stop(s), %d run(s) stopped for looping or stalling\n",
			report.Summary.GuardReminders, report.Summary.GuardStops, report.Summary.StoppedRuns)
	}
	if report.Summary.CostKnownRuns > 0 {
		fmt.Fprintf(&builder, "- Estimated cost: $%.4f over %d run(s)\n",
			report.Summary.TotalCostUSD, report.Summary.CostKnownRuns)
	}
	if report.Summary.UnknownCostRuns > 0 {
		fmt.Fprintf(&builder, "- %d run(s) had no price for their model\n", report.Summary.UnknownCostRuns)
	}
	if report.Summary.CacheReadTokens > 0 || report.Summary.CacheWriteTokens > 0 {
		savings := "n/a"
		if report.Summary.CacheSavingsKnownRuns > 0 {
			savings = fmt.Sprintf("$%.4f", report.Summary.CacheSavingsUSD)
		}
		fmt.Fprintf(&builder, "- Cache: %d read / %d write token(s), %.1f%% hit rate, estimated saving %s\n",
			report.Summary.CacheReadTokens, report.Summary.CacheWriteTokens,
			report.Summary.CacheHitRate*100, savings)
	}
	fmt.Fprintf(&builder, "\n## Tasks\n\n")
	fmt.Fprintf(&builder, "| Task | Suite | Runs | Passed | Pass rate | Avg turns | Avg time | Avg cost | Cache hit |\n")
	fmt.Fprintf(&builder, "|------|-------|------|--------|-----------|-----------|----------|----------|-----------|\n")
	for _, task := range report.Tasks {
		cost := "n/a"
		if task.TotalCostUSD > 0 {
			cost = fmt.Sprintf("$%.4f", task.AvgCostUSD)
		}
		cache := "n/a"
		if task.CacheReadTokens > 0 || task.CacheWriteTokens > 0 {
			cache = fmt.Sprintf("%.0f%%", task.CacheHitRate*100)
		}
		fmt.Fprintf(&builder, "| `%s` | %s | %d | %d | %.0f%% | %.1f | %.1fs | %s | %s |\n",
			task.TaskID, task.Suite, task.Runs, task.Passed, task.PassRate*100,
			task.AvgTurns, float64(task.AvgDuration)/1000, cost, cache)
	}
	failures := 0
	for _, run := range report.Runs {
		if run.Success {
			continue
		}
		if failures == 0 {
			fmt.Fprintf(&builder, "\n## Failures\n\n")
		}
		failures++
		fmt.Fprintf(&builder, "### `%s` (repeat %d)\n\n", run.TaskID, run.Repeat)
		if run.Error != "" {
			fmt.Fprintf(&builder, "- Error: %s\n", run.Error)
		}
		if run.TimedOut {
			fmt.Fprintf(&builder, "- Timed out\n")
		}
		if !run.Settled {
			fmt.Fprintf(&builder, "- Run did not settle\n")
		}
		if run.Aborted {
			fmt.Fprintf(&builder, "- Run was aborted\n")
		}
		if run.StopReason != "" && run.StopReason != "completed" {
			fmt.Fprintf(&builder, "- Stop reason: %s\n", run.StopReason)
		}
		if run.GuardReminders > 0 || run.GuardStops > 0 {
			fmt.Fprintf(&builder, "- Guard: %d reminder(s), %d stop(s)\n", run.GuardReminders, run.GuardStops)
		}
		if run.VerificationRuns > 0 && !run.Verified {
			fmt.Fprintf(&builder, "- Verification ended failed (%d failure(s))\n", run.VerificationFailures)
		}
		for _, check := range run.Checks {
			if !check.Passed {
				fmt.Fprintf(&builder, "- Check `%s`: %s\n", check.Type, check.Detail)
			}
		}
		if run.Stderr != "" {
			fmt.Fprintf(&builder, "\n```text\n%s\n```\n", run.Stderr)
		}
		fmt.Fprintf(&builder, "\n")
	}
	return builder.String()
}

// nodeID makes a stable per-task, per-repeat identifier.
func nodeID(taskID string, repeat int) string {
	clean := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
			return r
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		}
		return '-'
	}, taskID)
	return fmt.Sprintf("%s-%d", clean, repeat+1)
}

// evalRunID is the run id of one task repetition: the same id a workflow
// task hands to `harness workflow run -run-id`, so a report, a workflow state
// directory and a trace all name the run the same way.
func evalRunID(taskID string, repeat int) string {
	return "eval-" + nodeID(taskID, repeat)
}
