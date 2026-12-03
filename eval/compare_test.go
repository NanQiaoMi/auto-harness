package eval

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeCompareFixture writes any value as a JSON report file.
func writeCompareFixture(t *testing.T, path string, value any) {
	t.Helper()
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

// suiteReportFixture builds a single-suite report from task summaries.
func suiteReportFixture(summary Summary, tasks ...TaskSummary) *Report {
	report := &Report{
		SchemaVersion: SchemaVersion,
		GeneratedAt:   "2026-12-03T00:00:00Z",
		SuiteDir:      "packs/coding/evals",
		Summary:       summary,
		Tasks:         tasks,
	}
	return report
}

// flipRows indexes the table by task key.
func flipRows(t *testing.T, report *CompareReport) map[string]TaskFlip {
	t.Helper()
	if report.PerTask == nil {
		t.Fatal("the comparison has no per-task table")
	}
	rows := make(map[string]TaskFlip, len(*report.PerTask))
	for _, row := range *report.PerTask {
		rows[row.Task] = row
	}
	return rows
}

// TestCompareFlipTable is the core fixture: one task fails before and passes
// after (fixed), one does the opposite (regressed), two do not move.
func TestCompareFlipTable(t *testing.T) {
	dir := t.TempDir()
	beforePath := filepath.Join(dir, "before.json")
	afterPath := filepath.Join(dir, "after.json")
	writeCompareFixture(t, beforePath, suiteReportFixture(
		Summary{Tasks: 4, Runs: 4, Passed: 2, PassRate: 0.5},
		TaskSummary{TaskID: "fix-parse", Suite: "coding", Runs: 1, Failed: 1, FailedRunIDs: []string{"eval-fix-parse-1"}},
		TaskSummary{TaskID: "fix-count", Suite: "coding", Runs: 1, Passed: 1, PassRate: 1},
		TaskSummary{TaskID: "still-broken", Suite: "coding", Runs: 1, Failed: 1},
		TaskSummary{TaskID: "still-fine", Suite: "coding", Runs: 1, Passed: 1, PassRate: 1},
	))
	writeCompareFixture(t, afterPath, suiteReportFixture(
		Summary{Tasks: 4, Runs: 4, Passed: 2, PassRate: 0.5},
		TaskSummary{TaskID: "fix-parse", Suite: "coding", Runs: 1, Passed: 1, PassRate: 1},
		TaskSummary{TaskID: "fix-count", Suite: "coding", Runs: 1, Failed: 1, FailedRunIDs: []string{"eval-fix-count-1"}},
		TaskSummary{TaskID: "still-broken", Suite: "coding", Runs: 1, Failed: 1},
		TaskSummary{TaskID: "still-fine", Suite: "coding", Runs: 1, Passed: 1, PassRate: 1},
	))

	report, err := Compare(CompareOptions{Before: beforePath, After: afterPath})
	if err != nil {
		t.Fatalf("compare: %v", err)
	}
	if !report.PerTaskAvailable {
		t.Fatal("both reports carry tasks; the table must be available")
	}
	want := map[string]struct{ before, after, flip string }{
		"coding/fix-parse":    {TaskStatusFail, TaskStatusPass, FlipFixed},
		"coding/fix-count":    {TaskStatusPass, TaskStatusFail, FlipRegressed},
		"coding/still-broken": {TaskStatusFail, TaskStatusFail, FlipStillFailing},
		"coding/still-fine":   {TaskStatusPass, TaskStatusPass, FlipStillPassing},
	}
	rows := flipRows(t, report)
	if len(rows) != len(want) {
		t.Fatalf("rows = %d, want %d: %+v", len(rows), len(want), rows)
	}
	for key, expected := range want {
		row, ok := rows[key]
		if !ok {
			t.Fatalf("missing row %q: %+v", key, rows)
		}
		if row.Before != expected.before || row.After != expected.after || row.Flip != expected.flip {
			t.Fatalf("%s = %+v, want %+v", key, row, expected)
		}
	}
	// The failed run id from the after report is what a skill draft would
	// point at.
	if got := rows["coding/fix-count"].AfterFailedRunIDs; len(got) != 1 || got[0] != "eval-fix-count-1" {
		t.Fatalf("after failed run ids = %v", got)
	}
	if got := rows["coding/fix-parse"].BeforeFailedRunIDs; len(got) != 1 || got[0] != "eval-fix-parse-1" {
		t.Fatalf("before failed run ids = %v", got)
	}

	summary := report.Summary
	if summary.Tasks != 4 || summary.Fixed != 1 || summary.Regressed != 1 ||
		summary.StillFailing != 1 || summary.StillPassing != 1 {
		t.Fatalf("summary = %+v", summary)
	}
	if summary.RepeatMismatch != 0 || summary.Added != 0 || summary.Removed != 0 {
		t.Fatalf("summary = %+v", summary)
	}

	// Regressions are listed first: they are the rows a reader must see.
	first := (*report.PerTask)[0]
	if first.Flip != FlipRegressed {
		t.Fatalf("first row = %+v", first)
	}

	// The text form shows the table only when asked.
	text := RenderCompareText(report, false)
	if !strings.Contains(text, "summary  fixed=1 regressed=1 still_failing=1 still_passing=1") {
		t.Fatalf("text = %s", text)
	}
	if strings.Contains(text, "coding/fix-parse") {
		t.Fatalf("text without --per-task must not print the table:\n%s", text)
	}
	detailed := RenderCompareText(report, true)
	for _, want := range []string{"coding/fix-parse", "fail", "pass", "fixed", "regressed"} {
		if !strings.Contains(detailed, want) {
			t.Fatalf("table lacks %q:\n%s", want, detailed)
		}
	}

	// The JSON form follows the design document's contract.
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["per_task"] == nil {
		t.Fatalf("per_task missing: %s", data)
	}
	if decoded["notice"] != nil {
		t.Fatalf("a full comparison must not carry a notice: %s", data)
	}
}

// TestCompareLegacyReportDegradesToTotals covers an old matrix report with no
// per-task detail: it must load, compare totals, and say what is missing.
func TestCompareLegacyReportDegradesToTotals(t *testing.T) {
	dir := t.TempDir()
	beforePath := filepath.Join(dir, "legacy-before.json")
	afterPath := filepath.Join(dir, "legacy-after.json")
	// The shape of docs/eval-baseline.json: entries and a summary, no tasks.
	writeCompareFixture(t, beforePath, map[string]any{
		"schema_version": "1.0",
		"generated_at":   "2026-11-30T22:10:08Z",
		"entries": []any{map[string]any{
			"name": "workflow-core", "dir": "evals/workflow-core",
			"tasks": 1, "passed": 1, "failed": 0, "pass_rate": 1,
		}},
		"summary": map[string]any{
			"suites": 1, "failed_suites": 0, "tasks": 1, "passed": 1,
			"pass_rate": 1, "held_out_tasks": 0, "held_out_pass_rate": 0,
		},
		"note":  "offline baseline",
		"scope": map[string]any{"roots": []string{"evals/workflow-core"}},
	})
	writeCompareFixture(t, afterPath, map[string]any{
		"schema_version": "1.0",
		"generated_at":   "2026-12-03T00:00:00Z",
		"entries": []any{map[string]any{
			"name": "workflow-core", "dir": "evals/workflow-core",
			"tasks": 2, "passed": 1, "failed": 1, "pass_rate": 0.5,
		}},
		"summary": map[string]any{
			"suites": 1, "failed_suites": 0, "tasks": 2, "passed": 1, "pass_rate": 0.5,
		},
	})

	report, err := Compare(CompareOptions{Before: beforePath, After: afterPath})
	if err != nil {
		t.Fatalf("compare: %v", err)
	}
	if report.PerTaskAvailable {
		t.Fatal("a legacy report must not claim per-task detail")
	}
	if report.PerTask != nil {
		t.Fatalf("per_task = %+v, want null", report.PerTask)
	}
	if !strings.Contains(report.Notice, "缺逐任务数据") {
		t.Fatalf("notice = %q", report.Notice)
	}
	if !strings.Contains(report.Notice, beforePath) || !strings.Contains(report.Notice, afterPath) {
		t.Fatalf("the notice must name both files: %q", report.Notice)
	}
	if report.BeforeTotals.Format != "matrix" || report.AfterTotals.Format != "matrix" {
		t.Fatalf("totals = %+v / %+v", report.BeforeTotals, report.AfterTotals)
	}
	if report.BeforeTotals.PassRate != 1 || report.AfterTotals.PassRate != 0.5 {
		t.Fatalf("totals = %+v / %+v", report.BeforeTotals, report.AfterTotals)
	}
	if report.Summary.Tasks != 0 || report.Summary.Fixed != 0 {
		t.Fatalf("summary = %+v", report.Summary)
	}
	text := RenderCompareText(report, true)
	if !strings.Contains(text, "notice") || !strings.Contains(text, "缺逐任务数据") {
		t.Fatalf("text = %s", text)
	}
	// A degraded comparison still prints the totals it can compare.
	if !strings.Contains(text, "pass 100.0% (1/1)") || !strings.Contains(text, "pass 50.0% (1/2)") {
		t.Fatalf("text lacks totals:\n%s", text)
	}
	if report.Gate != nil {
		t.Fatalf("no --gate means no gate: %+v", report.Gate)
	}
}

// TestCompareGate covers both gate outcomes on real fixtures.
func TestCompareGate(t *testing.T) {
	dir := t.TempDir()
	beforePath := filepath.Join(dir, "gate-before.json")
	afterPath := filepath.Join(dir, "gate-after.json")

	// One fixed and one still failing: no regression, the gate passes.
	writeCompareFixture(t, beforePath, suiteReportFixture(
		Summary{Tasks: 2, Runs: 2, Passed: 0},
		TaskSummary{TaskID: "a", Runs: 1, Failed: 1},
		TaskSummary{TaskID: "b", Runs: 1, Failed: 1},
	))
	writeCompareFixture(t, afterPath, suiteReportFixture(
		Summary{Tasks: 2, Runs: 2, Passed: 1, PassRate: 0.5},
		TaskSummary{TaskID: "a", Runs: 1, Passed: 1, PassRate: 1},
		TaskSummary{TaskID: "b", Runs: 1, Failed: 1},
	))
	report, err := Compare(CompareOptions{Before: beforePath, After: afterPath, Gate: true})
	if err != nil {
		t.Fatalf("compare: %v", err)
	}
	if report.Gate == nil || !report.Gate.Passed || report.Gate.Mode != "per_task" {
		t.Fatalf("gate = %+v", report.Gate)
	}
	if report.Summary.Fixed != 1 || report.Summary.Regressed != 0 {
		t.Fatalf("summary = %+v", report.Summary)
	}

	// Now both tasks pass before and one fails after: that is a regression.
	writeCompareFixture(t, beforePath, suiteReportFixture(
		Summary{Tasks: 2, Runs: 2, Passed: 2, PassRate: 1},
		TaskSummary{TaskID: "a", Runs: 1, Passed: 1, PassRate: 1},
		TaskSummary{TaskID: "b", Runs: 1, Passed: 1, PassRate: 1},
	))
	writeCompareFixture(t, afterPath, suiteReportFixture(
		Summary{Tasks: 2, Runs: 2, Passed: 1, PassRate: 0.5},
		TaskSummary{TaskID: "a", Runs: 1, Passed: 1, PassRate: 1},
		TaskSummary{TaskID: "b", Runs: 1, Passed: 0, Failed: 1},
	))
	regressed, err := Compare(CompareOptions{Before: beforePath, After: afterPath, Gate: true})
	if err != nil {
		t.Fatalf("compare: %v", err)
	}
	if regressed.Summary.Regressed != 1 {
		t.Fatalf("summary = %+v", regressed.Summary)
	}
	if regressed.Gate == nil || regressed.Gate.Passed {
		t.Fatalf("gate = %+v", regressed.Gate)
	}
	if !strings.Contains(regressed.Gate.Reason, "1 task(s) regressed") {
		t.Fatalf("reason = %q", regressed.Gate.Reason)
	}
}

// TestCompareGateFailsClosedWithoutPerTaskData: a gate must not pass on
// evidence it does not have.
func TestCompareGateFailsClosedWithoutPerTaskData(t *testing.T) {
	dir := t.TempDir()
	beforePath := filepath.Join(dir, "gate-legacy-before.json")
	afterPath := filepath.Join(dir, "gate-legacy-after.json")
	legacy := map[string]any{
		"schema_version": "1.0",
		"entries":        []any{map[string]any{"name": "coding", "tasks": 1, "passed": 1, "pass_rate": 1}},
		"summary":        map[string]any{"suites": 1, "tasks": 1, "passed": 1, "pass_rate": 1},
	}
	writeCompareFixture(t, beforePath, legacy)
	writeCompareFixture(t, afterPath, legacy)

	report, err := Compare(CompareOptions{Before: beforePath, After: afterPath, Gate: true})
	if err != nil {
		t.Fatalf("compare: %v", err)
	}
	if report.Gate == nil || report.Gate.Passed {
		t.Fatalf("gate = %+v", report.Gate)
	}
	if report.Gate.Mode != "total_only" {
		t.Fatalf("mode = %q", report.Gate.Mode)
	}
	if !strings.Contains(report.Gate.Reason, "缺逐任务数据") {
		t.Fatalf("reason = %q", report.Gate.Reason)
	}

	// Without --gate the same pair is a plain comparison.
	plain, err := Compare(CompareOptions{Before: beforePath, After: afterPath})
	if err != nil || plain.Gate != nil {
		t.Fatalf("plain = %+v err = %v", plain.Gate, err)
	}
}

// TestCompareRepeatCountMismatch: the verdict stays binary (every repetition
// must pass), so a repeat change is reported but never silently "improves" a
// task.
func TestCompareRepeatCountMismatch(t *testing.T) {
	dir := t.TempDir()
	beforePath := filepath.Join(dir, "repeat-before.json")
	afterPath := filepath.Join(dir, "repeat-after.json")
	writeCompareFixture(t, beforePath, suiteReportFixture(
		Summary{Tasks: 1, Runs: 1, Passed: 1, PassRate: 1},
		TaskSummary{TaskID: "flaky", Runs: 1, Passed: 1, PassRate: 1},
	))
	writeCompareFixture(t, afterPath, suiteReportFixture(
		Summary{Tasks: 1, Runs: 3, Passed: 2, PassRate: 2.0 / 3.0},
		TaskSummary{TaskID: "flaky", Runs: 3, Passed: 2, Failed: 1, PassRate: 2.0 / 3.0},
	))
	report, err := Compare(CompareOptions{Before: beforePath, After: afterPath})
	if err != nil {
		t.Fatalf("compare: %v", err)
	}
	row := flipRows(t, report)["flaky"]
	if row.Flip != FlipRegressed || row.BeforeRuns != 1 || row.AfterRuns != 3 {
		t.Fatalf("row = %+v", row)
	}
	if row.AfterPassRate < 0.66 || row.AfterPassRate > 0.67 {
		t.Fatalf("after pass rate = %v", row.AfterPassRate)
	}
	if report.Summary.RepeatMismatch != 1 {
		t.Fatalf("summary = %+v", report.Summary)
	}
	if text := RenderCompareText(report, true); !strings.Contains(text, "runs 1→3") {
		t.Fatalf("text = %s", text)
	}
}

// TestCompareMatrixReportsWithPerTask checks the matrix shape end to end: the
// task keys carry the pack name, and held-out tasks are compared too.
func TestCompareMatrixReportsWithPerTask(t *testing.T) {
	dir := t.TempDir()
	beforePath := filepath.Join(dir, "matrix-before.json")
	afterPath := filepath.Join(dir, "matrix-after.json")
	writeCompareFixture(t, beforePath, &MatrixReport{
		SchemaVersion: SchemaVersion,
		Entries:       []MatrixEntry{{Name: "coding", Tasks: 2, Passed: 1, PassRate: 0.5}},
		Summary:       MatrixSummary{Suites: 1, Tasks: 2, Passed: 1, PassRate: 0.5},
		Tasks: []TaskSummary{
			{TaskID: "fix-parse", Suite: "coding", Runs: 1, Failed: 1},
			{TaskID: "held-task", Suite: "coding", Runs: 1, Passed: 1, PassRate: 1, HeldOut: true},
		},
	})
	writeCompareFixture(t, afterPath, &MatrixReport{
		SchemaVersion: SchemaVersion,
		Entries:       []MatrixEntry{{Name: "coding", Tasks: 2, Passed: 1, PassRate: 0.5}},
		Summary:       MatrixSummary{Suites: 1, Tasks: 2, Passed: 1, PassRate: 0.5, HeldOutTasks: 1, HeldOutPassRate: 0},
		Tasks: []TaskSummary{
			{TaskID: "fix-parse", Suite: "coding", Runs: 1, Passed: 1, PassRate: 1},
			{TaskID: "held-task", Suite: "coding", Runs: 1, Failed: 1, HeldOut: true},
		},
	})
	report, err := Compare(CompareOptions{Before: beforePath, After: afterPath})
	if err != nil {
		t.Fatalf("compare: %v", err)
	}
	if !report.PerTaskAvailable {
		t.Fatal("a matrix report with tasks carries per-task detail")
	}
	rows := flipRows(t, report)
	if rows["coding/fix-parse"].Flip != FlipFixed {
		t.Fatalf("fix-parse = %+v", rows["coding/fix-parse"])
	}
	held := rows["coding/held-task"]
	if held.Flip != FlipRegressed || !held.HeldOut {
		t.Fatalf("held-task = %+v", held)
	}
	if report.Summary.Fixed != 1 || report.Summary.Regressed != 1 {
		t.Fatalf("summary = %+v", report.Summary)
	}
	if report.BeforeTotals.Tasks != 2 || report.BeforeTotals.HeldOutRuns != 1 {
		t.Fatalf("totals = %+v", report.BeforeTotals)
	}
}

// TestRunMatrixCarriesPerTaskDetail: the aggregate report must gain the
// per-task list `eval compare` reads, with the pack name as the suite.
func TestRunMatrixCarriesPerTaskDetail(t *testing.T) {
	root := t.TempDir()
	writeMatrixSuite(t, filepath.Join(root, "coding", "evals"), false)
	runner := func(ctx context.Context, opts Options) (*Report, error) {
		return &Report{
			SuiteDir: opts.Dir,
			Summary:  Summary{Tasks: 1, Runs: 1, Passed: 1, PassRate: 1},
			Tasks: []TaskSummary{{
				TaskID: "coding-pack-smoke", Runs: 1, Passed: 1, PassRate: 1,
				FailedRunIDs: []string{"eval-coding-pack-smoke-1"},
			}},
		}, nil
	}
	report, err := RunMatrix(context.Background(), MatrixOptions{Roots: []string{root}, Runner: runner})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(report.Tasks) != 1 {
		t.Fatalf("tasks = %+v", report.Tasks)
	}
	task := report.Tasks[0]
	if task.Suite != "coding" || task.TaskID != "coding-pack-smoke" {
		t.Fatalf("task = %+v", task)
	}
	if len(task.FailedRunIDs) != 1 || task.FailedRunIDs[0] != "eval-coding-pack-smoke-1" {
		t.Fatalf("failed run ids = %v", task.FailedRunIDs)
	}
	if report.Entries[0].Name != "coding" {
		t.Fatalf("entry = %+v", report.Entries[0])
	}
}

// TestBuildReportCollectsRunIDs: a failed repetition's run id lands on the
// task summary, a passed one does not.
func TestBuildReportCollectsRunIDs(t *testing.T) {
	results := []RunResult{
		{TaskID: "t", Repeat: 1, RunID: evalRunID("t", 1), Success: true},
		{TaskID: "t", Repeat: 2, RunID: evalRunID("t", 2), Success: false},
	}
	report := buildReport([]Task{{ID: "t"}}, results, Options{})
	if len(report.Tasks) != 1 {
		t.Fatalf("tasks = %+v", report.Tasks)
	}
	got := report.Tasks[0].FailedRunIDs
	if len(got) != 1 || got[0] != evalRunID("t", 2) {
		t.Fatalf("failed run ids = %v", got)
	}
	if report.Runs[0].RunID == report.Runs[1].RunID {
		t.Fatalf("run ids collide: %+v", report.Runs)
	}
	if !strings.HasPrefix(report.Runs[0].RunID, "eval-") {
		t.Fatalf("run id = %q", report.Runs[0].RunID)
	}
}

// TestCompareRejectsUnreadableInput keeps the failure paths honest.
func TestCompareRejectsUnreadableInput(t *testing.T) {
	dir := t.TempDir()
	if _, err := Compare(CompareOptions{Before: filepath.Join(dir, "missing.json"),
		After: filepath.Join(dir, "missing2.json")}); err == nil {
		t.Fatal("a missing report must fail")
	}
	if _, err := Compare(CompareOptions{Before: "", After: "x"}); err == nil {
		t.Fatal("an empty path must fail")
	}
	notReport := filepath.Join(dir, "notes.json")
	if err := os.WriteFile(notReport, []byte(`{"hello": 1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Compare(CompareOptions{Before: notReport, After: notReport}); err == nil {
		t.Fatal("a file that is not an eval report must fail")
	}
	broken := filepath.Join(dir, "broken.json")
	if err := os.WriteFile(broken, []byte(`{`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Compare(CompareOptions{Before: broken, After: broken}); err == nil {
		t.Fatal("invalid JSON must fail")
	}
}

// TestCompareAddedAndRemovedTasks: a task present on one side is not a flip.
func TestCompareAddedAndRemovedTasks(t *testing.T) {
	dir := t.TempDir()
	beforePath := filepath.Join(dir, "sets-before.json")
	afterPath := filepath.Join(dir, "sets-after.json")
	writeCompareFixture(t, beforePath, suiteReportFixture(
		Summary{Tasks: 2, Runs: 2, Passed: 1},
		TaskSummary{TaskID: "gone", Runs: 1, Passed: 1, PassRate: 1},
		TaskSummary{TaskID: "kept", Runs: 1, Passed: 0},
	))
	writeCompareFixture(t, afterPath, suiteReportFixture(
		Summary{Tasks: 2, Runs: 2, Passed: 1},
		TaskSummary{TaskID: "kept", Runs: 1, Passed: 1, PassRate: 1},
		TaskSummary{TaskID: "new", Runs: 1, Passed: 0},
	))
	report, err := Compare(CompareOptions{Before: beforePath, After: afterPath})
	if err != nil {
		t.Fatalf("compare: %v", err)
	}
	rows := flipRows(t, report)
	if rows["gone"].Flip != FlipRemoved || rows["new"].Flip != FlipAdded {
		t.Fatalf("rows = %+v", rows)
	}
	if report.Summary.Added != 1 || report.Summary.Removed != 1 || report.Summary.Fixed != 1 {
		t.Fatalf("summary = %+v", report.Summary)
	}
}
