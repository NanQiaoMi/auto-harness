package eval

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// requirePOSIXShell skips a test whose fixture needs a POSIX shell: the
// fake harness it spawns instead of the real binary is a #!/bin/sh script.
// Windows runs child processes through cmd.exe, so the script cannot stand
// in for the harness there and the run fails before any check executes.
func requirePOSIXShell(t *testing.T, what string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skipf("needs a POSIX shell: %s is a #!/bin/sh script; Windows runs child processes through cmd.exe", what)
	}
}

const fakeHarness = `#!/bin/sh
cat <<'JSON'
{"schema_version":"1.0","type":"session","id":"fake","timestamp":"2026-01-01T00:00:00Z"}
{"type":"turn_end"}
{"type":"fallback","fallback":{"from":"primary","to":"backup"}}
{"type":"fallback","fallback":{"from":"backup","to":"third","skipped":true}}
{"type":"agent_end","usage":{"inputTokens":1000,"outputTokens":500,"cacheReadTokens":200,"cacheWriteTokens":100}}
{"type":"agent_settled"}
JSON
exit 0
`

func writeFakeHarness(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-harness")
	if err := os.WriteFile(path, []byte(fakeHarness), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeSuite(t *testing.T, task map[string]any, fixture map[string]string) string {
	t.Helper()
	root := t.TempDir()
	taskDir := filepath.Join(root, "task")
	workspace := filepath.Join(taskDir, "workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range fixture {
		path := filepath.Join(workspace, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	data, err := json.MarshalIndent(task, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(taskDir, "task.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestRunSuitePassesAndWritesReports(t *testing.T) {
	requirePOSIXShell(t, "the fake harness")
	root := writeSuite(t, map[string]any{
		"schema_version": 1,
		"id":             "smoke",
		"suite":          "unit",
		"prompt":         "check the file",
		"model":          "claude-haiku-5-5",
		"repeats":        2,
		"checks": []any{
			map[string]any{"type": "file_exists", "path": "hello.txt"},
			map[string]any{"type": "command", "command": "test -f hello.txt"},
		},
	}, map[string]string{"hello.txt": "hi"})

	reportPath := filepath.Join(t.TempDir(), "report.json")
	markdownPath := filepath.Join(t.TempDir(), "report.md")
	report, err := RunSuite(context.Background(), Options{
		Dir:            root,
		ReportPath:     reportPath,
		MarkdownPath:   markdownPath,
		HarnessPath:    writeFakeHarness(t),
		HarnessVersion: "test",
		Out:            io.Discard,
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.Summary.Runs != 2 || report.Summary.Passed != 2 || report.Summary.Failed != 0 {
		t.Fatalf("summary = %+v", report.Summary)
	}
	if report.Summary.PassRate != 1 {
		t.Fatalf("pass rate = %v, want 1", report.Summary.PassRate)
	}
	if report.Summary.CostKnownRuns != 2 || report.Summary.TotalCostUSD <= 0 {
		t.Fatalf("cost summary = %+v", report.Summary)
	}
	if len(report.Runs) != 2 || !report.Runs[0].Settled || report.Runs[0].Turns != 1 {
		t.Fatalf("runs = %+v", report.Runs)
	}
	if report.Runs[0].Usage.CacheReadTokens != 200 || report.Runs[0].Usage.CacheWriteTokens != 100 {
		t.Fatalf("cache usage = %+v", report.Runs[0].Usage)
	}
	if report.Runs[0].Fallbacks != 1 || len(report.Runs[0].FallbackModels) != 1 || report.Runs[0].FallbackModels[0] != "backup" {
		t.Fatalf("fallbacks = %d %v", report.Runs[0].Fallbacks, report.Runs[0].FallbackModels)
	}
	if report.Summary.CacheReadTokens != 400 || report.Summary.CacheWriteTokens != 200 {
		t.Fatalf("cache summary = %+v", report.Summary)
	}
	if report.Summary.CacheHitRate <= 0 || report.Summary.CacheHitRate >= 1 {
		t.Fatalf("cache hit rate = %v", report.Summary.CacheHitRate)
	}
	if report.Summary.CacheSavingsKnownRuns != 2 || report.Summary.CacheSavingsUSD <= 0 {
		t.Fatalf("cache savings = %#v", report.Summary)
	}

	data, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Report
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Summary.Passed != 2 {
		t.Fatalf("decoded report = %+v", decoded.Summary)
	}
	markdown, err := os.ReadFile(markdownPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(markdown), "smoke") || !strings.Contains(string(markdown), "pass rate") ||
		!strings.Contains(string(markdown), "Cache:") || !strings.Contains(string(markdown), "Cache hit") {
		t.Fatalf("markdown report missing expected content:\n%s", markdown)
	}
}

func TestRunSuiteReportsFailedCheck(t *testing.T) {
	root := writeSuite(t, map[string]any{
		"schema_version": 1,
		"id":             "failing",
		"prompt":         "this will fail",
		"checks": []any{
			map[string]any{"type": "file_exists", "path": "missing.txt"},
		},
	}, map[string]string{"hello.txt": "hi"})

	report, err := RunSuite(context.Background(), Options{
		Dir:         root,
		ReportPath:  filepath.Join(t.TempDir(), "report.json"),
		HarnessPath: writeFakeHarness(t),
		Out:         io.Discard,
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.Summary.Failed != 1 || report.Summary.Passed != 0 {
		t.Fatalf("summary = %+v", report.Summary)
	}
	if report.Runs[0].Success {
		t.Fatal("run marked successful despite a failing check")
	}
	if len(report.Runs[0].Checks) != 1 || report.Runs[0].Checks[0].Passed {
		t.Fatalf("checks = %+v", report.Runs[0].Checks)
	}
}

func TestRunSuiteFilter(t *testing.T) {
	root := writeSuite(t, map[string]any{
		"schema_version": 1,
		"id":             "smoke",
		"suite":          "unit",
		"prompt":         "check",
		"checks": []any{
			map[string]any{"type": "file_exists", "path": "hello.txt"},
		},
	}, map[string]string{"hello.txt": "hi"})
	if _, err := RunSuite(context.Background(), Options{
		Dir:         root,
		Filter:      "no-such-task",
		HarnessPath: writeFakeHarness(t),
		Out:         io.Discard,
	}); err == nil {
		t.Fatal("want an error when the filter matches nothing")
	}
}

func TestJudgeModelPrecedence(t *testing.T) {
	cases := []struct {
		check, task, utility, want string
	}{
		{"check-model", "task-model", "utility-model", "check-model"},
		{"", "task-model", "utility-model", "task-model"},
		{"", "", "utility-model", "utility-model"},
		{"", "", "  utility-model  ", "utility-model"},
		{"", "", "", ""},
	}
	for _, c := range cases {
		if got := judgeModelFor(c.check, c.task, c.utility); got != c.want {
			t.Errorf("judgeModelFor(%q, %q, %q) = %q, want %q",
				c.check, c.task, c.utility, got, c.want)
		}
	}
}

func TestParseStreamCollectsUsageAndSettlement(t *testing.T) {
	stats := parseStream([]byte(strings.Join([]string{
		`{"type":"session"}`,
		`{"type":"turn_end"}`,
		`{"type":"tool_execution_start","toolCall":{"id":"1","name":"bash"}}`,
		`{"type":"tool_execution_end","toolCall":{"id":"1","name":"bash"},"result":{"content":"bad","isError":true}}`,
		`{"type":"retry"}`,
		`{"type":"fallback","fallback":{"from":"a","to":"b"}}`,
		`{"type":"fallback","fallback":{"from":"b","to":"c","skipped":true}}`,
		`{"type":"fallback","fallback":{"from":"c","exhausted":true}}`,
		`{"type":"agent_end","usage":{"inputTokens":10,"outputTokens":4,"cacheReadTokens":3,"cacheWriteTokens":2}}`,
		`{"type":"message_end","message":{"role":"assistant","content":"done"}}`,
		`{"type":"agent_settled"}`,
		`not json`,
	}, "\n")))
	if !stats.Header || !stats.Settled || stats.Turns != 1 || stats.ToolCalls != 1 || stats.ToolErrors != 1 || stats.Retries != 1 {
		t.Fatalf("stats = %+v", stats)
	}
	if stats.Usage.InputTokens != 10 || stats.Usage.CacheReadTokens != 3 || stats.Usage.CacheWriteTokens != 2 {
		t.Fatalf("usage = %+v", stats.Usage)
	}
	if stats.FinalText != "done" {
		t.Fatalf("final text = %q", stats.FinalText)
	}
	if stats.Fallbacks != 1 || len(stats.FallbackModels) != 1 || stats.FallbackModels[0] != "b" {
		t.Fatalf("fallbacks = %d %v", stats.Fallbacks, stats.FallbackModels)
	}
	if stats.Malformed != 1 {
		t.Fatalf("malformed = %d, want 1", stats.Malformed)
	}
}

func TestExtraArgsReachChildRuns(t *testing.T) {
	requirePOSIXShell(t, "the fake harness")
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args.txt")
	script := `#!/bin/sh
printf '%s\n' "$@" > "$ARGS_FILE"
cat <<'JSON'
{"schema_version":"1.0","type":"session","id":"fake","timestamp":"2026-01-01T00:00:00Z"}
{"type":"turn_end"}
{"type":"agent_end","usage":{"inputTokens":1,"outputTokens":1}}
{"type":"agent_settled"}
JSON
exit 0
`
	harness := filepath.Join(dir, "fake-harness")
	if err := os.WriteFile(harness, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	root := writeSuite(t, map[string]any{
		"schema_version": 1,
		"id":             "args",
		"suite":          "unit",
		"prompt":         "do nothing",
		"checks": []any{
			map[string]any{"type": "file_exists", "path": "hello.txt"},
		},
	}, map[string]string{"hello.txt": "hi"})

	if _, err := RunSuite(context.Background(), Options{
		Dir:         root,
		HarnessPath: harness,
		ExtraArgs:   []string{"-pack", "/tmp/example-pack"},
		Env:         []string{"ARGS_FILE=" + argsFile},
	}); err != nil {
		t.Fatalf("RunSuite: %v", err)
	}
	data, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read child args: %v", err)
	}
	args := string(data)
	if !strings.Contains(args, "-pack\n/tmp/example-pack\n") {
		t.Fatalf("child args = %q, want the pack activation flags", args)
	}
}
