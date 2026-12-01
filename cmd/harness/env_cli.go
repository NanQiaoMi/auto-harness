package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/NanQiaoMi/auto-harness/envprobe"
	"github.com/NanQiaoMi/auto-harness/sandbox"
)

const envUsage = `usage: harness env [options]

Prints what the harness can see of the machine it runs on: OS and shell,
container and CI, the repository, the project's ecosystems and test
command, which external binaries exist, proxy and offline state, and the
OS sandbox backend.

options:
  -json            print the machine-readable report
  -fast            resolve tools without asking them for versions
  -workdir <path>  directory to inspect (default: current directory)
  -timeout <dur>   probe budget (default 10s)
`

// runEnvCommand handles "harness env ..." before any flag parsing or config
// load, so it works on a machine that has no configuration and no model
// credential yet.
func runEnvCommand(args []string) (int, error) {
	return runEnvCommandTo(args, os.Stdout)
}

// runEnvCommandTo is runEnvCommand with an explicit writer, so a test can
// read the output without capturing the process's stdout.
func runEnvCommandTo(args []string, out io.Writer) (int, error) {
	flags := flag.NewFlagSet("env", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	asJSON := flags.Bool("json", false, "print the machine-readable report")
	fast := flags.Bool("fast", false, "skip version probing")
	workdir := flags.String("workdir", "", "directory to inspect (default: current directory)")
	timeout := flags.Duration("timeout", 10*time.Second, "probe budget")
	if err := flags.Parse(args); err != nil {
		fmt.Fprint(os.Stderr, envUsage)
		return 1, err
	}
	if flags.NArg() > 0 {
		return 1, fmt.Errorf("usage: harness env [options]")
	}

	dir := *workdir
	if dir == "" {
		current, err := os.Getwd()
		if err != nil {
			return 1, err
		}
		dir = current
	}
	opts := envprobe.DefaultOptions(dir)
	opts.Fast = *fast
	opts.Timeout = *timeout
	opts.Sandbox = sandbox.BackendName
	report := envprobe.Probe(context.Background(), opts)

	if *asJSON {
		data, err := report.JSON()
		if err != nil {
			return 1, err
		}
		fmt.Fprintln(out, string(data))
		return 0, nil
	}
	fmt.Fprint(out, report.Summary())
	return 0, nil
}
