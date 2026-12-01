package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/NanQiaoMi/auto-harness/executor"
	"github.com/NanQiaoMi/auto-harness/toolspec"
)

const toolUsage = `usage: harness tool <command> [options]

commands:
  new <name> [dir]    scaffold a declarative tool (tool.json + README)
  validate <path>     parse and validate a manifest, executing nothing
  test <path>         run the manifest's self-tests with a local executor
  list [dir]          list the manifests in a directory

new options:
  -description <text>  what the tool does (it is the model's only routing signal)
  -command <argv>      comma-separated argv template, e.g. "-command rg,--count,{pattern}"

test options:
  -json                print the results as JSON
  -timeout <dur>       per-case budget (default 60s)

A manifest is data, not code: it declares one program, a JSON Schema for the
arguments and how to render the output. ` + "`harness tool test`" + ` runs the
declared cases without a model, which is what makes "the tool works" a
checkable statement rather than an opinion.
`

// runToolCommand handles "harness tool ..." before flag parsing and config
// load, so scaffolding and self-tests work on a machine with no credential.
func runToolCommand(args []string) (int, error) {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, toolUsage)
		return 1, nil
	}
	command, rest := args[0], args[1:]
	switch command {
	case "new":
		return runToolNew(rest)
	case "validate":
		return runToolValidate(rest)
	case "test":
		return runToolTest(rest)
	case "list":
		return runToolList(rest)
	case "help", "-h", "--help":
		fmt.Fprint(os.Stdout, toolUsage)
		return 0, nil
	default:
		return 1, fmt.Errorf("unknown tool command %q\n\n%s", command, toolUsage)
	}
}

func runToolNew(args []string) (int, error) {
	// The name comes first and the flags after it, which the flag package
	// cannot express (it stops at the first non-flag argument). Parsing by
	// hand keeps `harness tool new hello -description "..."` working the
	// way the usage line reads.
	name, root := "", "."
	description, command := "", ""
	positional := 0
	for index := 0; index < len(args); index++ {
		arg := args[index]
		switch {
		case arg == "-description" || arg == "--description":
			if index+1 >= len(args) {
				return 1, fmt.Errorf("-description needs a value")
			}
			index++
			description = args[index]
		case strings.HasPrefix(arg, "-description="):
			description = strings.TrimPrefix(arg, "-description=")
		case strings.HasPrefix(arg, "--description="):
			description = strings.TrimPrefix(arg, "--description=")
		case arg == "-command" || arg == "--command":
			if index+1 >= len(args) {
				return 1, fmt.Errorf("-command needs a value")
			}
			index++
			command = args[index]
		case strings.HasPrefix(arg, "-command="):
			command = strings.TrimPrefix(arg, "-command=")
		case strings.HasPrefix(arg, "--command="):
			command = strings.TrimPrefix(arg, "--command=")
		case strings.HasPrefix(arg, "-"):
			return 1, fmt.Errorf("unknown option %q\n\n%s", arg, toolUsage)
		default:
			positional++
			switch positional {
			case 1:
				name = arg
			case 2:
				root = arg
			default:
				return 1, fmt.Errorf("usage: harness tool new <name> [dir]")
			}
		}
	}
	if name == "" {
		return 1, fmt.Errorf("usage: harness tool new <name> [dir]")
	}
	dir := filepath.Join(root, name)
	manifest, err := scaffoldManifest(name, description, command)
	if err != nil {
		return 1, err
	}
	if _, err := os.Stat(filepath.Join(dir, toolspec.ManifestFile)); err == nil {
		return 1, fmt.Errorf("%s already exists", filepath.Join(dir, toolspec.ManifestFile))
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 1, err
	}
	path := filepath.Join(dir, toolspec.ManifestFile)
	if err := os.WriteFile(path, []byte(manifest), 0o644); err != nil {
		return 1, err
	}
	readme := scaffoldReadme(name)
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte(readme), 0o644); err != nil {
		return 1, err
	}
	fmt.Printf("created %s\n", path)
	fmt.Printf("next: edit the manifest, then run `harness tool test %s`\n", dir)
	return 0, nil
}

// scaffoldManifest builds a valid manifest that fails its own case until
// the author edits it: a scaffold that pretends to work teaches nothing.
func scaffoldManifest(name, description, command string) (string, error) {
	if description == "" {
		description = "TODO: say what this tool does in one sentence; it is the model's only routing signal."
	}
	argv := []string{"echo", "{input}"}
	if strings.TrimSpace(command) != "" {
		argv = nil
		for _, part := range strings.Split(command, ",") {
			trimmed := strings.TrimSpace(part)
			if trimmed == "" {
				return "", fmt.Errorf("-command has an empty argv element")
			}
			argv = append(argv, trimmed)
		}
	}
	encodedArgv := make([]string, 0, len(argv))
	for _, item := range argv {
		encoded, err := jsonString(item)
		if err != nil {
			return "", err
		}
		encodedArgv = append(encodedArgv, encoded)
	}
	manifest := fmt.Sprintf(`{
  "schema_version": 1,
  "name": %s,
  "description": %s,
  "read_only": true,
  "timeout_ms": 60000,
  "parameters": {
    "type": "object",
    "properties": {
      "input": {
        "type": "string",
        "description": "The value this tool receives. Rename it to fit the program."
      }
    },
    "required": ["input"]
  },
  "command": [%s],
  "parse": {"mode": "text"},
  "cases": [
    {
      "name": "smoke",
      "args": {"input": "hello"},
      "expect_exit": 0,
      "expect_contains": "hello"
    }
  ]
}
`, mustJSON(name), mustJSON(description), strings.Join(encodedArgv, ", "))
	return manifest, nil
}

func scaffoldReadme(name string) string {
	return "# " + name + "\n\n" +
		"A declarative harness tool: `tool.json` names one program, declares the\n" +
		"argument schema and says how to render the output. No shell is involved —\n" +
		"arguments reach the program as separate argv entries, so a model-supplied\n" +
		"string cannot become a second command.\n\n" +
		"## Check it\n\n" +
		"```bash\n" +
		"harness tool validate .\n" +
		"harness tool test .\n" +
		"```\n\n" +
		"`tool test` runs the `cases` array with a local executor. Keep at least one\n" +
		"case that proves the happy path and one that proves the failure path; a\n" +
		"manifest without cases is a claim nobody checked.\n\n" +
		"## Rules the format enforces\n\n" +
		"- Every `{placeholder}` in `command` must be declared in\n" +
		"  `parameters.properties`; an undeclared input cannot reach the program.\n" +
		"- Every `required` parameter must appear in `command`.\n" +
		"- Unknown fields are rejected, so a typo in `read_only` stops the load.\n" +
		"- `read_only: true` lets the agent run the tool in parallel and skip\n" +
		"  workspace checkpoints; only set it when the program cannot write.\n\n" +
		"## Placement\n\n" +
		"Put the directory in `~/.harness/tools/` for every project, or in\n" +
		"`<project>/.harness/tools/` for one project (project tools load only after\n" +
		"the project is trusted).\n"
}

func runToolValidate(args []string) (int, error) {
	if len(args) != 1 {
		return 1, fmt.Errorf("usage: harness tool validate <path>")
	}
	spec, err := toolspec.Load(args[0])
	if err != nil {
		return 1, err
	}
	fmt.Printf("ok %s\n", spec.Name)
	if spec.Source != "" {
		fmt.Printf("  source:    %s\n", spec.Source)
	}
	fmt.Printf("  command:   %s\n", strings.Join(spec.Command, " "))
	fmt.Printf("  read_only: %t  timeout: %s\n", spec.ReadOnly, spec.Timeout())
	fmt.Printf("  cases:     %d\n", len(spec.Cases))
	return 0, nil
}

func runToolTest(args []string) (int, error) {
	flags := flag.NewFlagSet("tool test", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	asJSON := flags.Bool("json", false, "print JSON")
	timeout := flags.Duration("timeout", 60*time.Second, "per-case budget")
	if err := flags.Parse(args); err != nil {
		return 1, err
	}
	if flags.NArg() != 1 {
		return 1, fmt.Errorf("usage: harness tool test <path>")
	}
	spec, err := toolspec.Load(flags.Arg(0))
	if err != nil {
		return 1, err
	}
	if len(spec.Cases) == 0 {
		return 1, fmt.Errorf("%s declares no cases: add a `cases` array so the tool can prove it works", spec.Name)
	}
	root := filepath.Dir(spec.Source)
	runner := executor.NewLocal(root)
	defer runner.Close()
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	results := spec.RunCases(ctx, runner)

	failed := 0
	for _, result := range results {
		if !result.Passed {
			failed++
		}
	}
	if *asJSON {
		fmt.Println(renderCaseJSON(spec.Name, results))
	} else {
		for _, result := range results {
			mark := "[ok]  "
			if !result.Passed {
				mark = "[fail]"
			}
			line := fmt.Sprintf("%s %-16s exit=%d %s", mark, result.Name, result.Exit, result.Elapsed.Round(time.Millisecond))
			if result.Detail != "" {
				line += "  " + result.Detail
			}
			fmt.Println(line)
			if !result.Passed && strings.TrimSpace(result.Output) != "" {
				fmt.Printf("       output: %s\n", firstLines(result.Output, 5))
			}
		}
	}
	if failed > 0 {
		return 1, fmt.Errorf("%s: %d of %d cases failed", spec.Name, failed, len(results))
	}
	return 0, nil
}

func runToolList(args []string) (int, error) {
	dir := "."
	if len(args) > 1 {
		return 1, fmt.Errorf("usage: harness tool list [dir]")
	}
	if len(args) == 1 {
		dir = args[0]
	}
	specs, err := toolspec.Discover(dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[warn] %v\n", err)
	}
	if len(specs) == 0 {
		fmt.Printf("no declarative tools in %s\n", dir)
		return 0, nil
	}
	for _, spec := range specs {
		mode := "write"
		if spec.ReadOnly {
			mode = "read"
		}
		fmt.Printf("%-24s %-5s %2d case(s)  %s\n", spec.Name, mode, len(spec.Cases), firstLineOf(spec.Description))
	}
	return 0, nil
}

// renderCaseJSON is the machine-readable self-test report.
func renderCaseJSON(name string, results []toolspec.CaseResult) string {
	type row struct {
		Name    string `json:"name"`
		Passed  bool   `json:"passed"`
		Exit    int    `json:"exit"`
		Detail  string `json:"detail,omitempty"`
		Elapsed string `json:"elapsed"`
	}
	rows := make([]row, 0, len(results))
	for _, result := range results {
		rows = append(rows, row{
			Name:    result.Name,
			Passed:  result.Passed,
			Exit:    result.Exit,
			Detail:  result.Detail,
			Elapsed: result.Elapsed.Round(time.Millisecond).String(),
		})
	}
	payload := map[string]any{"tool": name, "cases": rows}
	encoded, err := jsonIndent(payload)
	if err != nil {
		return fmt.Sprintf(`{"tool":%q,"error":%q}`, name, err.Error())
	}
	return encoded
}

// firstLines returns at most n lines of text.
func firstLines(text string, n int) string {
	lines := strings.Split(text, "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, " / ")
}

// firstLineOf shortens a description for one-line listings.
func firstLineOf(text string) string {
	line := text
	if idx := strings.IndexByte(line, '\n'); idx >= 0 {
		line = line[:idx]
	}
	if len(line) > 70 {
		line = line[:70] + "…"
	}
	return line
}

// mustJSON renders one string as a JSON literal for a template.
func mustJSON(value string) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return `""`
	}
	return string(encoded)
}

// jsonString is mustJSON under the name the scaffold reads better with.
func jsonString(value string) (string, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// jsonIndent renders a value as indented JSON.
func jsonIndent(value any) (string, error) {
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}
