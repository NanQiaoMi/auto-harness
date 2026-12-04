package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/NanQiaoMi/auto-harness/skilldraft"
)

const skillUsage = `usage: harness skill <command> [options]

commands:
  draft <trace>                      draft a SKILL.md from a finished run's event stream
  draft --from-report <report> --failed
                                     draft one SKILL.md per failed eval task

draft options (-o <path> names the output file):
  -o <path>            output file (default: <trace>.SKILL.md)
  -name <slug>         skill name (default: derived from the request)
  -description <text>  routing description (default: derived)
  -title <text>        heading (default: derived)
  -max-steps <n>       cap the step list (default 12)

draft --from-report options:
  --from-report <path>  an eval report: a suite report or a matrix report
  --failed              draft the failed tasks only (required with --from-report;
                        a passing task has no failure to write a procedure for)
  --trace-dir <dir>     where to look for a failed run's event stream, as
                        <dir>/<run_id>.jsonl or <dir>/<run_id>/*.jsonl
                        (repeatable; searched after any path the report
                        records; <report dir>/traces and <report dir>/runs
                        are always searched too)
  --out <dir>           drafts root (default docs/skill-drafts)
  --max-steps <n>       cap the step list (default 12)

The draft repeats what the run did: the tools it called, the commands that
finished successfully, and the request that started it. eval keeps each failed
run's event stream beside its report and records the path (failed_traces,
trace_path), so a report from a current harness needs no other flag. An older
report carries no path: save a run's stream next to it as traces/<run_id>.jsonl
or pass --trace-dir. A failed task without a trace is reported and skipped, not
guessed at.

Nothing is installed by either form: there is no install switch, a draft never
lands in a skill directory, and moving a reviewed draft into ~/.harness/skills
or a pack's skills/ is a person's job.
`

// runSkillCommand handles "harness skill ...".
func runSkillCommand(args []string) (int, error) {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, skillUsage)
		return 1, nil
	}
	if args[0] != "draft" {
		fmt.Fprint(os.Stderr, skillUsage)
		return 1, fmt.Errorf("unknown skill command %q", args[0])
	}
	return runSkillDraft(args[1:])
}

// runSkillDraft routes the single-trace form and the report form.
func runSkillDraft(args []string) (int, error) {
	if hasSkillFlag(args, "from-report") {
		return runSkillDraftFromReport(args)
	}
	if hasSkillFlag(args, "failed") {
		return 1, fmt.Errorf("--failed needs --from-report <report.json>")
	}
	return runSkillDraftTrace(args)
}

// hasSkillFlag reports whether a dash flag is present, in either spelling.
func hasSkillFlag(args []string, name string) bool {
	for _, arg := range args {
		switch arg {
		case "-" + name, "--" + name:
			return true
		}
	}
	return false
}

// runSkillDraftTrace reads a trace and writes a draft.
func runSkillDraftTrace(args []string) (int, error) {
	opts := skilldraft.Options{}
	output := ""
	var positional []string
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
		case "-o", "--output":
			raw, err := value(arg)
			if err != nil {
				return 1, err
			}
			output = raw
		case "-name":
			raw, err := value(arg)
			if err != nil {
				return 1, err
			}
			opts.Name = raw
		case "-description":
			raw, err := value(arg)
			if err != nil {
				return 1, err
			}
			opts.Description = raw
		case "-title":
			raw, err := value(arg)
			if err != nil {
				return 1, err
			}
			opts.Title = raw
		case "-max-steps":
			raw, err := value(arg)
			if err != nil {
				return 1, err
			}
			if _, err := fmt.Sscanf(raw, "%d", &opts.MaxSteps); err != nil {
				return 1, fmt.Errorf("-max-steps needs a number")
			}
		default:
			if strings.HasPrefix(arg, "-") && arg != "-" {
				return 1, fmt.Errorf("unknown option %q", arg)
			}
			positional = append(positional, arg)
		}
	}
	if len(positional) != 1 {
		return 1, fmt.Errorf("usage: harness skill draft <trace.jsonl> [-o out.md]")
	}
	source := positional[0]
	var reader *os.File
	if source == "-" {
		reader = os.Stdin
	} else {
		file, err := os.Open(source)
		if err != nil {
			return 1, err
		}
		defer file.Close()
		reader = file
	}
	draft, err := skilldraft.FromTrace(reader, opts)
	if err != nil {
		return 1, err
	}
	target := output
	if target == "" {
		if source == "-" {
			target = draft.Name + ".SKILL.md"
		} else {
			target = source + ".SKILL.md"
		}
	}
	if err := os.WriteFile(target, []byte(draft.Markdown()), 0o644); err != nil {
		return 1, err
	}
	fmt.Printf("wrote %s (%d steps, %d verification command(s))\n", target, len(draft.Steps), len(draft.Checks))
	if len(draft.Notes) > 0 {
		fmt.Println("review these before installing:")
		for _, note := range draft.Notes {
			fmt.Printf("  - %s\n", note)
		}
	}
	return 0, nil
}

// runSkillDraftFromReport drafts one SKILL.md per failed task in an eval report.
//
// The command has no install path on purpose: the batch form exists to turn
// failures into files a person reviews, and an "install" switch would be the
// one-click version of the review step it replaces.
func runSkillDraftFromReport(args []string) (int, error) {
	opts := skilldraft.ReportOptions{}
	failed := false
	reportPath := ""
	var positional []string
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
		case "-from-report", "--from-report":
			raw, err := value(arg)
			if err != nil {
				return 1, err
			}
			reportPath = raw
		case "-failed", "--failed":
			failed = true
		case "-trace-dir", "--trace-dir":
			raw, err := value(arg)
			if err != nil {
				return 1, err
			}
			opts.TraceDirs = append(opts.TraceDirs, raw)
		case "-out", "--out":
			raw, err := value(arg)
			if err != nil {
				return 1, err
			}
			opts.OutDir = raw
		case "-max-steps", "--max-steps":
			raw, err := value(arg)
			if err != nil {
				return 1, err
			}
			if _, err := fmt.Sscanf(raw, "%d", &opts.MaxSteps); err != nil {
				return 1, fmt.Errorf("%s needs a number", arg)
			}
		default:
			if strings.HasPrefix(arg, "-") && arg != "-" {
				return 1, fmt.Errorf("unknown option %q", arg)
			}
			positional = append(positional, arg)
		}
	}
	if strings.TrimSpace(reportPath) == "" {
		return 1, fmt.Errorf("usage: harness skill draft --from-report <report.json> --failed [--out <dir>]")
	}
	if !failed {
		return 1, fmt.Errorf("--from-report needs --failed: only a failed task has a failure to draft a procedure for")
	}
	if len(positional) > 0 {
		return 1, fmt.Errorf("unexpected argument %q: --from-report reads the report, not a trace", positional[0])
	}
	opts.ReportPath = reportPath
	// The redactor also scrubs values this process holds: a key that came
	// from the environment is a key the trace may have captured verbatim.
	opts.Redactor = skilldraft.NewRedactorFromEnv(os.Environ())

	result, err := skilldraft.FromReport(opts)
	fmt.Print(result.RenderText())
	if err != nil {
		return 1, err
	}
	return 0, nil
}
