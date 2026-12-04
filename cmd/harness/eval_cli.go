package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/NanQiaoMi/auto-harness/eval"
)

const evalUsage = `usage: harness eval <command> [options]

commands:
  matrix    run every suite under the given roots and write one report
  board     rank several matrix reports against each other
  compare   compare two reports task by task

matrix options:
  -root <dir>        directory to scan; repeatable with commas. A packs
                     directory contributes <pack>/evals, a suite directory
                     contributes itself (default: packs)
  -report <path>     JSON report (default: eval-matrix.json)
  -markdown <path>   Markdown report
  -baseline <path>   earlier matrix report to compare against
  -gate              fail when the comparison regresses
  -suite <dir>       one suite to run instead of scanning (repeatable with commas)
  -parallel <n>      concurrent task runs per suite (default 1)
  -repeats <n>       override each task's repeat count
  -filter <text>     keep matching task ids, names, suites, domains or tags
  -keep              keep temporary eval workspaces
  -traces <mode>     which runs keep their event stream under
                     <report dir>/traces/<suite>/: failed (default), all
                     or none
  -verify            enable auto-detected verification in child runs
  -user-config       use the user's harness config in child runs

board options:
  -reports <paths>   comma-separated matrix reports (required)
  -labels <names>    comma-separated candidate names, same order as -reports
  -json <path>       JSON board (default: stdout)
  -markdown <path>   Markdown board

compare usage:
  harness eval compare <before.json> <after.json> [--per-task] [--gate] [--json]

compare options:
  --per-task         print the per-task flip table (fixed / regressed /
                     still_failing / still_passing)
  --gate             exit 1 when a task regressed; without it the command
                     always exits 0 unless a report cannot be read
  --json             print the JSON comparison instead of the table

Both reports may be a single-suite report (harness -eval) or a matrix report
(harness eval matrix). A report written before per-task detail existed still
loads: the comparison then degrades to totals and says so. --gate needs the
per-task detail and fails closed without it.

The gate compares the public pass rate and the cost per run. Held-out tasks are
reported beside the public rate but never gated: a gate on a small held-out set
is noise, and gating it invites tuning to it.
`

// runEvalCommand handles "harness eval ...".
func runEvalCommand(args []string) (int, error) {
	if len(args) > 0 && args[0] == "board" {
		return runBoardCommand(args[1:])
	}
	if len(args) > 0 && args[0] == "compare" {
		return runCompareCommand(args[1:])
	}
	if len(args) == 0 || args[0] != "matrix" {
		fmt.Fprint(os.Stderr, evalUsage)
		if len(args) == 0 {
			return 1, nil
		}
		return 1, fmt.Errorf("unknown eval command %q", args[0])
	}
	opts, err := parseMatrixArgs(args[1:])
	if err != nil {
		fmt.Fprint(os.Stderr, evalUsage)
		return 1, err
	}
	report, err := eval.RunMatrix(context.Background(), opts)
	if report != nil {
		printMatrix(report)
	}
	if err != nil {
		return 1, err
	}
	if report != nil && report.Gate != nil && !report.Gate.Passed {
		return 1, fmt.Errorf("the gate failed")
	}
	return 0, nil
}

// parseMatrixArgs reads the matrix options.
func parseMatrixArgs(args []string) (eval.MatrixOptions, error) {
	opts := eval.MatrixOptions{SuiteOptions: eval.Options{}}
	var roots, suites []string
	reportPath := "eval-matrix.json"
	markdownPath := ""
	for index := 0; index < len(args); index++ {
		arg := args[index]
		value := func(name string) (string, error) {
			if index+1 >= len(args) {
				return "", fmt.Errorf("%s needs a value", name)
			}
			index++
			return args[index], nil
		}
		switch {
		case arg == "-root" || arg == "--root":
			raw, err := value(arg)
			if err != nil {
				return opts, err
			}
			roots = append(roots, strings.Split(raw, ",")...)
		case arg == "-suite":
			raw, err := value(arg)
			if err != nil {
				return opts, err
			}
			suites = append(suites, strings.Split(raw, ",")...)
		case arg == "-report":
			raw, err := value(arg)
			if err != nil {
				return opts, err
			}
			reportPath = raw
		case arg == "-markdown":
			raw, err := value(arg)
			if err != nil {
				return opts, err
			}
			markdownPath = raw
		case arg == "-baseline":
			raw, err := value(arg)
			if err != nil {
				return opts, err
			}
			opts.Baseline = raw
		case arg == "-gate":
			opts.Gate = true
		case arg == "-parallel":
			raw, err := value(arg)
			if err != nil {
				return opts, err
			}
			if _, err := fmt.Sscanf(raw, "%d", &opts.SuiteOptions.Parallel); err != nil {
				return opts, fmt.Errorf("-parallel needs a number")
			}
		case arg == "-repeats":
			raw, err := value(arg)
			if err != nil {
				return opts, err
			}
			if _, err := fmt.Sscanf(raw, "%d", &opts.SuiteOptions.Repeats); err != nil {
				return opts, fmt.Errorf("-repeats needs a number")
			}
		case arg == "-filter":
			raw, err := value(arg)
			if err != nil {
				return opts, err
			}
			opts.SuiteOptions.Filter = raw
		case arg == "-keep":
			opts.SuiteOptions.KeepWorkspace = true
		case arg == "-traces":
			raw, err := value(arg)
			if err != nil {
				return opts, err
			}
			mode, err := eval.ParseTraceMode(raw)
			if err != nil {
				return opts, err
			}
			opts.SuiteOptions.TraceMode = mode
		case arg == "-verify":
			opts.SuiteOptions.Verify = true
		case arg == "-user-config":
			opts.SuiteOptions.UseUserConfig = true
		default:
			return opts, fmt.Errorf("unknown option %q", arg)
		}
	}
	if len(suites) > 0 {
		roots = append(roots, suites...)
	}
	if len(roots) == 0 {
		roots = []string{"packs"}
	}
	opts.Roots = roots
	opts.ReportPath = reportPath
	opts.MarkdownPath = markdownPath
	return opts, nil
}

// printMatrix prints the summary table.
func printMatrix(report *eval.MatrixReport) {
	fmt.Printf("%-14s %6s %9s %9s %10s\n", "suite", "tasks", "pass", "held-out", "cost USD")
	for _, entry := range report.Entries {
		if entry.Error != "" {
			fmt.Printf("%-14s   failed to run: %s\n", entry.Name, entry.Error)
			continue
		}
		fmt.Printf("%-14s %6d %8.1f%% %9d %10.4f\n",
			entry.Name, entry.Tasks, entry.PassRate*100, entry.HeldOut, entry.CostUSD)
	}
	fmt.Printf("%-14s %6d %8.1f%% %9d %10.4f\n", "all",
		report.Summary.Tasks, report.Summary.PassRate*100, report.Summary.HeldOutTasks, report.Summary.CostUSD)
	if report.Gate != nil {
		status := "passed"
		if !report.Gate.Passed {
			status = "FAILED"
		}
		fmt.Printf("gate: %s", status)
		for _, problem := range report.Gate.Problems {
			fmt.Printf("\n  - %s", problem)
		}
		fmt.Println()
	}
	if encoded, err := json.Marshal(report.Summary); err == nil {
		_ = encoded
	}
}

// runBoardCommand ranks matrix reports.
func runBoardCommand(args []string) (int, error) {
	var reportPaths, labels []string
	jsonPath, markdownPath := "", ""
	for index := 0; index < len(args); index++ {
		arg := args[index]
		value := func(name string) (string, error) {
			if index+1 >= len(args) {
				return "", fmt.Errorf("%s needs a value", name)
			}
			index++
			return args[index], nil
		}
		switch arg {
		case "-reports", "--reports":
			raw, err := value(arg)
			if err != nil {
				return 1, err
			}
			for _, part := range strings.Split(raw, ",") {
				if trimmed := strings.TrimSpace(part); trimmed != "" {
					reportPaths = append(reportPaths, trimmed)
				}
			}
		case "-labels", "--labels":
			raw, err := value(arg)
			if err != nil {
				return 1, err
			}
			for _, part := range strings.Split(raw, ",") {
				labels = append(labels, strings.TrimSpace(part))
			}
		case "-json":
			raw, err := value(arg)
			if err != nil {
				return 1, err
			}
			jsonPath = raw
		case "-markdown", "--markdown":
			raw, err := value(arg)
			if err != nil {
				return 1, err
			}
			markdownPath = raw
		default:
			return 1, fmt.Errorf("unknown option %q", arg)
		}
	}
	if len(reportPaths) == 0 {
		return 1, fmt.Errorf("usage: harness eval board -reports <a.json,b.json>")
	}
	reports, err := eval.LoadReports(reportPaths)
	if err != nil {
		return 1, err
	}
	board := eval.BuildBoard(reports, eval.BoardOptions{Labels: labels})
	if jsonPath != "" || markdownPath != "" {
		if err := eval.WriteBoard(board, jsonPath, markdownPath); err != nil {
			return 1, err
		}
		fmt.Printf("wrote %d candidate(s)\n", len(board.Entries))
	}
	fmt.Print(eval.RenderBoardMarkdown(board))
	return 0, nil
}
