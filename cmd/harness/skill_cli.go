package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/NanQiaoMi/auto-harness/skilldraft"
)

const skillUsage = `usage: harness skill <command> [options]

commands:
  draft <trace>   draft a SKILL.md from a finished run's event stream

draft options:
  -o <path>            output file (default: <trace>.SKILL.md)
  -name <slug>         skill name (default: derived from the request)
  -description <text>  routing description (default: derived)
  -title <text>        heading (default: derived)
  -max-steps <n>       cap the step list (default 12)

The draft repeats what the run did: the tools it called, the commands that
finished successfully, and the request that started it. It is not installed —
review it and copy it into ~/.harness/skills/<name>/SKILL.md yourself.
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

// runSkillDraft reads a trace and writes a draft.
func runSkillDraft(args []string) (int, error) {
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
