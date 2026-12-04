package skilldraft

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// failingTrace is a run that read a file, ran the suite, and failed.
const failingTrace = `{"type":"message_end","message":{"role":"user","text":"Fix the flaky pagination test."}}
{"type":"tool_execution_start","tool":"read","arguments":{"path":"pagination_test.go"}}
{"type":"tool_execution_end","tool":"read","result":{"is_error":false}}
{"type":"tool_execution_start","tool":"bash","arguments":{"command":"go test ./..."}}
{"type":"tool_execution_end","tool":"bash","result":{"is_error":true,"exit_code":1}}
`

// fixedNow keeps the generated_at stamp stable.
var fixedNow = func() time.Time { return time.Date(2026, 12, 3, 9, 30, 0, 0, time.UTC) }

// matrixFixture builds a matrix-shaped report with per-task detail and runs.
func matrixFixture(tasks, runs []map[string]any) string {
	raw := map[string]any{
		"schema_version": "1",
		"generated_at":   "2026-12-03T09:00:00Z",
		"entries": []any{
			map[string]any{"name": "coding", "dir": "packs/coding/evals"},
		},
		"summary": map[string]any{"tasks": len(tasks)},
		"tasks":   tasks,
		"runs":    runs,
	}
	data, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		panic(err)
	}
	return string(data)
}

// failedTask is one task summary row.
func failedTask(id, name, suite string, runIDs ...string) map[string]any {
	task := map[string]any{
		"task_id": id,
		"suite":   suite,
		"runs":    1,
		"passed":  0,
		"failed":  1,
	}
	if name != "" {
		task["task_name"] = name
	}
	if len(runIDs) > 0 {
		task["failed_run_ids"] = runIDs
	}
	return task
}

// writeFile writes a fixture file.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// fixtureRepo writes a report and one trace per run id next to it.
func fixtureRepo(t *testing.T, report string, traces map[string]string) (reportPath string, dir string) {
	t.Helper()
	dir = t.TempDir()
	reportPath = filepath.Join(dir, "eval-matrix.json")
	writeFile(t, reportPath, report)
	for runID, content := range traces {
		writeFile(t, filepath.Join(dir, "traces", runID+".jsonl"), content)
	}
	return reportPath, dir
}

func TestFromReportDraftsEveryFailedTask(t *testing.T) {
	report := matrixFixture(
		[]map[string]any{
			failedTask("fix-parse", "Fix JSON parse error", "coding", "eval-fix-parse-1"),
			failedTask("fix-count", "Fix off-by-one count", "coding", "eval-fix-count-1"),
			failedTask("add-csv", "Sum CSV amounts", "coding", "eval-add-csv-1"),
			{"task_id": "green", "task_name": "A passing task", "suite": "coding", "runs": 1, "passed": 1, "failed": 0},
		},
		nil,
	)
	reportPath, dir := fixtureRepo(t, report, map[string]string{
		"eval-fix-parse-1": failingTrace,
		"eval-fix-count-1": failingTrace,
		"eval-add-csv-1":   failingTrace,
	})
	outDir := filepath.Join(dir, "docs", "skill-drafts")

	result, err := FromReport(ReportOptions{
		ReportPath: reportPath,
		OutDir:     outDir,
		RepoRoot:   dir,
		Now:        fixedNow,
	})
	if err != nil {
		t.Fatalf("draft: %v", err)
	}
	if len(result.Drafts) != 3 || len(result.Skipped) != 0 {
		t.Fatalf("drafts=%d skipped=%v", len(result.Drafts), result.Skipped)
	}
	if result.OutDir != outDir {
		t.Fatalf("out dir = %q", result.OutDir)
	}

	wanted := map[string]string{
		"coding/fix-parse": "fix-json-parse-error",
		"coding/fix-count": "fix-off-by-one-count",
		"coding/add-csv":   "sum-csv-amounts",
	}
	targets := []string{"coding/add-csv", "coding/fix-count", "coding/fix-parse"}
	for _, draft := range result.Drafts {
		name, ok := wanted[draft.Task]
		if !ok {
			t.Fatalf("unexpected task %q", draft.Task)
		}
		if draft.Name != name || filepath.Base(filepath.Dir(draft.Path)) != name {
			t.Fatalf("task %s: name=%q path=%q", draft.Task, draft.Name, draft.Path)
		}
		if draft.Path != filepath.Join(outDir, name, "SKILL.md") {
			t.Fatalf("task %s: path = %q", draft.Task, draft.Path)
		}
		data, err := os.ReadFile(draft.Path)
		if err != nil {
			t.Fatalf("read %s: %v", draft.Path, err)
		}
		text := string(data)
		packs := strings.Split(draft.Task, "/")
		for _, want := range []string{
			"---\nname: " + name + "\n",
			"generated_from:\n  pack: " + packs[0] + "\n",
			"  task: " + packs[1] + "\n",
			"  run_id: " + draft.RunID + "\n",
			"  report: " + strconv.Quote(reportPath) + "\n",
			`  generated_at: "2026-12-03T09:30:00Z"` + "\n",
			"target_tasks:\n  - coding/add-csv\n  - coding/fix-count\n  - coding/fix-parse\n",
			"## Steps",
		} {
			if !strings.Contains(text, want) {
				t.Fatalf("draft for %s lacks %q:\n%s", draft.Task, want, text)
			}
		}
		if strings.Join(draft.TargetTasks, ",") != strings.Join(targets, ",") {
			t.Fatalf("task %s: target_tasks = %v", draft.Task, draft.TargetTasks)
		}
	}
	// The passing task is not drafted: a draft is made from a failure.
	if _, err := os.Stat(filepath.Join(outDir, "a-passing-task")); !os.IsNotExist(err) {
		t.Fatalf("a passing task was drafted: %v", err)
	}
}

func TestFromReportSkipsTaskWithoutRunID(t *testing.T) {
	report := matrixFixture(
		[]map[string]any{
			failedTask("fix-parse", "Fix JSON parse error", "coding", "eval-fix-parse-1"),
			failedTask("no-run-id", "Task without a run id", "coding"),
			// A task whose failure is only visible in the counts: the run
			// ids are still recoverable from runs[], so this one is drafted.
			{"task_id": "from-runs", "task_name": "Counted only", "suite": "coding", "runs": 1, "passed": 0, "failed": 1},
		},
		[]map[string]any{
			{"task_id": "from-runs", "suite": "coding", "run_id": "eval-from-runs-1", "repeat": 1, "success": false},
		},
	)
	reportPath, dir := fixtureRepo(t, report, map[string]string{
		"eval-fix-parse-1": failingTrace,
		"eval-from-runs-1": failingTrace,
	})

	result, err := FromReport(ReportOptions{
		ReportPath: reportPath,
		OutDir:     filepath.Join(dir, "drafts"),
		RepoRoot:   dir,
		Now:        fixedNow,
	})
	if err == nil {
		t.Fatal("a failed task without a run id must be reported")
	}
	for _, want := range []string{"missing run_id", "coding/no-run-id"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error lacks %q: %v", want, err)
		}
	}
	if len(result.Drafts) != 2 {
		t.Fatalf("drafts = %d, want the other two tasks", len(result.Drafts))
	}
	if len(result.Skipped) != 1 || result.Skipped[0].Task != "coding/no-run-id" {
		t.Fatalf("skipped = %v", result.Skipped)
	}
	// The rest of the batch is written even though one task was skipped.
	for _, task := range []string{"coding/fix-parse", "coding/from-runs"} {
		found := false
		for _, draft := range result.Drafts {
			if draft.Task == task {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s was not drafted: %v", task, result.Drafts)
		}
	}
}

func TestFromReportSkipsTaskWithoutTrace(t *testing.T) {
	report := matrixFixture(
		[]map[string]any{
			failedTask("fix-parse", "Fix JSON parse error", "coding", "eval-fix-parse-1"),
			failedTask("orphan", "Task whose trace is gone", "coding", "eval-orphan-1"),
		},
		nil,
	)
	reportPath, dir := fixtureRepo(t, report, map[string]string{
		"eval-fix-parse-1": failingTrace,
	})

	result, err := FromReport(ReportOptions{
		ReportPath: reportPath,
		OutDir:     filepath.Join(dir, "drafts"),
		RepoRoot:   dir,
		Now:        fixedNow,
	})
	if err == nil {
		t.Fatal("a failed task without a trace must be reported")
	}
	for _, want := range []string{"missing trace", "eval-orphan-1"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error lacks %q: %v", want, err)
		}
	}
	if len(result.Drafts) != 1 || result.Drafts[0].Task != "coding/fix-parse" {
		t.Fatalf("drafts = %v", result.Drafts)
	}
}

func TestFromReportUsesExplicitTraceDir(t *testing.T) {
	report := matrixFixture(
		[]map[string]any{failedTask("fix-parse", "Fix JSON parse error", "coding", "eval-fix-parse-1")},
		nil,
	)
	dir := t.TempDir()
	reportPath := filepath.Join(dir, "report.json")
	writeFile(t, reportPath, report)
	traces := filepath.Join(dir, "somewhere", "else")
	writeFile(t, filepath.Join(traces, "eval-fix-parse-1.jsonl"), failingTrace)

	result, err := FromReport(ReportOptions{
		ReportPath: reportPath,
		OutDir:     filepath.Join(dir, "drafts"),
		TraceDirs:  []string{traces},
		RepoRoot:   dir,
		Now:        fixedNow,
	})
	if err != nil {
		t.Fatalf("draft: %v", err)
	}
	if len(result.Drafts) != 1 || result.Drafts[0].Trace != filepath.Join(traces, "eval-fix-parse-1.jsonl") {
		t.Fatalf("drafts = %+v", result.Drafts)
	}
}

func TestFromReportRedactsCredentials(t *testing.T) {
	key := fakeKey()
	keyTrace := `{"type":"message_end","message":{"role":"user","text":"Call the API with the key."}}
{"type":"tool_execution_start","tool":"bash","arguments":{"command":"curl -H 'Authorization: Bearer ` + key + `' https://api.example.test/v1"}}
{"type":"tool_execution_end","tool":"bash","result":{"is_error":true,"exit_code":1}}
`
	report := matrixFixture(
		[]map[string]any{failedTask("fix-parse", "Fix JSON parse error", "coding", "eval-fix-parse-1")},
		nil,
	)
	reportPath, dir := fixtureRepo(t, report, map[string]string{"eval-fix-parse-1": keyTrace})

	result, err := FromReport(ReportOptions{
		ReportPath: reportPath,
		OutDir:     filepath.Join(dir, "drafts"),
		RepoRoot:   dir,
		Now:        fixedNow,
	})
	if err != nil {
		t.Fatalf("draft: %v", err)
	}
	if len(result.Drafts) != 1 {
		t.Fatalf("drafts = %v", result.Drafts)
	}
	data, err := os.ReadFile(result.Drafts[0].Path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	text := string(data)
	if strings.Contains(text, key) {
		t.Fatalf("the draft contains the key:\n%s", text)
	}
	if !strings.Contains(text, "[redacted]") {
		t.Fatalf("the draft has no redaction placeholder:\n%s", text)
	}
	if result.Drafts[0].Redactions < 1 {
		t.Fatalf("redactions = %d", result.Drafts[0].Redactions)
	}
}

func TestFromReportSlugRulesAndDuplicates(t *testing.T) {
	report := matrixFixture(
		[]map[string]any{
			// Illegal characters for a directory name: colons, slashes,
			// parentheses and a trailing exclamation mark.
			failedTask("bad-slug", "Fix: parse / v2 (draft)!", "coding", "eval-bad-1"),
			// Two tasks that want the same directory.
			failedTask("same-a", "Shared title", "coding", "eval-same-a-1"),
			failedTask("same-b", "Shared title", "coding", "eval-same-b-1"),
		},
		nil,
	)
	reportPath, dir := fixtureRepo(t, report, map[string]string{
		"eval-bad-1":    failingTrace,
		"eval-same-a-1": failingTrace,
		"eval-same-b-1": failingTrace,
	})
	outDir := filepath.Join(dir, "drafts")
	opts := ReportOptions{
		ReportPath: reportPath,
		OutDir:     outDir,
		RepoRoot:   dir,
		Now:        fixedNow,
	}
	result, err := FromReport(opts)
	if err != nil {
		t.Fatalf("draft: %v", err)
	}
	names := map[string]string{}
	for _, draft := range result.Drafts {
		names[draft.Task] = draft.Name
		data, err := os.ReadFile(draft.Path)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if !strings.Contains(string(data), "\nname: "+draft.Name+"\n") {
			t.Fatalf("the frontmatter name does not match the directory: %s", draft.Path)
		}
	}
	if got := names["coding/bad-slug"]; got != "fix-parse-v2-draft" {
		t.Fatalf("slug = %q", got)
	}
	if got := names["coding/same-a"]; got != "shared-title" {
		t.Fatalf("first duplicate = %q", got)
	}
	if got := names["coding/same-b"]; got != "shared-title-2" {
		t.Fatalf("second duplicate = %q", got)
	}

	// Re-running the same report rewrites the same files instead of filling
	// the tree with -3, -4 copies.
	again, err := FromReport(opts)
	if err != nil {
		t.Fatalf("second draft: %v", err)
	}
	for index, draft := range again.Drafts {
		if draft.Path != result.Drafts[index].Path {
			t.Fatalf("re-run moved %s: %s -> %s", draft.Task, result.Drafts[index].Path, draft.Path)
		}
	}
}

func TestFromReportRejectsReportsWithoutTasks(t *testing.T) {
	dir := t.TempDir()
	notAReport := filepath.Join(dir, "random.json")
	writeFile(t, notAReport, `{"hello":"world"}`)
	if _, err := FromReport(ReportOptions{ReportPath: notAReport, OutDir: filepath.Join(dir, "d")}); err == nil ||
		!strings.Contains(err.Error(), "not an eval report") {
		t.Fatalf("err = %v", err)
	}

	oldReport := filepath.Join(dir, "old.json")
	writeFile(t, oldReport, `{"schema_version":"1","suite_dir":"evals","summary":{"tasks":2}}`)
	if _, err := FromReport(ReportOptions{ReportPath: oldReport, OutDir: filepath.Join(dir, "d")}); err == nil ||
		!strings.Contains(err.Error(), "no tasks[]") {
		t.Fatalf("err = %v", err)
	}

	noneFailed := filepath.Join(dir, "green.json")
	writeFile(t, noneFailed, matrixFixture([]map[string]any{
		{"task_id": "green", "suite": "coding", "runs": 1, "passed": 1, "failed": 0},
	}, nil))
	result, err := FromReport(ReportOptions{
		ReportPath: noneFailed,
		OutDir:     filepath.Join(dir, "drafts"),
		RepoRoot:   dir,
	})
	if err != nil {
		t.Fatalf("a report with no failures is not an error: %v", err)
	}
	if len(result.Drafts) != 0 || result.Notice == "" {
		t.Fatalf("result = %+v", result)
	}
}

func TestFromReportRefusesDraftRootInsideSkillDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	report := matrixFixture(
		[]map[string]any{failedTask("fix-parse", "Fix JSON parse error", "coding", "eval-fix-parse-1")},
		nil,
	)
	reportPath, dir := fixtureRepo(t, report, map[string]string{"eval-fix-parse-1": failingTrace})

	// The install directory a person would copy a reviewed draft into: the
	// batch entry point must refuse it before it writes anything.
	installDir := filepath.Join(home, ".harness", "skills")
	result, err := FromReport(ReportOptions{
		ReportPath: reportPath,
		OutDir:     installDir,
		RepoRoot:   dir,
		Now:        fixedNow,
	})
	if err == nil {
		t.Fatal("writing into ~/.harness/skills must be refused")
	}
	if !strings.Contains(err.Error(), "skill install directory") {
		t.Fatalf("err = %v", err)
	}
	if len(result.Drafts) != 0 {
		t.Fatalf("drafts = %v", result.Drafts)
	}
	if entries, readErr := os.ReadDir(installDir); readErr == nil && len(entries) > 0 {
		t.Fatalf("the install directory was written: %v", entries)
	}
}

func TestFromReportPicksTheUsableTraceInARunDirectory(t *testing.T) {
	report := matrixFixture(
		[]map[string]any{failedTask("fix-parse", "Fix JSON parse error", "coding", "eval-fix-parse-1")},
		nil,
	)
	dir := t.TempDir()
	reportPath := filepath.Join(dir, "report.json")
	writeFile(t, reportPath, report)
	// A run directory with two event streams: a workflow log that is not an
	// agent trace, and the session log that is.
	runDir := filepath.Join(dir, "traces", "eval-fix-parse-1")
	writeFile(t, filepath.Join(runDir, "events.jsonl"), `{"type":"workflow_start","run_id":"eval-fix-parse-1"}`+"\n")
	session := filepath.Join(runDir, "20261203T090000-abcdef012345.jsonl")
	writeFile(t, session, failingTrace)

	result, err := FromReport(ReportOptions{
		ReportPath: reportPath,
		OutDir:     filepath.Join(dir, "drafts"),
		RepoRoot:   dir,
		Now:        fixedNow,
	})
	if err != nil {
		t.Fatalf("draft: %v", err)
	}
	if len(result.Drafts) != 1 || result.Drafts[0].Trace != session {
		t.Fatalf("drafts = %+v", result.Drafts)
	}
}

// TestFromReportPrefersTheRecordedTracePath reads the trace a report records
// (R6-9) even where the run-id search would not look, and falls back to the
// search when the recorded file is gone.
func TestFromReportPrefersTheRecordedTracePath(t *testing.T) {
	recorded := failedTask("fix-parse", "Fix JSON parse error", "coding", "eval-fix-parse-1")
	recorded["failed_traces"] = map[string]string{"eval-fix-parse-1": "kept/coding/eval-fix-parse-1.jsonl"}
	report := matrixFixture([]map[string]any{recorded}, nil)
	reportPath, dir := fixtureRepo(t, report, nil)
	writeFile(t, filepath.Join(dir, "kept", "coding", "eval-fix-parse-1.jsonl"), failingTrace)

	result, err := FromReport(ReportOptions{
		ReportPath: reportPath,
		OutDir:     filepath.Join(dir, "drafts"),
		RepoRoot:   dir,
		Now:        fixedNow,
	})
	if err != nil {
		t.Fatalf("draft: %v", err)
	}
	if len(result.Drafts) != 1 {
		t.Fatalf("drafts = %+v, skipped = %+v", result.Drafts, result.Skipped)
	}
	want := filepath.Join(dir, "kept", "coding", "eval-fix-parse-1.jsonl")
	if result.Drafts[0].Trace != want {
		t.Fatalf("trace = %q, want %q", result.Drafts[0].Trace, want)
	}

	// A recorded path that no longer exists falls back to the search.
	if err := os.Remove(want); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "traces", "eval-fix-parse-1.jsonl"), failingTrace)
	result, err = FromReport(ReportOptions{
		ReportPath: reportPath,
		OutDir:     filepath.Join(dir, "drafts-2"),
		RepoRoot:   dir,
		Now:        fixedNow,
	})
	if err != nil {
		t.Fatalf("draft after the move: %v", err)
	}
	if len(result.Drafts) != 1 || result.Drafts[0].Trace != filepath.Join(dir, "traces", "eval-fix-parse-1.jsonl") {
		t.Fatalf("fallback drafts = %+v, skipped = %+v", result.Drafts, result.Skipped)
	}
}

// TestFromReportReadsRunTracePath takes the path from runs[].trace_path when
// the task row records none.
func TestFromReportReadsRunTracePath(t *testing.T) {
	task := failedTask("fix-parse", "", "coding")
	report := matrixFixture([]map[string]any{task}, []map[string]any{{
		"task_id": "fix-parse", "suite": "coding", "run_id": "eval-fix-parse-1",
		"repeat": 1, "success": false, "trace_path": "elsewhere/run.jsonl",
	}})
	reportPath, dir := fixtureRepo(t, report, nil)
	writeFile(t, filepath.Join(dir, "elsewhere", "run.jsonl"), failingTrace)
	result, err := FromReport(ReportOptions{
		ReportPath: reportPath,
		OutDir:     filepath.Join(dir, "drafts"),
		RepoRoot:   dir,
		Now:        fixedNow,
	})
	if err != nil {
		t.Fatalf("draft: %v", err)
	}
	if len(result.Drafts) != 1 || result.Drafts[0].Trace != filepath.Join(dir, "elsewhere", "run.jsonl") {
		t.Fatalf("drafts = %+v, skipped = %+v", result.Drafts, result.Skipped)
	}
}
