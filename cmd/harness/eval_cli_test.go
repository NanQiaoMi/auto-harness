package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseMatrixArgsDefaults(t *testing.T) {
	opts, err := parseMatrixArgs([]string{})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(opts.Roots) != 1 || opts.Roots[0] != "packs" {
		t.Fatalf("roots = %v", opts.Roots)
	}
	if opts.ReportPath != "eval-matrix.json" {
		t.Fatalf("report = %q", opts.ReportPath)
	}
}

func TestParseMatrixArgsFull(t *testing.T) {
	opts, err := parseMatrixArgs([]string{
		"-root", "packs,evals", "-report", "/tmp/r.json", "-markdown", "/tmp/r.md",
		"-baseline", "/tmp/b.json", "-gate", "-parallel", "2", "-filter", "go",
	})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if strings.Join(opts.Roots, ",") != "packs,evals" {
		t.Fatalf("roots = %v", opts.Roots)
	}
	if !opts.Gate || opts.Baseline != "/tmp/b.json" || opts.SuiteOptions.Parallel != 2 {
		t.Fatalf("opts = %+v", opts)
	}
	if opts.SuiteOptions.Filter != "go" || opts.MarkdownPath != "/tmp/r.md" {
		t.Fatalf("opts = %+v", opts)
	}
}

func TestParseMatrixArgsRejectsUnknown(t *testing.T) {
	if _, err := parseMatrixArgs([]string{"-frobnicate"}); err == nil {
		t.Fatal("an unknown option must fail")
	}
	if _, err := parseMatrixArgs([]string{"-root"}); err == nil {
		t.Fatal("a flag without a value must fail")
	}
	if _, err := parseMatrixArgs([]string{"-parallel", "many"}); err == nil {
		t.Fatal("a non-numeric parallel must fail")
	}
}

func TestEvalCommandUsage(t *testing.T) {
	if code, _ := runEvalCommand(nil); code == 0 {
		t.Fatal("no subcommand must print usage and exit non-zero")
	}
	if code, err := runEvalCommand([]string{"nope"}); err == nil || code == 0 {
		t.Fatal("an unknown subcommand must fail")
	}
}

// TestEvalBoardCommand ranks two reports.
func TestEvalBoardCommand(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "a.json")
	second := filepath.Join(dir, "b.json")
	for path, passed := range map[string]int{first: 8, second: 9} {
		report := map[string]any{
			"schema_version": "1.0",
			"entries":        []any{map[string]any{"name": "coding", "tasks": 10, "passed": passed}},
			"summary":        map[string]any{"suites": 1, "tasks": 10, "passed": passed, "pass_rate": float64(passed) / 10, "cost_usd": 1.0},
		}
		data, err := json.Marshal(report)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	markdown := filepath.Join(dir, "board.md")
	code, err := runEvalCommand([]string{"board", "-reports", first + "," + second, "-labels", "a,b", "-markdown", markdown})
	if err != nil || code != 0 {
		t.Fatalf("board: %v %d", err, code)
	}
	if _, err := os.Stat(markdown); err != nil {
		t.Fatalf("markdown: %v", err)
	}
	if code, err := runEvalCommand([]string{"board"}); err == nil || code == 0 {
		t.Fatal("board without reports must fail")
	}
	if code, err := runEvalCommand([]string{"board", "-reports", filepath.Join(dir, "missing.json")}); err == nil || code == 0 {
		t.Fatal("a missing report must fail")
	}
}

func TestParseMatrixArgsTraces(t *testing.T) {
	opts, err := parseMatrixArgs([]string{"-traces", "all"})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if opts.SuiteOptions.TraceMode != "all" {
		t.Fatalf("trace mode = %q", opts.SuiteOptions.TraceMode)
	}
	if _, err := parseMatrixArgs([]string{"-traces", "some"}); err == nil {
		t.Fatal("an unknown trace mode must fail")
	}
}
