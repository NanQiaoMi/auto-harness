package eval

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
)

// The comparison table's two vocabularies: what a task did in one report,
// and how it moved between two.

// Task status in one report.
const (
	// TaskStatusPass means every repetition passed.
	TaskStatusPass = "pass"
	// TaskStatusFail means at least one repetition failed.
	TaskStatusFail = "fail"
	// TaskStatusAbsent means the task is not in that report at all.
	TaskStatusAbsent = "absent"
	// TaskStatusUnknown means the task is listed but ran zero times, so it
	// has no pass or fail to compare.
	TaskStatusUnknown = "unknown"
)

// Flip is one row's movement between the two reports.
const (
	FlipFixed         = "fixed"
	FlipRegressed     = "regressed"
	FlipStillFailing  = "still_failing"
	FlipStillPassing  = "still_passing"
	FlipAdded         = "added"
	FlipRemoved       = "removed"
	FlipNotComparable = "not_comparable"
)

// TaskFlip is one row of the comparison table.
type TaskFlip struct {
	// Task is the row's key: "<suite>/<task_id>", or the bare task id when
	// neither report names a suite.
	Task string `json:"task"`
	// Suite is the suite (pack) the task belongs to, when known.
	Suite string `json:"suite,omitempty"`
	// HeldOut marks a task that the gate never counts; the comparison still
	// lists it, because a held-out regression is exactly what a public-only
	// improvement hides.
	HeldOut bool `json:"held_out,omitempty"`
	// Before and After are pass, fail, absent or unknown; Flip is the
	// classification of the pair.
	Before string `json:"before"`
	After  string `json:"after"`
	Flip   string `json:"flip"`
	// The repeat counts and pass rates are reported beside the binary
	// verdict: a task that went 1/1 -> 4/5 is "regressed", and the numbers
	// say how far. They are always written, including 0, so "no runs" and
	// "no data" cannot be confused.
	BeforeRuns     int     `json:"before_runs"`
	AfterRuns      int     `json:"after_runs"`
	BeforePassRate float64 `json:"before_pass_rate"`
	AfterPassRate  float64 `json:"after_pass_rate"`
	// The failed run ids come from the report's own run_id fields. They are
	// empty for reports written before those fields existed.
	BeforeFailedRunIDs []string `json:"before_failed_run_ids,omitempty"`
	AfterFailedRunIDs  []string `json:"after_failed_run_ids,omitempty"`
}

// CompareTotals is one side's own summary, as the report stated it.
//
// The numbers are not recomputed: a matrix summary counts public runs only
// (held-out runs are reported beside it), while a single-suite summary counts
// every run. Comparing the files' own verdicts is the point.
type CompareTotals struct {
	Path        string  `json:"path"`
	Format      string  `json:"format"`
	GeneratedAt string  `json:"generated_at,omitempty"`
	Tasks       int     `json:"tasks"`
	Runs        int     `json:"runs"`
	Passed      int     `json:"passed"`
	PassRate    float64 `json:"pass_rate"`
	HeldOutRuns int     `json:"held_out_runs,omitempty"`
	HeldOutRate float64 `json:"held_out_pass_rate,omitempty"`
	CostUSD     float64 `json:"cost_usd,omitempty"`
	// PerTask says whether this side carries per-task detail.
	PerTask bool `json:"per_task"`
}

// CompareSummary counts the table.
type CompareSummary struct {
	// Tasks is the number of rows in per_task.
	Tasks        int `json:"tasks"`
	Fixed        int `json:"fixed"`
	Regressed    int `json:"regressed"`
	StillFailing int `json:"still_failing"`
	StillPassing int `json:"still_passing"`
	// Added and Removed are tasks present on one side only; they are not
	// flips and a gate ignores them.
	Added         int `json:"added,omitempty"`
	Removed       int `json:"removed,omitempty"`
	NotComparable int `json:"not_comparable,omitempty"`
	// RepeatMismatch counts compared tasks whose repeat counts differ. The
	// verdict is still binary (every repetition must pass), so a mismatch
	// does not change the outcome, only the amount of evidence behind it.
	RepeatMismatch int `json:"repeat_mismatch,omitempty"`
}

// CompareGate is the exit-code decision.
type CompareGate struct {
	Passed bool `json:"passed"`
	// Mode is per_task when both reports carried per-task detail, and
	// total_only otherwise.
	Mode string `json:"mode"`
	// Reason explains a failure in one sentence.
	Reason string `json:"reason,omitempty"`
}

// CompareReport is the comparison document.
type CompareReport struct {
	SchemaVersion string        `json:"schema_version"`
	GeneratedAt   string        `json:"generated_at"`
	Before        string        `json:"before"`
	After         string        `json:"after"`
	BeforeTotals  CompareTotals `json:"before_totals"`
	AfterTotals   CompareTotals `json:"after_totals"`
	// PerTask is the flip table. It is null when the reports have no
	// per-task detail: an explicit null plus a notice, never a silent empty
	// list that could be read as "nothing changed".
	PerTask          *[]TaskFlip    `json:"per_task"`
	PerTaskAvailable bool           `json:"per_task_available"`
	Summary          CompareSummary `json:"summary"`
	// Notice explains a degraded comparison.
	Notice string       `json:"notice,omitempty"`
	Gate   *CompareGate `json:"gate,omitempty"`
}

// CompareOptions is one comparison.
type CompareOptions struct {
	Before string
	After  string
	// Gate turns the comparison into a decision. The command maps a failed
	// gate to exit code 1.
	Gate bool
	// Now is injectable for tests.
	Now func() time.Time
}

// Compare reads two reports and classifies every task.
//
// A task counts as passing only when every repetition passed: "mostly
// passing" is not a verdict a gate can use, and a flaky task that fails one
// repeat in five did not become healthy. The repeat counts are reported so a
// reader can see how much evidence backs each verdict.
func Compare(opts CompareOptions) (*CompareReport, error) {
	if strings.TrimSpace(opts.Before) == "" || strings.TrimSpace(opts.After) == "" {
		return nil, fmt.Errorf("eval: compare needs a before report and an after report")
	}
	before, err := loadCompareInput(opts.Before)
	if err != nil {
		return nil, fmt.Errorf("eval: before: %w", err)
	}
	after, err := loadCompareInput(opts.After)
	if err != nil {
		return nil, fmt.Errorf("eval: after: %w", err)
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	report := &CompareReport{
		SchemaVersion: SchemaVersion,
		GeneratedAt:   now().UTC().Format(time.RFC3339),
		Before:        opts.Before,
		After:         opts.After,
		BeforeTotals:  before.Totals,
		AfterTotals:   after.Totals,
	}
	report.PerTaskAvailable = before.Totals.PerTask && after.Totals.PerTask
	if report.PerTaskAvailable {
		rows := buildFlips(before.Tasks, after.Tasks)
		report.PerTask = &rows
		report.Summary = summariseFlips(rows)
	} else {
		var missing []string
		if !before.Totals.PerTask {
			missing = append(missing, opts.Before)
		}
		if !after.Totals.PerTask {
			missing = append(missing, opts.After)
		}
		report.Notice = fmt.Sprintf(
			"缺逐任务数据（missing per-task detail）：%s 没有逐任务明细，"+
				"只能比较整体总分，无法给出翻转表；需要逐任务结论时，请用带 tasks 的套件报告或新版矩阵报告。",
			strings.Join(missing, "、"))
	}
	// A gate needs per-task evidence. Without it a total-only comparison
	// would silently pass, which is the one failure mode a gate must not
	// have, so it fails closed and says why.
	if opts.Gate {
		var rows []TaskFlip
		if report.PerTask != nil {
			rows = *report.PerTask
		}
		report.Gate = buildCompareGate(report.PerTaskAvailable, report.Summary, rows)
	}
	return report, nil
}

// compareInput is one parsed report.
type compareInput struct {
	Totals CompareTotals
	// Tasks is keyed by compareTaskKey.
	Tasks map[string]TaskSummary
}

// rawCompareReport accepts both report shapes. Presence of the keys, not
// their content, decides the format, so a file with no recognizable shape is
// rejected instead of guessed at.
type rawCompareReport struct {
	GeneratedAt string          `json:"generated_at"`
	SuiteDir    *string         `json:"suite_dir"`
	Tasks       *[]TaskSummary  `json:"tasks"`
	Entries     *[]MatrixEntry  `json:"entries"`
	Summary     json.RawMessage `json:"summary"`
}

type rawSuiteSummary struct {
	Tasks        int     `json:"tasks"`
	Runs         int     `json:"runs"`
	Passed       int     `json:"passed"`
	PassRate     float64 `json:"pass_rate"`
	TotalCostUSD float64 `json:"total_cost_usd"`
}

type rawMatrixSummary struct {
	Tasks           int     `json:"tasks"`
	Passed          int     `json:"passed"`
	PassRate        float64 `json:"pass_rate"`
	HeldOutTasks    int     `json:"held_out_tasks"`
	HeldOutPassRate float64 `json:"held_out_pass_rate"`
	CostUSD         float64 `json:"cost_usd"`
}

// loadCompareInput reads a single-suite report or a matrix report.
func loadCompareInput(path string) (compareInput, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return compareInput{}, err
	}
	var raw rawCompareReport
	if err := json.Unmarshal(data, &raw); err != nil {
		return compareInput{}, fmt.Errorf("%s: %w", path, err)
	}
	input := compareInput{Tasks: map[string]TaskSummary{}}
	input.Totals.Path = path
	input.Totals.GeneratedAt = raw.GeneratedAt

	switch {
	case raw.Entries != nil:
		input.Totals.Format = "matrix"
		var summary rawMatrixSummary
		if len(raw.Summary) > 0 {
			if err := json.Unmarshal(raw.Summary, &summary); err != nil {
				return compareInput{}, fmt.Errorf("%s: summary: %w", path, err)
			}
		}
		input.Totals.Runs = summary.Tasks
		input.Totals.Passed = summary.Passed
		input.Totals.PassRate = summary.PassRate
		input.Totals.HeldOutRuns = summary.HeldOutTasks
		input.Totals.HeldOutRate = summary.HeldOutPassRate
		input.Totals.CostUSD = summary.CostUSD
	case raw.SuiteDir != nil || (raw.Tasks != nil && len(*raw.Tasks) > 0):
		input.Totals.Format = "suite"
		var summary rawSuiteSummary
		if len(raw.Summary) > 0 {
			if err := json.Unmarshal(raw.Summary, &summary); err != nil {
				return compareInput{}, fmt.Errorf("%s: summary: %w", path, err)
			}
		}
		input.Totals.Tasks = summary.Tasks
		input.Totals.Runs = summary.Runs
		input.Totals.Passed = summary.Passed
		input.Totals.PassRate = summary.PassRate
		input.Totals.CostUSD = summary.TotalCostUSD
	default:
		return compareInput{}, fmt.Errorf(
			"%s: no suite_dir, tasks or entries: not an eval report", path)
	}

	if raw.Tasks == nil || len(*raw.Tasks) == 0 {
		return input, nil
	}
	input.Totals.PerTask = true
	heldRuns, heldPassed := 0, 0
	for _, task := range *raw.Tasks {
		input.Tasks[compareTaskKey(task.Suite, task.TaskID)] = task
		if task.HeldOut {
			heldRuns += task.Runs
			heldPassed += task.Passed
		}
	}
	if input.Totals.Tasks == 0 {
		input.Totals.Tasks = len(*raw.Tasks)
	}
	// A single-suite summary has no held-out totals, and a matrix summary
	// written before this field existed has none either: deriving them from
	// the per-task list keeps both sides comparable.
	if input.Totals.HeldOutRuns == 0 {
		input.Totals.HeldOutRuns = heldRuns
		if heldRuns > 0 {
			input.Totals.HeldOutRate = float64(heldPassed) / float64(heldRuns)
		}
	}
	return input, nil
}

// compareTaskKey is the row key. A suite name keeps two same-named tasks in
// different packs apart.
func compareTaskKey(suite, taskID string) string {
	if strings.TrimSpace(suite) == "" {
		return taskID
	}
	return suite + "/" + taskID
}

// taskStatus reduces a task summary to pass or fail.
func taskStatus(task TaskSummary) string {
	if task.Runs <= 0 {
		return TaskStatusUnknown
	}
	if task.Passed >= task.Runs {
		return TaskStatusPass
	}
	return TaskStatusFail
}

// buildFlips classifies every task in the union of both reports.
func buildFlips(before, after map[string]TaskSummary) []TaskFlip {
	keys := make(map[string]bool, len(before)+len(after))
	for key := range before {
		keys[key] = true
	}
	for key := range after {
		keys[key] = true
	}
	rows := make([]TaskFlip, 0, len(keys))
	for key := range keys {
		beforeTask, inBefore := before[key]
		afterTask, inAfter := after[key]
		row := TaskFlip{Task: key, Before: TaskStatusAbsent, After: TaskStatusAbsent}
		switch {
		case inBefore && beforeTask.Suite != "":
			row.Suite = beforeTask.Suite
		case inAfter && afterTask.Suite != "":
			row.Suite = afterTask.Suite
		}
		row.HeldOut = beforeTask.HeldOut || afterTask.HeldOut
		if inBefore {
			row.Before = taskStatus(beforeTask)
			row.BeforeRuns = beforeTask.Runs
			row.BeforePassRate = beforeTask.PassRate
			row.BeforeFailedRunIDs = beforeTask.FailedRunIDs
		}
		if inAfter {
			row.After = taskStatus(afterTask)
			row.AfterRuns = afterTask.Runs
			row.AfterPassRate = afterTask.PassRate
			row.AfterFailedRunIDs = afterTask.FailedRunIDs
		}
		row.Flip = classifyFlip(row)
		rows = append(rows, row)
	}
	// Regressions first: the rows a reader must look at come first, and the
	// order is stable otherwise.
	sort.Slice(rows, func(i, j int) bool {
		if flipRank(rows[i].Flip) != flipRank(rows[j].Flip) {
			return flipRank(rows[i].Flip) < flipRank(rows[j].Flip)
		}
		return rows[i].Task < rows[j].Task
	})
	return rows
}

// classifyFlip names the movement.
func classifyFlip(row TaskFlip) string {
	switch {
	case row.Before == TaskStatusAbsent:
		return FlipAdded
	case row.After == TaskStatusAbsent:
		return FlipRemoved
	case row.Before == TaskStatusUnknown || row.After == TaskStatusUnknown:
		return FlipNotComparable
	case row.Before == TaskStatusFail && row.After == TaskStatusPass:
		return FlipFixed
	case row.Before == TaskStatusPass && row.After == TaskStatusFail:
		return FlipRegressed
	case row.Before == TaskStatusFail && row.After == TaskStatusFail:
		return FlipStillFailing
	default:
		return FlipStillPassing
	}
}

// flipRank orders the table's sections.
func flipRank(flip string) int {
	switch flip {
	case FlipRegressed:
		return 0
	case FlipFixed:
		return 1
	case FlipStillFailing:
		return 2
	case FlipStillPassing:
		return 3
	case FlipAdded:
		return 4
	case FlipRemoved:
		return 5
	default:
		return 6
	}
}

// summariseFlips counts the rows.
func summariseFlips(rows []TaskFlip) CompareSummary {
	summary := CompareSummary{Tasks: len(rows)}
	for _, row := range rows {
		switch row.Flip {
		case FlipFixed:
			summary.Fixed++
		case FlipRegressed:
			summary.Regressed++
		case FlipStillFailing:
			summary.StillFailing++
		case FlipStillPassing:
			summary.StillPassing++
		case FlipAdded:
			summary.Added++
		case FlipRemoved:
			summary.Removed++
		default:
			summary.NotComparable++
		}
		if row.BeforeRuns > 0 && row.AfterRuns > 0 && row.BeforeRuns != row.AfterRuns {
			summary.RepeatMismatch++
		}
	}
	return summary
}

// buildCompareGate turns the summary into a decision.
//
// rows is only used to name the regressed tasks in the reason: a CI log that
// says "1 task(s) regressed: coding/fix-parse" is actionable, a bare count is
// not.
func buildCompareGate(perTask bool, summary CompareSummary, rows []TaskFlip) *CompareGate {
	gate := &CompareGate{Passed: true, Mode: "per_task"}
	if !perTask {
		gate.Mode = "total_only"
		gate.Passed = false
		gate.Reason = "缺逐任务数据（missing per-task detail）：只能比较总分，--gate 无法判定翻转"
		return gate
	}
	if summary.Regressed > 0 {
		gate.Passed = false
		names := make([]string, 0, 5)
		for _, row := range rows {
			if row.Flip != FlipRegressed {
				continue
			}
			if len(names) == 5 {
				names = append(names, "…")
				break
			}
			names = append(names, row.Task)
		}
		gate.Reason = fmt.Sprintf("%d task(s) regressed: %s",
			summary.Regressed, strings.Join(names, ", "))
	}
	return gate
}

// RenderCompareText renders the human-readable comparison.
//
// perTask decides whether the flip table is printed; the JSON form always
// carries it when the reports make it possible.
func RenderCompareText(report *CompareReport, perTask bool) string {
	var b strings.Builder
	b.WriteString("eval compare\n")
	fmt.Fprintf(&b, "  before  %s\n", formatCompareTotals(report.BeforeTotals))
	fmt.Fprintf(&b, "  after   %s\n", formatCompareTotals(report.AfterTotals))
	delta := (report.AfterTotals.PassRate - report.BeforeTotals.PassRate) * 100
	fmt.Fprintf(&b, "  change  %+.1f pt pass rate\n", delta)
	if report.Notice != "" {
		fmt.Fprintf(&b, "  notice  %s\n", report.Notice)
	}
	if perTask && report.PerTask != nil {
		rows := *report.PerTask
		width := len("task")
		for _, row := range rows {
			if len(row.Task) > width {
				width = len(row.Task)
			}
		}
		fmt.Fprintf(&b, "\n  %-*s  %-6s  %-6s  %s\n", width, "task", "before", "after", "flip")
		for _, row := range rows {
			suffix := ""
			if row.BeforeRuns != row.AfterRuns && row.BeforeRuns > 0 && row.AfterRuns > 0 {
				suffix = fmt.Sprintf("  (runs %d→%d)", row.BeforeRuns, row.AfterRuns)
			}
			if row.HeldOut {
				suffix += "  (held-out)"
			}
			fmt.Fprintf(&b, "  %-*s  %-6s  %-6s  %s%s\n",
				width, row.Task, row.Before, row.After, row.Flip, suffix)
		}
	}
	summary := report.Summary
	if report.PerTask == nil {
		// No table means no flip counts. Printing "fixed=0 regressed=0"
		// would read as "nothing changed", which is the wrong answer.
		b.WriteString("\n  summary  n/a (no per-task data)\n")
	} else {
		fmt.Fprintf(&b, "\n  summary  fixed=%d regressed=%d still_failing=%d still_passing=%d",
			summary.Fixed, summary.Regressed, summary.StillFailing, summary.StillPassing)
		for _, extra := range []struct {
			name  string
			value int
		}{
			{"added", summary.Added},
			{"removed", summary.Removed},
			{"not_comparable", summary.NotComparable},
			{"repeat_mismatch", summary.RepeatMismatch},
		} {
			if extra.value > 0 {
				fmt.Fprintf(&b, " %s=%d", extra.name, extra.value)
			}
		}
		b.WriteString("\n")
	}
	if report.Gate != nil {
		status := "passed"
		if !report.Gate.Passed {
			status = "FAILED"
		}
		fmt.Fprintf(&b, "  gate     %s (%s)", status, report.Gate.Mode)
		if report.Gate.Reason != "" {
			fmt.Fprintf(&b, ": %s", report.Gate.Reason)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// formatCompareTotals is one side on one line.
func formatCompareTotals(totals CompareTotals) string {
	denominator := totals.Runs
	if denominator == 0 {
		denominator = totals.Tasks
	}
	line := fmt.Sprintf("%s [%s] pass %.1f%% (%d/%d)",
		totals.Path, totals.Format, totals.PassRate*100, totals.Passed, denominator)
	if totals.HeldOutRuns > 0 {
		line += fmt.Sprintf(", held-out %.1f%% (%d runs)",
			totals.HeldOutRate*100, totals.HeldOutRuns)
	}
	return line
}
