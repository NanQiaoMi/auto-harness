package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const draftTrace = `{"type":"message_end","message":{"role":"user","text":"Fix the flaky pagination test."}}
{"type":"tool_execution_start","tool":"read","arguments":{"path":"pagination_test.go"}}
{"type":"tool_execution_end","tool":"read","result":{"is_error":false}}
{"type":"tool_execution_start","tool":"bash","arguments":{"command":"go test ./..."}}
{"type":"tool_execution_end","tool":"bash","result":{"is_error":false,"exit_code":0}}
`

func TestSkillDraftCommand(t *testing.T) {
	dir := t.TempDir()
	trace := filepath.Join(dir, "trace.jsonl")
	if err := os.WriteFile(trace, []byte(draftTrace), 0o644); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "SKILL.md")
	if code, err := runSkillCommand([]string{"draft", trace, "-o", output, "-name", "custom-skill"}); err != nil || code != 0 {
		t.Fatalf("draft: %v %d", err, code)
	}
	data, err := os.ReadFile(output)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	text := string(data)
	for _, want := range []string{"name: custom-skill", "## Steps", "`read`", "- `go test ./...`"} {
		if !strings.Contains(text, want) {
			t.Fatalf("draft lacks %q:\n%s", want, text)
		}
	}
}

func TestSkillDraftCommandRejectsBadInput(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.jsonl")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if code, err := runSkillCommand([]string{"draft", empty}); err == nil || code == 0 {
		t.Fatal("an empty trace must fail")
	}
	if code, err := runSkillCommand([]string{"draft"}); err == nil || code == 0 {
		t.Fatal("missing trace must fail")
	}
	if code, err := runSkillCommand([]string{"draft", empty, "-frobnicate"}); err == nil || code == 0 {
		t.Fatal("an unknown option must fail")
	}
	if code, err := runSkillCommand([]string{"nope"}); err == nil || code == 0 {
		t.Fatal("an unknown subcommand must fail")
	}
}

// cliFakeKey is built at run time on purpose: a literal that looks like a
// credential can be rewritten by tools that scrub their own logs, and a
// fixture whose value changes is not a fixture.
func cliFakeKey() string { return "sk-" + strings.Repeat("abcdef012345", 2) }

// batchReport is a matrix report with three failed tasks and one that passed.
const batchReport = `{
  "schema_version": "1",
  "generated_at": "2026-12-03T09:00:00Z",
  "entries": [{"name": "coding", "dir": "packs/coding/evals"}],
  "summary": {"tasks": 4},
  "tasks": [
    {"task_id": "fix-parse", "task_name": "Fix JSON parse error", "suite": "coding", "runs": 1, "passed": 0, "failed": 1, "failed_run_ids": ["eval-fix-parse-1"]},
    {"task_id": "fix-count", "task_name": "Fix off-by-one count", "suite": "coding", "runs": 1, "passed": 0, "failed": 1, "failed_run_ids": ["eval-fix-count-1"]},
    {"task_id": "add-csv", "task_name": "Sum CSV amounts", "suite": "coding", "runs": 1, "passed": 0, "failed": 1, "failed_run_ids": ["eval-add-csv-1"]},
    {"task_id": "green", "task_name": "A passing task", "suite": "coding", "runs": 1, "passed": 1, "failed": 0}
  ]
}`

// batchTrace is a failing run that also carries a fake key.
func batchTrace() string {
	return fmt.Sprintf(`{"type":"message_end","message":{"role":"user","text":"Fix the pagination test with key %s."}}
{"type":"tool_execution_start","tool":"bash","arguments":{"command":"go test ./... -run TestPagination"}}
{"type":"tool_execution_end","tool":"bash","result":{"is_error":true,"exit_code":1}}
`, cliFakeKey())
}

// writeBatchFixture writes the report and one trace per failed run.
func writeBatchFixture(t *testing.T) (reportPath, dir string) {
	t.Helper()
	dir = t.TempDir()
	reportPath = filepath.Join(dir, "eval-matrix.json")
	if err := os.WriteFile(reportPath, []byte(batchReport), 0o644); err != nil {
		t.Fatal(err)
	}
	traces := filepath.Join(dir, "traces")
	if err := os.MkdirAll(traces, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, runID := range []string{"eval-fix-parse-1", "eval-fix-count-1", "eval-add-csv-1"} {
		if err := os.WriteFile(filepath.Join(traces, runID+".jsonl"), []byte(batchTrace()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return reportPath, dir
}

func TestSkillDraftFromReportCommand(t *testing.T) {
	reportPath, dir := writeBatchFixture(t)
	out := filepath.Join(dir, "docs", "skill-drafts")
	code, err := runSkillCommand([]string{
		"draft", "--from-report", reportPath, "--failed", "--out", out,
	})
	if err != nil || code != 0 {
		t.Fatalf("draft: %v %d", err, code)
	}
	for _, name := range []string{"fix-json-parse-error", "fix-off-by-one-count", "sum-csv-amounts"} {
		path := filepath.Join(out, name, "SKILL.md")
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			t.Fatalf("read %s: %v", path, readErr)
		}
		text := string(data)
		for _, want := range []string{
			"name: " + name,
			"generated_from:",
			"  pack: coding",
			"  report: " + strconv.Quote(reportPath),
			"target_tasks:",
			"  - coding/add-csv",
		} {
			if !strings.Contains(text, want) {
				t.Fatalf("%s lacks %q:\n%s", name, want, text)
			}
		}
		// The trace carried a key: the file must not.
		if strings.Contains(text, cliFakeKey()) || !strings.Contains(text, "[redacted]") {
			t.Fatalf("%s was not redacted:\n%s", name, text)
		}
	}
	// Nothing is installed: the batch wrote only under the drafts root.
	if _, statErr := os.Stat(filepath.Join(dir, ".harness")); !os.IsNotExist(statErr) {
		t.Fatalf("the command touched .harness: %v", statErr)
	}
}

func TestSkillDraftFromReportRejectsInstallOption(t *testing.T) {
	reportPath, dir := writeBatchFixture(t)
	code, err := runSkillCommand([]string{
		"draft", "--from-report", reportPath, "--failed", "--out", filepath.Join(dir, "drafts"), "--install",
	})
	if err == nil || code == 0 {
		t.Fatal("an install switch must not exist")
	}
	if !strings.Contains(err.Error(), "unknown option") {
		t.Fatalf("err = %v", err)
	}
}

func TestSkillDraftFromReportRefusesSkillDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	reportPath, _ := writeBatchFixture(t)
	installDir := filepath.Join(home, ".harness", "skills")
	code, err := runSkillCommand([]string{
		"draft", "--from-report", reportPath, "--failed", "--out", installDir,
	})
	if err == nil || code == 0 {
		t.Fatal("writing into the install directory must fail")
	}
	if !strings.Contains(err.Error(), "skill install directory") {
		t.Fatalf("err = %v", err)
	}
	if entries, readErr := os.ReadDir(installDir); readErr == nil && len(entries) > 0 {
		t.Fatalf("the install directory was written: %v", entries)
	}
}

func TestSkillDraftFromReportNeedsFailedFlag(t *testing.T) {
	reportPath, dir := writeBatchFixture(t)
	code, err := runSkillCommand([]string{
		"draft", "--from-report", reportPath, "--out", filepath.Join(dir, "drafts"),
	})
	if err == nil || code == 0 {
		t.Fatal("--from-report without --failed must fail")
	}
	if !strings.Contains(err.Error(), "--failed") {
		t.Fatalf("err = %v", err)
	}
}

func TestSkillDraftFromReportSkipsTaskWithoutRunID(t *testing.T) {
	reportPath, dir := writeBatchFixture(t)
	// Strip the run ids of one task: the batch must report it and draft the
	// other two.
	data, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatal(err)
	}
	broken := strings.Replace(string(data),
		`"failed_run_ids": ["eval-add-csv-1"]`, `"failed_run_ids": []`, 1)
	if err := os.WriteFile(reportPath, []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(dir, "traces", "eval-add-csv-1.jsonl"))

	code, err := runSkillCommand([]string{
		"draft", "--from-report", reportPath, "--failed", "--out", filepath.Join(dir, "drafts"),
	})
	if err == nil || code == 0 {
		t.Fatal("a skipped task must be reported")
	}
	if !strings.Contains(err.Error(), "missing run_id") {
		t.Fatalf("err = %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "drafts", "fix-json-parse-error", "SKILL.md")); statErr != nil {
		t.Fatalf("the other tasks were not drafted: %v", statErr)
	}
}
