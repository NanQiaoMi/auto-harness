package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/NanQiaoMi/auto-harness/config"
)

const configUsage = `usage: harness config <command> [options]

commands:
  migrate [-config PATH] [-dry-run]
      rewrite a version 1 config file in the current format

options:
  -config <path>  file to migrate (default: HARNESS_CONFIG or ~/.harness/config.json)
  -dry-run        report what migrate would do without writing

Loading a config file never writes it: an older format is migrated in memory
for that run only. migrate is the one command that writes the file back, and it
copies the original to config.json.bak.<timestamp> first. A file written by a
newer harness is refused instead of guessed at.
`

// runConfigCommand handles "harness config ...".
func runConfigCommand(args []string) (int, error) {
	return runConfigCommandTo(args, os.Stdout)
}

// runConfigCommandTo is runConfigCommand with an explicit writer, so a test
// can read the output without capturing the process's stdout.
func runConfigCommandTo(args []string, out io.Writer) (int, error) {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, configUsage)
		return 1, nil
	}
	switch args[0] {
	case "migrate":
		return runConfigMigrate(args[1:], out)
	case "help", "-h", "--help":
		fmt.Fprint(out, configUsage)
		return 0, nil
	default:
		return 1, fmt.Errorf("unknown config command %q\n\n%s", args[0], configUsage)
	}
}

// runConfigMigrate implements `harness config migrate`.
func runConfigMigrate(args []string, out io.Writer) (int, error) {
	flags := flag.NewFlagSet("config migrate", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	path := flags.String("config", "", "config file to migrate")
	dryRun := flags.Bool("dry-run", false, "report without writing")
	if err := flags.Parse(args); err != nil {
		return 1, err
	}
	if flags.NArg() > 0 {
		return 1, fmt.Errorf("usage: harness config migrate [-config PATH] [-dry-run]")
	}
	file := *path
	if file == "" {
		file = config.Path()
	}

	var (
		report config.MigrationReport
		err    error
	)
	if *dryRun {
		report, err = config.InspectFile(file)
	} else {
		report, err = config.MigrateFile(file)
	}
	if err != nil {
		return 1, err
	}

	fmt.Fprintf(out, "config: %s\n", report.Path)
	if report.AlreadyCurrent {
		fmt.Fprintf(out, "version: %d (current)\n", report.ToVersion)
	} else {
		fmt.Fprintf(out, "version: %d -> %d\n", report.FromVersion, report.ToVersion)
	}
	if report.Backup != "" {
		fmt.Fprintf(out, "backup: %s\n", report.Backup)
	}
	if *dryRun && !report.AlreadyCurrent {
		fmt.Fprintln(out, "wrote: nothing (dry run)")
	}
	if len(report.UnknownKeys) > 0 {
		fmt.Fprintf(out, "unknown keys (ignored): %s\n", strings.Join(report.UnknownKeys, ", "))
	}
	return 0, nil
}
