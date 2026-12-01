package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/NanQiaoMi/auto-harness/config"
	harnessruntime "github.com/NanQiaoMi/auto-harness/runtime"
	"github.com/NanQiaoMi/auto-harness/workflow"
)

const workflowUsage = `usage: harness workflow <command> [options]

commands:
  run <file>        run a workflow definition
  resume <run-id>   continue a stored run (re-runs what did not succeed)
  validate <file>   parse and validate a definition
  list              list stored runs
  show <run-id>     print one run's state
  templates         print the built-in definitions

run options:
  -dir <path>         state directory (default ~/.harness/workflows)
  -run-id <id>        run identifier (default generated)
  -workdir <path>     project root for agent steps and commands
  -model <id>         model
  -profile <name>     agent profile
  -pack <name>        domain pack
  -max-parallel <n>   override limits.max_parallel
  -yes                approve every approval gate (non-interactive)
  -quiet              do not print step events
  -json               print the step events as JSON lines on stdout

A workflow is a DAG of steps: an agent prompt, a command, or an approval
gate. Every transition is written to disk before the next step starts, so a
run that dies resumes from the last completed step.
`

// runWorkflowCommand handles "harness workflow ...".
func runWorkflowCommand(args []string) (int, error) {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, workflowUsage)
		return 1, nil
	}
	command, rest := args[0], args[1:]
	switch command {
	case "run":
		return runWorkflowRun(rest, false)
	case "resume":
		return runWorkflowRun(rest, true)
	case "validate":
		return runWorkflowValidate(rest)
	case "list":
		return runWorkflowList(rest)
	case "show":
		return runWorkflowShow(rest)
	case "templates":
		return runWorkflowTemplates(rest)
	case "help", "-h", "--help":
		fmt.Fprint(os.Stdout, workflowUsage)
		return 0, nil
	default:
		return 1, fmt.Errorf("unknown workflow command %q\n\n%s", command, workflowUsage)
	}
}

// workflowFlags are shared by run and resume.
type workflowFlags struct {
	dir         string
	runID       string
	workdir     string
	model       string
	profile     string
	pack        string
	maxParallel int
	yes         bool
	quiet       bool
	// asJSON writes the workflow's events as JSON lines on stdout, the
	// shape the eval runner and any other consumer already parse.
	asJSON bool
}

// parseWorkflowFlags reads the shared options, returning the positional
// arguments.
//
// The parser is hand-written because the flags may follow the positional
// argument (`run flow.json -dir /tmp`), which the flag package cannot express:
// it stops at the first non-flag word.
func parseWorkflowFlags(name string, args []string) (workflowFlags, []string, error) {
	flags := workflowFlags{}
	var positional []string
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if !strings.HasPrefix(arg, "-") {
			positional = append(positional, arg)
			continue
		}
		key := strings.TrimLeft(arg, "-")
		value := ""
		hasInline := false
		if before, after, ok := strings.Cut(key, "="); ok {
			key, value, hasInline = before, after, true
		}
		needValue := func() (string, error) {
			if hasInline {
				return value, nil
			}
			if index+1 >= len(args) {
				return "", fmt.Errorf("-%s needs a value", key)
			}
			index++
			return args[index], nil
		}
		var err error
		switch key {
		case "dir":
			flags.dir, err = needValue()
		case "run-id":
			flags.runID, err = needValue()
		case "workdir":
			flags.workdir, err = needValue()
		case "model":
			flags.model, err = needValue()
		case "profile":
			flags.profile, err = needValue()
		case "pack":
			flags.pack, err = needValue()
		case "max-parallel":
			raw := ""
			raw, err = needValue()
			if err == nil {
				parsed, convErr := strconv.Atoi(raw)
				if convErr != nil {
					return workflowFlags{}, nil, fmt.Errorf("-max-parallel needs a number")
				}
				flags.maxParallel = parsed
			}
		case "yes":
			flags.yes = true
		case "quiet":
			flags.quiet = true
		case "json":
			flags.asJSON = true
		default:
			return workflowFlags{}, nil, fmt.Errorf("unknown option -%s\n\n%s", key, workflowUsage)
		}
		if err != nil {
			return workflowFlags{}, nil, err
		}
	}
	return flags, positional, nil
}

// runWorkflowRun executes (or resumes) one workflow.
func runWorkflowRun(args []string, resume bool) (int, error) {
	flags, positional, err := parseWorkflowFlags("workflow", args)
	if err != nil {
		fmt.Fprint(os.Stderr, workflowUsage)
		return 1, err
	}
	stateDir := flags.dir
	if stateDir == "" {
		stateDir = filepath.Join(config.Dir(), "workflows")
	}

	var definition workflow.Definition
	runID := flags.runID
	switch {
	case resume:
		if len(positional) != 1 {
			return 1, fmt.Errorf("usage: harness workflow resume <run-id>")
		}
		runID = positional[0]
		loaded, loadErr := workflow.LoadDefinition(stateDir, runID)
		if loadErr != nil {
			return 1, loadErr
		}
		definition = loaded
	case len(positional) == 1:
		loaded, loadErr := workflow.Load(positional[0])
		if loadErr != nil {
			return 1, loadErr
		}
		definition = loaded
	default:
		return 1, fmt.Errorf("usage: harness workflow run <file>")
	}
	if flags.maxParallel > 0 {
		definition.Limits.MaxParallel = flags.maxParallel
	}

	dir := flags.workdir
	if dir == "" {
		current, cwdErr := os.Getwd()
		if cwdErr != nil {
			return 1, cwdErr
		}
		dir = current
	}
	rt, err := harnessruntime.Build(context.Background(), harnessruntime.Options{
		Workdir: dir,
		Model:   flags.model,
		Profile: flags.profile,
		Pack:    flags.pack,
		Quiet:   true,
	})
	if err != nil {
		return 1, err
	}
	defer rt.Close()

	approver := &cliApprover{auto: flags.yes, lines: bufio.NewReader(os.Stdin)}
	runner := newWorkflowRunner(rt, dir, harnessruntime.Options{Workdir: dir, Model: flags.model, Profile: flags.profile, Pack: flags.pack, Quiet: true})
	defer runner.Close()
	engine, err := workflow.New(workflow.Options{
		Definition: definition,
		Runner:     runner,
		Approvals:  approver,
		Dir:        stateDir,
		RunID:      runID,
		OnEvent: func(event workflow.Event) {
			if flags.asJSON {
				if encoded, err := json.Marshal(event); err == nil {
					fmt.Println(string(encoded))
				}
				return
			}
			if flags.quiet {
				return
			}
			line := fmt.Sprintf("[wf %s] %s", event.RunID, event.Type)
			if event.Step != "" {
				line += " " + event.Step
			}
			if event.Status != "" {
				line += " " + event.Status
			}
			if event.Detail != "" {
				line += ": " + event.Detail
			}
			fmt.Fprintln(os.Stderr, line)
		},
	})
	if err != nil {
		return 1, err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	state, err := engine.Run(ctx)
	if state != nil && !flags.asJSON {
		printRunState(state)
	}
	if err != nil {
		return 1, err
	}
	if state.Status != workflow.RunSucceeded {
		return 1, nil
	}
	return 0, nil
}

// printRunState prints a compact summary.
func printRunState(state *workflow.RunState) {
	fmt.Printf("run %s (%s): %s\n", state.RunID, state.Workflow, state.Status)
	for _, step := range state.Steps {
		detail := step.Status
		if step.Attempts > 1 {
			detail += fmt.Sprintf(" after %d attempts", step.Attempts)
		}
		if step.Error != "" {
			detail += ": " + firstLineOf(step.Error)
		}
		fmt.Printf("  %-16s %s\n", step.ID, detail)
	}
	if state.Error != "" {
		fmt.Printf("  error: %s\n", state.Error)
	}
}

func runWorkflowValidate(args []string) (int, error) {
	if len(args) != 1 {
		return 1, fmt.Errorf("usage: harness workflow validate <file>")
	}
	definition, err := workflow.Load(args[0])
	if err != nil {
		return 1, err
	}
	order, err := definition.Order()
	if err != nil {
		return 1, err
	}
	fmt.Printf("ok %s (%d steps)\n", definition.Name, len(definition.Steps))
	for _, step := range order {
		deps := ""
		if len(step.DependsOn) > 0 {
			deps = " after " + strings.Join(step.DependsOn, ",")
		}
		fmt.Printf("  %-16s %-9s%s\n", step.ID, step.Kind, deps)
	}
	return 0, nil
}

func runWorkflowList(args []string) (int, error) {
	dir := filepath.Join(config.Dir(), "workflows")
	if len(args) == 2 && args[0] == "-dir" {
		dir = args[1]
	} else if len(args) > 0 {
		return 1, fmt.Errorf("usage: harness workflow list [-dir <path>]")
	}
	ids, err := workflow.Runs(dir)
	if err != nil {
		return 1, err
	}
	if len(ids) == 0 {
		fmt.Printf("no runs in %s\n", dir)
		return 0, nil
	}
	for _, id := range ids {
		state, err := workflow.LoadState(dir, id)
		if err != nil || state == nil {
			fmt.Printf("%-32s (unreadable)\n", id)
			continue
		}
		fmt.Printf("%-32s %-11s %-24s %s\n", id, state.Status, state.Workflow, state.FinishedAt)
	}
	return 0, nil
}

func runWorkflowShow(args []string) (int, error) {
	dir := filepath.Join(config.Dir(), "workflows")
	positional := args
	if len(args) == 3 && args[0] == "-dir" {
		dir = args[1]
		positional = args[2:]
	}
	if len(positional) != 1 {
		return 1, fmt.Errorf("usage: harness workflow show [-dir <path>] <run-id>")
	}
	state, err := workflow.LoadState(dir, positional[0])
	if err != nil {
		return 1, err
	}
	if state == nil {
		return 1, fmt.Errorf("no run %q in %s", positional[0], dir)
	}
	encoded, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return 1, err
	}
	fmt.Println(string(encoded))
	return 0, nil
}

func runWorkflowTemplates(args []string) (int, error) {
	if len(args) > 1 {
		return 1, fmt.Errorf("usage: harness workflow templates [name]")
	}
	templates := workflow.Templates()
	if len(args) == 1 {
		definition, ok := workflow.Template(args[0])
		if !ok {
			return 1, fmt.Errorf("no template %q", args[0])
		}
		encoded, err := json.MarshalIndent(definition, "", "  ")
		if err != nil {
			return 1, err
		}
		fmt.Println(string(encoded))
		return 0, nil
	}
	for _, definition := range templates {
		fmt.Printf("%-22s %s\n", definition.Name, definition.Description)
	}
	return 0, nil
}

// workflowRunner runs agent and command steps against one runtime, building a
// second runtime for a step that names a different profile — a role.
type workflowRunner struct {
	rt      *harnessruntime.Runtime
	workdir string
	base    harnessruntime.Options
	// build is injectable so a test can prove the per-profile cache without
	// assembling real runtimes.
	build func(context.Context, harnessruntime.Options) (*harnessruntime.Runtime, error)

	mu       sync.Mutex
	counter  int
	profiles map[string]*harnessruntime.Runtime
}

// newWorkflowRunner builds the runner.
func newWorkflowRunner(rt *harnessruntime.Runtime, workdir string, base harnessruntime.Options) *workflowRunner {
	return &workflowRunner{
		rt:       rt,
		workdir:  workdir,
		base:     base,
		build:    harnessruntime.Build,
		profiles: map[string]*harnessruntime.Runtime{},
	}
}

// AgentWithProfile implements workflow.ProfileRunner: the step runs as another
// profile, which is what makes a maker and a checker two different agents.
func (r *workflowRunner) AgentWithProfile(ctx context.Context, prompt, profile string) (string, error) {
	rt, err := r.runtimeFor(ctx, profile)
	if err != nil {
		return "", err
	}
	result, err := rt.Agent.RunWithImages(ctx, prompt, nil)
	if err != nil {
		return "", err
	}
	return result.Final, nil
}

// runtimeFor returns the runtime for a profile, building it once.
func (r *workflowRunner) runtimeFor(ctx context.Context, profile string) (*harnessruntime.Runtime, error) {
	if strings.TrimSpace(profile) == "" {
		return r.rt, nil
	}
	r.mu.Lock()
	if existing, ok := r.profiles[profile]; ok {
		r.mu.Unlock()
		return existing, nil
	}
	r.mu.Unlock()
	opts := r.base
	opts.Profile = profile
	rt, err := r.build(ctx, opts)
	if err != nil {
		return nil, fmt.Errorf("profile %s: %w", profile, err)
	}
	r.mu.Lock()
	r.profiles[profile] = rt
	r.mu.Unlock()
	return rt, nil
}

// Close releases the per-profile runtimes.
func (r *workflowRunner) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	var errs []error
	for name, rt := range r.profiles {
		if err := rt.Close(); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}
	r.profiles = map[string]*harnessruntime.Runtime{}
	return errors.Join(errs...)
}

// Agent runs one prompt.
func (r *workflowRunner) Agent(ctx context.Context, prompt string) (string, error) {
	result, err := r.rt.Agent.RunWithImages(ctx, prompt, nil)
	if err != nil {
		return "", err
	}
	return result.Final, nil
}

// Command runs one command through the bash tool, so it uses the same
// executor and sandbox policy as every other command the harness runs.
func (r *workflowRunner) Command(ctx context.Context, command string) (workflow.CommandResult, error) {
	tool, ok := r.rt.Tools.Get("bash")
	if !ok {
		return workflow.CommandResult{}, fmt.Errorf("the bash tool is not available")
	}
	encoded, err := json.Marshal(map[string]any{"command": command})
	if err != nil {
		return workflow.CommandResult{}, err
	}
	r.mu.Lock()
	r.counter++
	callID := fmt.Sprintf("wf-%d", r.counter)
	r.mu.Unlock()
	result, err := tool.Execute(ctx, callID, encoded, nil)
	if err != nil {
		return workflow.CommandResult{}, err
	}
	return workflow.CommandResult{Output: result.Content, ExitCode: result.ExitCode}, nil
}

// cliApprover answers an approval gate.
type cliApprover struct {
	auto  bool
	lines *bufio.Reader
	mu    sync.Mutex
}

// Approve implements workflow.Approver.
func (a *cliApprover) Approve(ctx context.Context, step workflow.Step, message string) (bool, error) {
	if a.auto {
		return true, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	fmt.Fprintf(os.Stderr, "\n[wf] %s\n     allow? [y/N] ", message)
	line, err := a.lines.ReadString('\n')
	if err != nil && line == "" {
		return false, nil
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes", nil
}
