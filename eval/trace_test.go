package eval

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/skilldraft"
)

// traceKey is credential-shaped so the redactor must catch it. It is built at
// run time so no key-shaped literal sits in the source.
func traceKey() string { return "sk-" + strings.Repeat("0123456789", 3) }

// writeTraceHarness writes a fake harness whose stream has a procedure a
// skill draft can be read from, a key and a password= pair inside JSON
// strings, so redaction must keep every line valid JSON.
func writeTraceHarness(t *testing.T) string {
	t.Helper()
	script := `#!/bin/sh
cat <<'JSON'
{"schema_version":"1.0","type":"session","id":"fake","timestamp":"2026-01-01T00:00:00Z"}
{"type":"message_end","message":{"role":"user","text":"Fix the flaky test."}}
{"type":"tool_execution_start","tool":"read","arguments":{"path":"hello.txt"}}
{"type":"tool_execution_end","tool":"read","result":{"is_error":false}}
{"type":"tool_execution_start","tool":"bash","arguments":{"command":"curl -H 'Authorization: Bearer KEY' https://api.example.test password=hunter2hunter2"}}
{"type":"tool_execution_end","tool":"bash","result":{"is_error":true,"exit_code":1}}
{"type":"agent_end","usage":{"inputTokens":10,"outputTokens":5}}
{"type":"agent_settled"}
JSON
exit 0
`
	script = strings.Replace(script, "KEY", traceKey(), 1)
	path := filepath.Join(t.TempDir(), "fake-harness")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// writeTraceSuite writes one suite with a passing and a failing task.
func writeTraceSuite(t *testing.T, dir string) {
	t.Helper()
	tasks := map[string]string{
		"passes": `{"schema_version": 1, "id": "passes", "prompt": "x",
		  "checks": [{"type": "file_exists", "path": "hello.txt"}]}`,
		"fails": `{"schema_version": 1, "id": "fails", "name": "Fix the flaky test", "prompt": "x",
		  "checks": [{"type": "file_exists", "path": "missing.txt"}]}`,
	}
	for name, task := range tasks {
		taskDir := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Join(taskDir, "workspace"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(taskDir, "workspace", "hello.txt"), []byte("hi"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(taskDir, "task.json"), []byte(task), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// listTraces returns every .jsonl under dir, relative and slash-separated.
func listTraces(t *testing.T, dir string) []string {
	t.Helper()
	var found []string
	_ = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && strings.HasSuffix(path, ".jsonl") {
			rel, _ := filepath.Rel(dir, path)
			found = append(found, filepath.ToSlash(rel))
		}
		return nil
	})
	return found
}

func runTraceSuite(t *testing.T, mode TraceMode, withReport bool) (*Report, string) {
	t.Helper()
	requirePOSIXShell(t, "the fake harness")
	suite := t.TempDir()
	writeTraceSuite(t, suite)
	reportDir := t.TempDir()
	opts := Options{
		Dir:         suite,
		HarnessPath: writeTraceHarness(t),
		TraceMode:   mode,
		Out:         io.Discard,
	}
	if withReport {
		opts.ReportPath = filepath.Join(reportDir, "report.json")
	}
	report, err := RunSuite(context.Background(), opts)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if report.Summary.Passed != 1 || report.Summary.Failed != 1 {
		t.Fatalf("summary = %+v, want one pass and one fail", report.Summary)
	}
	return report, reportDir
}

func runByTask(t *testing.T, report *Report, taskID string) RunResult {
	t.Helper()
	for _, run := range report.Runs {
		if run.TaskID == taskID {
			return run
		}
	}
	t.Fatalf("no run for %s in %+v", taskID, report.Runs)
	return RunResult{}
}

func TestRunSuiteKeepsOnlyTheFailedTraceByDefault(t *testing.T) {
	report, reportDir := runTraceSuite(t, "", true)

	traces := listTraces(t, reportDir)
	if len(traces) != 1 {
		t.Fatalf("traces = %v, want exactly one", traces)
	}
	failed := runByTask(t, report, "fails")
	want := "traces/" + failed.RunID + ".jsonl"
	if failed.TracePath != want || traces[0] != want {
		t.Fatalf("trace_path = %q, file = %q, want %q", failed.TracePath, traces[0], want)
	}
	if passed := runByTask(t, report, "passes"); passed.TracePath != "" {
		t.Fatalf("a passing run kept a trace: %q", passed.TracePath)
	}
	if failed.Error != "" && strings.Contains(failed.Error, "keep trace") {
		t.Fatalf("keeping the trace failed: %s", failed.Error)
	}

	// The report on disk records the path on the run and on the task.
	raw, err := os.ReadFile(filepath.Join(reportDir, "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var loaded Report
	if err := json.Unmarshal(raw, &loaded); err != nil {
		t.Fatalf("load: %v", err)
	}
	var summary *TaskSummary
	for index := range loaded.Tasks {
		if loaded.Tasks[index].TaskID == "fails" {
			summary = &loaded.Tasks[index]
		}
	}
	if summary == nil || summary.FailedTraces[failed.RunID] != want {
		t.Fatalf("failed_traces = %+v", summary)
	}

	data, err := os.ReadFile(filepath.Join(reportDir, filepath.FromSlash(want)))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if strings.Contains(text, traceKey()) || strings.Contains(text, "hunter2hunter2") {
		t.Fatalf("the kept trace holds a credential:\n%s", text)
	}
	if !strings.Contains(text, "[redacted]") {
		t.Fatalf("the kept trace has no redaction placeholder:\n%s", text)
	}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	lines := 0
	for scanner.Scan() {
		lines++
		if !json.Valid(scanner.Bytes()) {
			t.Fatalf("line %d is not JSON after redaction: %s", lines, scanner.Text())
		}
	}
	if lines < 6 {
		t.Fatalf("the kept trace has %d lines", lines)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(reportDir, filepath.FromSlash(want)))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("trace mode = %v, want 0600", info.Mode().Perm())
		}
	}
}

func TestRunSuiteTraceModes(t *testing.T) {
	t.Run("all", func(t *testing.T) {
		report, reportDir := runTraceSuite(t, TraceAll, true)
		if traces := listTraces(t, reportDir); len(traces) != 2 {
			t.Fatalf("traces = %v, want two", traces)
		}
		if runByTask(t, report, "passes").TracePath == "" {
			t.Fatal("-traces all did not record the passing run")
		}
	})
	t.Run("none", func(t *testing.T) {
		report, reportDir := runTraceSuite(t, TraceNone, true)
		if _, err := os.Stat(filepath.Join(reportDir, "traces")); !os.IsNotExist(err) {
			t.Fatalf("-traces none created the traces directory: %v", err)
		}
		for _, run := range report.Runs {
			if run.TracePath != "" {
				t.Fatalf("-traces none recorded %q", run.TracePath)
			}
		}
	})
	t.Run("no report", func(t *testing.T) {
		report, _ := runTraceSuite(t, TraceFailed, false)
		for _, run := range report.Runs {
			if run.TracePath != "" {
				t.Fatalf("a run without a report kept %q", run.TracePath)
			}
		}
	})
}

func TestParseTraceMode(t *testing.T) {
	for input, want := range map[string]TraceMode{"": TraceFailed, "failed": TraceFailed, " ALL ": TraceAll, "none": TraceNone} {
		got, err := ParseTraceMode(input)
		if err != nil || got != want {
			t.Fatalf("ParseTraceMode(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
	if _, err := ParseTraceMode("some"); err == nil {
		t.Fatal("an unknown mode was accepted")
	}
	if _, err := RunSuite(context.Background(), Options{Dir: t.TempDir(), TraceMode: "some", Out: io.Discard}); err == nil {
		t.Fatal("RunSuite accepted an unknown trace mode")
	}
}

func TestRedactStreamKeepsCleanLinesByteForByte(t *testing.T) {
	redactor := skilldraft.NewRedactor()
	clean := "{\"type\":\"turn_end\",  \"spaced\": 1}\r\nnot json at all\n"
	if got := string(redactStream([]byte(clean), redactor)); got != clean {
		t.Fatalf("clean stream changed:\n%q\n%q", clean, got)
	}
	dirty := "plain text password=hunter2hunter2 tail\n"
	if got := string(redactStream([]byte(dirty), redactor)); strings.Contains(got, "hunter2hunter2") {
		t.Fatalf("a text line kept the password: %q", got)
	}
}

// TestMatrixTracesDoNotCollide runs two suites whose tasks share an id and
// run id: each suite keeps its trace in its own directory, and a skill draft
// from the matrix report finds both through the recorded paths alone.
func TestMatrixTracesDoNotCollide(t *testing.T) {
	requirePOSIXShell(t, "the fake harness")
	root := t.TempDir()
	for _, pack := range []string{"coding", "ops"} {
		dir := filepath.Join(root, pack, "evals", "shared")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		task := `{"schema_version": 1, "id": "shared", "name": "Shared task", "prompt": "x",
		  "checks": [{"type": "file_exists", "path": "missing.txt"}]}`
		if err := os.WriteFile(filepath.Join(dir, "task.json"), []byte(task), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	reportDir := t.TempDir()
	reportPath := filepath.Join(reportDir, "eval-matrix.json")
	report, err := RunMatrix(context.Background(), MatrixOptions{
		Roots:      []string{root},
		ReportPath: reportPath,
		SuiteOptions: Options{
			HarnessPath: writeTraceHarness(t),
			Out:         io.Discard,
		},
	})
	if err != nil {
		t.Fatalf("matrix: %v", err)
	}
	traces := listTraces(t, reportDir)
	if len(traces) != 2 || traces[0] == traces[1] {
		t.Fatalf("traces = %v, want one per suite", traces)
	}
	recorded := map[string]bool{}
	for _, task := range report.Tasks {
		for _, path := range task.FailedTraces {
			if !strings.HasPrefix(path, "traces/"+task.Suite+"/") {
				t.Fatalf("suite %s recorded %q", task.Suite, path)
			}
			recorded[path] = true
		}
	}
	if len(recorded) != 2 {
		t.Fatalf("recorded paths = %v", recorded)
	}

	// The traces sit under traces/<suite>/, where the run-id search does not
	// look: the drafts can only come from the recorded paths.
	result, err := skilldraft.FromReport(skilldraft.ReportOptions{
		ReportPath: reportPath,
		OutDir:     filepath.Join(reportDir, "drafts"),
		RepoRoot:   reportDir,
	})
	if err != nil {
		t.Fatalf("draft: %v", err)
	}
	if len(result.Drafts) != 2 {
		t.Fatalf("drafts = %+v, skipped = %+v", result.Drafts, result.Skipped)
	}
	for _, draft := range result.Drafts {
		data, err := os.ReadFile(draft.Path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), traceKey()) {
			t.Fatalf("draft %s holds the key", draft.Path)
		}
	}
}

func TestUniqueTraceSegment(t *testing.T) {
	used := map[string]bool{}
	for _, tc := range []struct{ name, want string }{
		{"coding", "coding"},
		{"coding", "coding-2"},
		{"a/b c", "a-b-c"},
		{"..", "suite"},
		{"", "suite-2"},
	} {
		if got := uniqueTraceSegment(tc.name, used); got != tc.want {
			t.Fatalf("uniqueTraceSegment(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}
