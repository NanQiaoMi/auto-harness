package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/NanQiaoMi/auto-harness/traceview"
)

const traceUsage = `usage: harness trace <file> [options]

Renders a JSONL event stream (the output of --mode json, a serve event dump, or
a session event log) as one self-contained HTML page: a timeline, a type filter,
a text filter, and the raw record one click away.

options:
  -o <path>      output file (default: <file>.html)
  -title <text>  page title
  -           read the stream from stdin

The page needs no server, no build step and no network: open the file.
`

// runTraceCommand handles "harness trace ...".
func runTraceCommand(args []string) (int, error) {
	output := ""
	title := ""
	var positional []string
	for index := 0; index < len(args); index++ {
		arg := args[index]
		takeValue := func(name string) (string, error) {
			if index+1 >= len(args) {
				return "", fmt.Errorf("%s needs a value", name)
			}
			index++
			return args[index], nil
		}
		switch {
		case arg == "-o" || arg == "--output":
			value, err := takeValue(arg)
			if err != nil {
				return 1, err
			}
			output = value
		case strings.HasPrefix(arg, "-o="):
			output = strings.TrimPrefix(arg, "-o=")
		case arg == "-title":
			value, err := takeValue(arg)
			if err != nil {
				return 1, err
			}
			title = value
		case strings.HasPrefix(arg, "-title="):
			title = strings.TrimPrefix(arg, "-title=")
		case arg == "-h" || arg == "--help":
			fmt.Fprint(os.Stdout, traceUsage)
			return 0, nil
		case strings.HasPrefix(arg, "-") && arg != "-":
			return 1, fmt.Errorf("unknown option %q\n\n%s", arg, traceUsage)
		default:
			positional = append(positional, arg)
		}
	}
	if len(positional) != 1 {
		return 1, fmt.Errorf("usage: harness trace <file> [options]")
	}
	source := positional[0]

	var reader io.Reader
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
	records, err := traceview.Parse(reader)
	if err != nil {
		return 1, err
	}

	target := output
	if target == "" {
		if source == "-" {
			target = "trace.html"
		} else {
			target = strings.TrimSuffix(source, filepath.Ext(source)) + ".html"
		}
	}
	if title == "" {
		title = "harness trace · " + filepath.Base(source)
	}
	file, err := os.Create(target)
	if err != nil {
		return 1, err
	}
	if err := traceview.Render(file, records, traceview.Options{Title: title, Source: source}); err != nil {
		file.Close()
		return 1, err
	}
	if err := file.Close(); err != nil {
		return 1, err
	}
	fmt.Printf("wrote %s (%d records)\n", target, len(records))
	return 0, nil
}
