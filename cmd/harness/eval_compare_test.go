package main

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// captureStdout runs fn with os.Stdout replaced by a pipe and returns what it
// printed.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stdout
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = writer
	done := make(chan string, 1)
	go func() {
		data, _ := io.ReadAll(reader)
		done <- string(data)
	}()
	defer func() {
		os.Stdout = old
	}()
	fn()
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	out := <-done
	os.Stdout = old
	return out
}

// writeCompareTaskReport writes a single-suite report: one entry per task,
// "pass" or "fail".
func writeCompareTaskReport(t *testing.T, path string, tasks map[string]bool) {
	t.Helper()
	type taskJSON map[string]any
	var list []taskJSON
	passed := 0
	for id, ok := range tasks {
		entry := taskJSON{"task_id": id, "runs": 1, "passed": 0, "failed": 1, "pass_rate": 0}
		if ok {
			entry["passed"] = 1
			entry["failed"] = 0
			entry["pass_rate"] = 1
			passed++
		}
		list = append(list, entry)
	}
	report := map[string]any{
		"schema_version": "1.0",
		"generated_at":   "2026-12-03T00:00:00Z",
		"suite_dir":      "packs/coding/evals",
		"summary": map[string]any{
			"tasks": len(tasks), "runs": len(tasks), "passed": passed,
			"failed": len(tasks) - passed, "pass_rate": float64(passed) / float64(len(tasks)),
		},
		"tasks": list,
	}
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestEvalCompareCommandTable checks the CLI prints the flip table and the
// summary.
func TestEvalCompareCommandTable(t *testing.T) {
	dir := t.TempDir()
	before := filepath.Join(dir, "before.json")
	after := filepath.Join(dir, "after.json")
	writeCompareTaskReport(t, before, map[string]bool{"fix-parse": false, "fix-count": true})
	writeCompareTaskReport(t, after, map[string]bool{"fix-parse": true, "fix-count": false})

	var code int
	var err error
	out := captureStdout(t, func() {
		code, err = runEvalCommand([]string{"compare", before, after, "--per-task"})
	})
	if err != nil || code != 0 {
		t.Fatalf("compare: %v code=%d\n%s", err, code, out)
	}
	for _, want := range []string{"fix-parse", "fail", "pass", "fixed", "regressed", "summary  fixed=1 regressed=1"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output lacks %q:\n%s", want, out)
		}
	}
}

// TestEvalCompareCommandGateExitCodes is the gate contract at the CLI layer.
func TestEvalCompareCommandGateExitCodes(t *testing.T) {
	dir := t.TempDir()
	// A regression: exit 1.
	before := filepath.Join(dir, "regress-before.json")
	after := filepath.Join(dir, "regress-after.json")
	writeCompareTaskReport(t, before, map[string]bool{"task": true})
	writeCompareTaskReport(t, after, map[string]bool{"task": false})
	var code int
	var err error
	out := captureStdout(t, func() {
		code, err = runEvalCommand([]string{"compare", before, after, "--gate"})
	})
	if code != 1 || err == nil {
		t.Fatalf("a regression must exit 1: code=%d err=%v\n%s", code, err, out)
	}
	if !strings.Contains(err.Error(), "regressed") || !strings.Contains(out, "FAILED") {
		t.Fatalf("gate failure must explain itself: err=%v\n%s", err, out)
	}
	// Without --gate the same pair is not a decision: exit 0.
	var plainCode int
	var plainErr error
	captureStdout(t, func() {
		plainCode, plainErr = runEvalCommand([]string{"compare", before, after})
	})
	if plainErr != nil || plainCode != 0 {
		t.Fatalf("without --gate: code=%d err=%v", plainCode, plainErr)
	}

	// Only fixed: exit 0.
	fixedBefore := filepath.Join(dir, "fixed-before.json")
	fixedAfter := filepath.Join(dir, "fixed-after.json")
	writeCompareTaskReport(t, fixedBefore, map[string]bool{"task": false, "other": false})
	writeCompareTaskReport(t, fixedAfter, map[string]bool{"task": true, "other": false})
	out = captureStdout(t, func() {
		code, err = runEvalCommand([]string{"compare", fixedBefore, fixedAfter, "--gate"})
	})
	if err != nil || code != 0 {
		t.Fatalf("only fixes must pass the gate: code=%d err=%v\n%s", code, err, out)
	}
	if !strings.Contains(out, "gate     passed") {
		t.Fatalf("output = %s", out)
	}

	// A missing report is a read failure: exit 1 even without --gate.
	if code, err := runEvalCommand([]string{"compare", filepath.Join(dir, "missing.json"), after}); err == nil || code == 0 {
		t.Fatalf("a missing report must fail: code=%d err=%v", code, err)
	}
}

// TestEvalCompareCommandLegacyReport: an old report pair loads, prints the
// missing-detail notice and does not panic.
func TestEvalCompareCommandLegacyReport(t *testing.T) {
	dir := t.TempDir()
	legacy := map[string]any{
		"schema_version": "1.0",
		"entries":        []any{map[string]any{"name": "workflow-core", "tasks": 1, "passed": 1, "pass_rate": 1}},
		"summary":        map[string]any{"suites": 1, "tasks": 1, "passed": 1, "pass_rate": 1},
	}
	data, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	before := filepath.Join(dir, "legacy-before.json")
	after := filepath.Join(dir, "legacy-after.json")
	for _, path := range []string{before, after} {
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var code int
	out := captureStdout(t, func() {
		code, err = runEvalCommand([]string{"compare", before, after, "--per-task"})
	})
	if err != nil || code != 0 {
		t.Fatalf("legacy compare: code=%d err=%v\n%s", code, err, out)
	}
	if !strings.Contains(out, "缺逐任务数据") {
		t.Fatalf("the legacy comparison must say what is missing:\n%s", out)
	}
	// The degraded comparison must not print an empty table: a header with
	// no rows would look like "nothing changed".
	if strings.Contains(out, "task") && strings.Contains(out, "before  after") {
		t.Fatalf("an empty table was printed:\n%s", out)
	}

	// --gate without per-task detail fails closed.
	var gateCode int
	var gateErr error
	captureStdout(t, func() {
		gateCode, gateErr = runEvalCommand([]string{"compare", before, after, "--gate"})
	})
	if gateCode != 1 || gateErr == nil {
		t.Fatalf("gate without per-task data: code=%d err=%v", gateCode, gateErr)
	}
}

// TestEvalCompareCommandJSON checks the machine-readable form.
func TestEvalCompareCommandJSON(t *testing.T) {
	dir := t.TempDir()
	before := filepath.Join(dir, "json-before.json")
	after := filepath.Join(dir, "json-after.json")
	writeCompareTaskReport(t, before, map[string]bool{"a": false, "b": true})
	writeCompareTaskReport(t, after, map[string]bool{"a": true, "b": true})
	var code int
	var err error
	out := captureStdout(t, func() {
		code, err = runEvalCommand([]string{"compare", before, after, "--json"})
	})
	if err != nil || code != 0 {
		t.Fatalf("compare --json: code=%d err=%v", code, err)
	}
	var report struct {
		Before  string `json:"before"`
		After   string `json:"after"`
		PerTask []struct {
			Task string `json:"task"`
			Flip string `json:"flip"`
		} `json:"per_task"`
		Summary map[string]int `json:"summary"`
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out)
	}
	if report.Before != before || report.After != after {
		t.Fatalf("report = %+v", report)
	}
	if len(report.PerTask) != 2 || report.Summary["fixed"] != 1 || report.Summary["still_passing"] != 1 {
		t.Fatalf("report = %+v", report)
	}
}

// TestParseCompareArgs covers the option parser.
func TestParseCompareArgs(t *testing.T) {
	flags, err := parseCompareArgs([]string{"a.json", "--per-task", "b.json", "--gate", "--json"})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if flags.Before != "a.json" || flags.After != "b.json" || !flags.PerTask || !flags.Gate || !flags.JSON {
		t.Fatalf("flags = %+v", flags)
	}
	if _, err := parseCompareArgs([]string{"only-one.json"}); err == nil {
		t.Fatal("one report must fail")
	}
	if _, err := parseCompareArgs([]string{"a.json", "b.json", "--frobnicate"}); err == nil {
		t.Fatal("an unknown flag must fail")
	}
}

// TestEvalCompareBinaryExitCodes runs the built harness: the exit codes above
// are proven through the real process, not only through an in-process call.
func TestEvalCompareBinaryExitCodes(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the harness binary; skipped in -short")
	}
	moduleRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(t.TempDir(), "harness")
	if runtime.GOOS == "windows" {
		// exec finds a program on Windows only by its extension.
		binary += ".exe"
	}
	build := exec.Command("go", "build", "-o", binary, "./cmd/harness")
	build.Dir = moduleRoot
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	dir := t.TempDir()
	before := filepath.Join(dir, "before.json")
	after := filepath.Join(dir, "after.json")
	writeCompareTaskReport(t, before, map[string]bool{"task": true})
	writeCompareTaskReport(t, after, map[string]bool{"task": false})

	regressed := exec.Command(binary, "eval", "compare", before, after, "--gate")
	out, err := regressed.CombinedOutput()
	if err == nil {
		t.Fatalf("a regression must exit non-zero:\n%s", out)
	}
	exitErr, ok := err.(*exec.ExitError)
	if !ok || exitErr.ExitCode() != 1 {
		t.Fatalf("exit = %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "regressed") {
		t.Fatalf("output = %s", out)
	}

	if err := os.WriteFile(after, []byte(`{"suite_dir":"x","summary":{"tasks":1,"runs":1,"passed":1,"pass_rate":1},"tasks":[{"task_id":"task","runs":1,"passed":1,"pass_rate":1}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	passed := exec.Command(binary, "eval", "compare", before, after, "--gate", "--per-task")
	out, err = passed.CombinedOutput()
	if err != nil {
		t.Fatalf("an unchanged task must exit 0: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "gate     passed") {
		t.Fatalf("output = %s", out)
	}
}
