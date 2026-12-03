package main

import (
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/NanQiaoMi/auto-harness/audit"
)

// auditLogWithoutPruneRecord writes a rotated log and then removes its oldest
// generation: the shape a keep_files run left behind before prune entries
// existed, and the shape an attacker deleting history leaves behind.
func auditLogWithoutPruneRecord(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.jsonl")
	logger, err := audit.OpenWithOptions(path, audit.Options{MaxFileBytes: 400})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	logger.SetClock(func() time.Time { return time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC) })
	for index := 0; index < 12; index++ {
		if _, err := logger.Log(audit.KindTool, "read", "ok", "cli fixture detail"); err != nil {
			t.Fatalf("log: %v", err)
		}
	}
	if err := logger.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	rotated, err := filepath.Glob(filepath.Join(dir, "audit.*.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(rotated)
	if len(rotated) < 3 {
		t.Fatalf("expected several generations, got %v", rotated)
	}
	if err := os.Remove(rotated[0]); err != nil {
		t.Fatalf("remove %s: %v", rotated[0], err)
	}
	return path
}

// captureOutput runs fn with stdout and stderr pointed at a pipe and returns
// what it printed.
func captureOutput(t *testing.T, fn func()) string {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	originalOut, originalErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = writer, writer
	done := make(chan string, 1)
	go func() {
		data, _ := io.ReadAll(reader)
		done <- string(data)
	}()
	fn()
	os.Stdout, os.Stderr = originalOut, originalErr
	if err := writer.Close(); err != nil {
		t.Fatalf("close pipe: %v", err)
	}
	output := <-done
	if err := reader.Close(); err != nil {
		t.Fatalf("close reader: %v", err)
	}
	return output
}

// TestAuditVerifyAllowLegacyPruneFlag checks the switch is off by default and
// is the only way the CLI accepts a gap with no prune entry.
func TestAuditVerifyAllowLegacyPruneFlag(t *testing.T) {
	path := auditLogWithoutPruneRecord(t)

	type result struct {
		code int
		err  error
	}
	var strict result
	strictOutput := captureOutput(t, func() {
		strict.code, strict.err = runAuditVerify([]string{path})
	})
	if strict.code != 1 || strict.err == nil {
		t.Fatalf("verify without the flag = %d, %v; want a failure", strict.code, strict.err)
	}
	if !strings.Contains(strict.err.Error(), "no prune record") {
		t.Fatalf("error = %v, want it to name the missing prune record", strict.err)
	}
	if !strings.Contains(strictOutput, `"valid": false`) {
		t.Fatalf("report = %s, want valid false", strictOutput)
	}

	var legacy result
	legacyOutput := captureOutput(t, func() {
		legacy.code, legacy.err = runAuditVerify([]string{"-allow-legacy-prune", path})
	})
	if legacy.code != 0 || legacy.err != nil {
		t.Fatalf("verify with -allow-legacy-prune = %d, %v; want success", legacy.code, legacy.err)
	}
	if !strings.Contains(legacyOutput, `"legacy_prune": true`) {
		t.Fatalf("report = %s, want legacy_prune true", legacyOutput)
	}
	if !strings.Contains(legacyOutput, "accepted missing history") {
		t.Fatalf("output = %s, want the acceptance called out on stderr", legacyOutput)
	}

	// A typo is an error, not a path: otherwise the misspelling would verify
	// the default log and read like a pass.
	if code, err := runAuditVerify([]string{"-allow-legacy-pruen", path}); code != 1 || err == nil {
		t.Fatalf("unknown option = %d, %v; want a failure", code, err)
	}
	var helpRun result
	help := captureOutput(t, func() {
		helpRun.code, helpRun.err = runAuditCommand([]string{"help"})
	})
	if helpRun.code != 0 || helpRun.err != nil {
		t.Fatalf("help = %d, %v", helpRun.code, helpRun.err)
	}
	if !strings.Contains(help, "-allow-legacy-prune") {
		t.Fatalf("usage does not mention the flag:\n%s", help)
	}
}
