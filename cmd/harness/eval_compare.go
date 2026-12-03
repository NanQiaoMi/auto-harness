package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/NanQiaoMi/auto-harness/eval"
)

// compareFlags is the parsed "harness eval compare" command line.
type compareFlags struct {
	Before  string
	After   string
	PerTask bool
	Gate    bool
	JSON    bool
}

// parseCompareArgs reads the compare options.
//
// The two reports are positional and the switches may appear anywhere, which
// is how the other eval subcommands read their options.
func parseCompareArgs(args []string) (compareFlags, error) {
	flags := compareFlags{}
	var positional []string
	for _, arg := range args {
		switch arg {
		case "-per-task", "--per-task":
			flags.PerTask = true
		case "-gate", "--gate":
			flags.Gate = true
		case "-json", "--json":
			flags.JSON = true
		default:
			if strings.HasPrefix(arg, "-") {
				return flags, fmt.Errorf("unknown option %q", arg)
			}
			positional = append(positional, arg)
		}
	}
	if len(positional) != 2 {
		return flags, fmt.Errorf(
			"usage: harness eval compare <before.json> <after.json> [--per-task] [--gate] [--json]")
	}
	flags.Before = positional[0]
	flags.After = positional[1]
	return flags, nil
}

// runCompareCommand compares two eval reports and returns a process exit code.
//
// The command is pure computation: it reads two JSON files and never touches a
// model. Exit codes: 0 when the gate passed (or was not asked for), 1 when the
// gate failed or a report could not be read.
func runCompareCommand(args []string) (int, error) {
	flags, err := parseCompareArgs(args)
	if err != nil {
		return 1, err
	}
	report, err := eval.Compare(eval.CompareOptions{
		Before: flags.Before,
		After:  flags.After,
		Gate:   flags.Gate,
	})
	if err != nil {
		return 1, err
	}
	if flags.JSON {
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return 1, err
		}
		fmt.Fprintln(os.Stdout, string(data))
	} else {
		fmt.Print(eval.RenderCompareText(report, flags.PerTask))
	}
	if report.Gate != nil && !report.Gate.Passed {
		return 1, fmt.Errorf("the gate failed: %s", report.Gate.Reason)
	}
	return 0, nil
}
