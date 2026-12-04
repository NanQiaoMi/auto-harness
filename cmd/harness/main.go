// Command harness is the auto-harness CLI: a pi-style coding agent
// harness with a streaming REPL, slash commands and one-shot mode.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/gitkit"
	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/perm"
	harnessruntime "github.com/NanQiaoMi/auto-harness/runtime"
	"github.com/NanQiaoMi/auto-harness/session"
	"github.com/NanQiaoMi/auto-harness/version"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "env" {
		code, err := runEnvCommand(os.Args[2:])
		if err != nil {
			fmt.Fprintf(os.Stderr, "harness env: %v\n", err)
		}
		if code != 0 {
			os.Exit(code)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "skill" {
		code, err := runSkillCommand(os.Args[2:])
		if err != nil {
			fmt.Fprintf(os.Stderr, "harness skill: %v\n", err)
		}
		if code != 0 {
			os.Exit(code)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "eval" {
		code, err := runEvalCommand(os.Args[2:])
		if err != nil {
			fmt.Fprintf(os.Stderr, "harness eval: %v\n", err)
		}
		if code != 0 {
			os.Exit(code)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "trace" {
		code, err := runTraceCommand(os.Args[2:])
		if err != nil {
			fmt.Fprintf(os.Stderr, "harness trace: %v\n", err)
		}
		if code != 0 {
			os.Exit(code)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "audit" {
		code, err := runAuditCommand(os.Args[2:])
		if err != nil {
			fmt.Fprintf(os.Stderr, "harness audit: %v\n", err)
		}
		if code != 0 {
			os.Exit(code)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "workflow" {
		code, err := runWorkflowCommand(os.Args[2:])
		if err != nil {
			fmt.Fprintf(os.Stderr, "harness workflow: %v\n", err)
		}
		if code != 0 {
			os.Exit(code)
		}
		return
	}
	if len(os.Args) > 1 && (os.Args[1] == "mcp-serve" || os.Args[1] == "mcp-server") {
		code, err := runMCPServeCommand(os.Args[2:])
		if err != nil {
			fmt.Fprintf(os.Stderr, "harness mcp-serve: %v\n", err)
		}
		if code != 0 {
			os.Exit(code)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "serve" {
		code, err := runServeCommand(os.Args[2:])
		if err != nil {
			fmt.Fprintf(os.Stderr, "harness serve: %v\n", err)
		}
		if code != 0 {
			os.Exit(code)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "plugin" {
		code, err := runPluginScaffoldCommand(os.Args[2:])
		if err != nil {
			fmt.Fprintf(os.Stderr, "harness plugin: %v\n", err)
		}
		if code != 0 {
			os.Exit(code)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "tool" {
		code, err := runToolCommand(os.Args[2:])
		if err != nil {
			fmt.Fprintf(os.Stderr, "harness tool: %v\n", err)
		}
		if code != 0 {
			os.Exit(code)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "pack" {
		code, err := runPackCommand(os.Args[2:])
		if err != nil {
			fmt.Fprintf(os.Stderr, "harness pack: %v\n", err)
		}
		if code != 0 {
			os.Exit(code)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "config" {
		code, err := runConfigCommand(os.Args[2:])
		if err != nil {
			fmt.Fprintf(os.Stderr, "harness config: %v\n", err)
		}
		if code != 0 {
			os.Exit(code)
		}
		return
	}
	var (
		modelFlag        = flag.String("model", "", "model ID (default: config or claude-sonnet-5-5)")
		providerFlag     = flag.String("provider", "", "provider: openai | anthropic (default: inferred from model)")
		baseURLFlag      = flag.String("base-url", "", "provider base URL override")
		systemFlag       = flag.String("system", "", "override the system prompt")
		maxTurns         = flag.Int("max-turns", 0, "cap on agent loop iterations (default 25)")
		maxTokens        = flag.Int("max-tokens", 0, "cap on tokens per completion (provider default)")
		maxRunTokens     = flag.Int("max-run-tokens", 0, "cap on tokens one run may spend, cached ones included (default: no limit)")
		sessionFlag      = flag.String("session", "", "resume session ID")
		listSessions     = flag.Bool("list-sessions", false, "list saved sessions and exit")
		printMode        = flag.Bool("print", false, "one-shot mode: run the given prompt and exit")
		showVersion      = flag.Bool("version", false, "print version and exit")
		quiet            = flag.Bool("quiet", false, "suppress tool/hook notices (model text only)")
		showThinking     = flag.Bool("show-thinking", false, "stream model thinking output to stderr")
		tuiMode          = flag.Bool("tui", false, "use the differential-rendering TUI for the REPL")
		rpcMode          = flag.Bool("rpc", false, "run in RPC mode: JSON commands on stdin, records on stdout")
		modeFlag         = flag.String("mode", "", "output mode: json (one-shot event stream on stdout)")
		noMCP            = flag.Bool("no-mcp", false, "disable MCP servers for this run")
		listMCP          = flag.Bool("mcp-list", false, "list configured MCP servers and exit")
		profileFlag      = flag.String("profile", "", "agent environment profile: name or JSON path")
		packFlag         = flag.String("pack", "", "domain pack: installed name or directory path (default: HARNESS_PACK)")
		listProfilesFlag = flag.Bool("list-profiles", false, "list available agent profiles and exit")
		pluginIndex      = flag.String("plugin-index", os.Getenv("HARNESS_PLUGIN_INDEX"), "plugin registry path or HTTPS URL")
		pluginInstall    = flag.String("plugin-install", "", "install a managed plugin: name[@version]")
		pluginRemove     = flag.String("plugin-remove", "", "remove a managed plugin")
		pluginList       = flag.Bool("plugin-list", false, "list managed plugins and exit")
		pluginVerify     = flag.Bool("plugin-verify", false, "verify the managed plugin lock and trees")
		pluginTrust      = flag.String("plugin-trust", "", "trust a publisher key: publisher=/path/to/public-key")
		pluginUntrust    = flag.String("plugin-untrust", "", "remove trust for one plugin publisher")
		pluginTrustList  = flag.Bool("plugin-trust-list", false, "list trusted plugin publishers and keys")
		pluginUnsigned   = flag.Bool("plugin-allow-unsigned", false, "allow an unsigned remote plugin registry")
		pluginDowngrade  = flag.Bool("plugin-allow-downgrade", false, "allow installing an older version than the lock records")
		noGitCheckpoints = flag.Bool("no-git-checkpoints", false, "disable automatic workspace checkpoints")
		checkpointLimit  = flag.Int("checkpoint-limit", gitkit.DefaultCheckpointLimit, "maximum retained workspace checkpoints")
		noSubagents      = flag.Bool("no-subagents", false, "disable delegated background agents")
		sandboxPlugins   = flag.Bool("sandbox-plugins", false, "confine plugin child processes with the OS sandbox")
		recordPath       = flag.String("record", "", "record provider exchanges to a JSONL file")
		replayPath       = flag.String("replay", "", "replay provider exchanges from a JSONL file")
		doctorFlag       = flag.Bool("doctor", false, "check the environment and configuration, then exit")
		doctorJSON       = flag.Bool("doctor-json", false, "print doctor results as JSON (implies -doctor)")
		evalDir          = flag.String("eval", "", "run an eval suite directory and exit")
		evalReport       = flag.String("eval-report", "eval-report.json", "JSON report path for -eval")
		evalMarkdown     = flag.String("eval-markdown", "", "Markdown report path for -eval")
		evalParallel     = flag.Int("eval-parallel", 1, "concurrent task runs for -eval")
		evalRepeats      = flag.Int("eval-repeats", 0, "override repeat count per task for -eval")
		evalFilter       = flag.String("eval-filter", "", "only eval tasks whose id/name/suite/domain/tags contain this")
		evalKeep         = flag.Bool("eval-keep", false, "keep temporary eval workspaces for inspection")
		evalUserConfig   = flag.Bool("eval-user-config", false, "use the user's harness config in eval child runs")
		evalVerify       = flag.Bool("eval-verify", false, "enable auto-detected verification in eval child runs")
		evalTraces       = flag.String("eval-traces", "failed", "which runs keep their event stream beside the report: failed, all or none")
	)
	var imageFlags stringSliceFlag
	flag.Var(&imageFlags, "image", "attach an image file (repeatable; PNG, JPEG, WebP, GIF)")
	flag.Parse()

	if *rpcMode && len(imageFlags) > 0 {
		fatal(fmt.Errorf("-image cannot be combined with -rpc (pass images per prompt command)"))
	}
	cliImages, err := loadCLIImages(imageFlags)
	if err != nil {
		fatal(err)
	}

	if *checkpointLimit < 1 {
		fatal(fmt.Errorf("-checkpoint-limit must be at least 1"))
	}

	if *showVersion {
		fmt.Println("harness", version.Version)
		return
	}

	// The output mode is one flag: "json" is the machine-readable
	// event stream. The RPC mode has its own flag because it is
	// driven rather than one-shot.
	jsonOutput := false
	switch *modeFlag {
	case "":
	case "json":
		jsonOutput = true
	default:
		fatal(fmt.Errorf("invalid mode %q: valid values are json", *modeFlag))
	}

	if handled, code, err := runPluginCommand(pluginCommandOptions{
		Index:          *pluginIndex,
		Install:        *pluginInstall,
		Remove:         *pluginRemove,
		List:           *pluginList,
		Verify:         *pluginVerify,
		Trust:          *pluginTrust,
		Untrust:        *pluginUntrust,
		TrustList:      *pluginTrustList,
		AllowUnsigned:  *pluginUnsigned,
		AllowDowngrade: *pluginDowngrade,
	}); handled {
		if err != nil {
			fatal(err)
		}
		if code != 0 {
			os.Exit(code)
		}
		return
	}

	cfg, err := config.Load()
	if err != nil {
		fatal(err)
	}
	// Prices are local estimates; configuration may replace them with
	// the deployment's real numbers.
	for model, price := range cfg.ModelPrices {
		llm.SetPrice(model, price)
	}
	if *doctorFlag || *doctorJSON {
		if code := runDoctor(cfg, workdir(), *doctorJSON); code != 0 {
			os.Exit(code)
		}
		return
	}
	if *evalDir != "" {
		code, err := runEvalSuite(cfg, evalSuiteFlags{
			Dir:           *evalDir,
			Report:        *evalReport,
			Markdown:      *evalMarkdown,
			Parallel:      *evalParallel,
			Repeats:       *evalRepeats,
			Filter:        *evalFilter,
			Keep:          *evalKeep,
			UseUserConfig: *evalUserConfig,
			Verify:        *evalVerify,
			Traces:        *evalTraces,
		})
		if err != nil {
			fatal(err)
		}
		if code != 0 {
			os.Exit(code)
		}
		return
	}
	if *listProfilesFlag {
		if err := harnessruntime.ListProfiles(workdir()); err != nil {
			fatal(err)
		}
		return
	}
	if *listSessions {
		list, err := session.List(cfg.SessionDir)
		if err != nil {
			fatal(err)
		}
		if len(list) == 0 {
			fmt.Println("no sessions")
			return
		}
		for _, info := range list {
			fmt.Printf("%s  %3d msgs  %-22s %s\n",
				info.ID, info.Messages, info.CreatedAt.Local().Format("2006-01-02 15:04:05"), info.Model)
		}
		return
	}

	// --- assemble the harness --------------------------------------
	// Everything below this line is the runtime: config overrides,
	// providers, session, tools, extensions, permissions, MCP servers,
	// context management and the agent. The modes only choose how to
	// drive the assembled Runtime.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// The permission layer is an extension, like pi's: the kernel has no
	// permission system of its own. A one-shot run has nobody to approve
	// a call, so it fails safe there.
	//
	// The RPC mode is never interactive: its stdin carries the protocol,
	// not the user's typing, so a permission prompt would eat the
	// client's records. The JSON mode is one-shot like the print mode.
	interactive := !*printMode && !*rpcMode && !jsonOutput && perm.IsTerminal(os.Stdin)

	// The REPL, the permission prompt and the trust prompt share one
	// reader over stdin: several readers over the same stream would steal
	// each other's input.
	var lines perm.LineReader
	if interactive {
		lines = perm.NewLineReader(os.Stdin)
	}

	rt, err := harnessruntime.Build(ctx, harnessruntime.Options{
		Config:           cfg,
		Workdir:          workdir(),
		Interactive:      interactive,
		Lines:            lines,
		Quiet:            *quiet,
		SessionID:        *sessionFlag,
		Model:            *modelFlag,
		Provider:         *providerFlag,
		BaseURL:          *baseURLFlag,
		SystemPrompt:     *systemFlag,
		MaxTurns:         *maxTurns,
		MaxTokens:        *maxTokens,
		MaxRunTokens:     *maxRunTokens,
		Profile:          *profileFlag,
		Pack:             *packFlag,
		NoMCP:            *noMCP,
		NoSubagents:      *noSubagents,
		NoGitCheckpoints: *noGitCheckpoints,
		CheckpointLimit:  *checkpointLimit,
		SandboxPlugins:   *sandboxPlugins,
		RecordPath:       *recordPath,
		ReplayPath:       *replayPath,
		ListMCP:          *listMCP,
	})
	if err != nil {
		fatal(err)
	}
	defer rt.Close()
	shutdown := func() { _ = rt.Close() }

	if rt.MCPListed {
		if rt.MCPListFailed {
			exitStatus(1, shutdown)
		}
		return
	}

	// The UI is just another extension consumer: stream model text as it
	// arrives and show one-line tool notices. The TUI installs its own
	// handlers, so they are only registered here.
	//
	// The RPC mode writes the protocol to stdout, and the JSON mode
	// writes the event stream there, so nothing else may go there: the
	// model's text goes to stderr, and the consumer reads the events off
	// the stream instead.
	if !*tuiMode && !*rpcMode && !jsonOutput {
		rt.Bus.On(ext.EventMessageUpdate, func(e *ext.Event) error {
			if ext.AgentID(e) != "" {
				return nil
			}
			if e.Data != nil {
				if t, _ := e.Data["thinking"].(bool); t {
					if *showThinking {
						fmt.Fprint(os.Stderr, e.Text)
					}
					return nil
				}
			}
			fmt.Print(e.Text)
			return nil
		})
		notice := &toolNotice{registry: rt.Tools, cwd: rt.Workdir}
		notice.install(rt.Bus, *quiet, func() bool { return false }, func(line string) {
			fmt.Fprintf(os.Stderr, "%s\n", line)
		})
		installGuardNotice(rt.Bus, func(line string) {
			fmt.Fprintf(os.Stderr, "%s\n", line)
		})
	}

	_ = rt.Start(ctx)

	// The JSON mode is one-shot like the print mode, but it tells the
	// whole story: the session header first, then every event, then the
	// record that says the run is over.
	if jsonOutput {
		prompt := strings.Join(flag.Args(), " ")
		if strings.TrimSpace(prompt) == "" && len(cliImages) == 0 {
			failStartup(fmt.Errorf("--mode json requires a prompt argument or -image"), shutdown)
		}
		// A skill command is expanded here, the way the print mode does
		// it: the REPL dispatches it through the registry.
		if expanded, ok := rt.ExpandSkill(prompt); ok {
			prompt = expanded
		}
		if code := runJSONMode(ctx, rt.Agent, rt.Session, rt.Bus, prompt, cliImages, rt.Workdir, redactorFunc(rt)); code != 0 {
			exitStatus(code, shutdown)
		}
		return
	}

	if *printMode {
		prompt := strings.Join(flag.Args(), " ")
		if strings.TrimSpace(prompt) == "" && len(cliImages) == 0 {
			failStartup(fmt.Errorf("-print requires a prompt argument or -image"), shutdown)
		}
		// A skill command in one-shot mode is expanded here: the REPL
		// dispatches it through the command registry instead.
		if expanded, ok := rt.ExpandSkill(prompt); ok {
			prompt = expanded
		}
		res, err := rt.Agent.RunWithImages(ctx, prompt, cliImages)
		if err != nil {
			failStartup(err, shutdown)
		}
		if res.Final != "" && !strings.HasSuffix(res.Final, "\n") {
			fmt.Println()
		}
		return
	}

	// The RPC mode is headless: stdout carries the protocol and nothing
	// else, so the model's text and the tool notices must not go there.
	// The RPC server writes the records itself.
	if *rpcMode {
		if err := runRPCMode(ctx, rt, *quiet); err != nil {
			fmt.Fprintf(os.Stderr, "harness: %v\n", err)
			exitStatus(1, shutdown)
		}
		return
	}

	runREPL(ctx, rt, lines, *quiet, *tuiMode, cliImages)
}

// workdir returns the current working directory, used to locate the
// project-local extension directory.
func workdir() string {
	dir, err := os.Getwd()
	if err != nil {
		return "."
	}
	return dir
}

// runREPL is the interactive loop.
func runREPL(ctx context.Context, rt *harnessruntime.Runtime, lines perm.LineReader, quiet bool, tuiMode bool, initialImages []llm.Image) {
	gitOut := newCommandOutput(os.Stdout)
	rt.RegisterCommands(gitOut, &quiet)
	rt.InstallContentCommands(true)

	if tuiMode {
		runTUIREPL(ctx, rt, gitOut, quiet, initialImages)
		return
	}

	fmt.Printf("auto-harness %s — model %s (%s). /help for commands.\n", version.Version, rt.Config.Model, rt.Config.Provider)
	// The REPL, the permission prompt and the trust prompt share one
	// reader over stdin, so none of them steals another's input. The
	// reader is created before the project loads, because the trust
	// prompt may already have consumed a line.
	if lines == nil {
		lines = perm.NewLineReader(os.Stdin)
	}
	rt.SetLineReader(lines)
	scanner := perm.NewScanner(lines)

	// The run happens in the background so the REPL can keep reading:
	// a line typed while the model is working is queued for the next
	// turn instead of being lost or rejected.
	//
	// The channel is the flag: nil means no run is in progress, and
	// only the REPL goroutine assigns it, so nothing here needs a lock.
	var runDone chan struct{}

	startRun := func(prompt string, images []llm.Image) {
		ch := make(chan struct{})
		runDone = ch
		go func() {
			defer close(ch)
			res, err := rt.Agent.RunWithImages(ctx, prompt, images)
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return
			}
			if res.Final != "" && !strings.HasSuffix(res.Final, "\n") {
				fmt.Println()
			}
			// A line typed in the last instant of the run was queued
			// after the agent's last drain; run it here rather than
			// leaving it for the next prompt.
			if err := rt.Agent.Drain(ctx); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
			}
		}()
	}

	// wait blocks until the run in progress ends, if any.
	wait := func() {
		if runDone != nil {
			<-runDone
			runDone = nil
		}
	}

	for {
		fmt.Print("\n> ")
		if !scanner.Scan() {
			fmt.Println()
			// A run in progress still gets to finish: the user may have
			// queued work and pressed Ctrl-C.
			wait()
			return
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		// While a run is in progress, a plain line is a follow-up: it
		// joins the queue the run drains between turns. Slash commands
		// and the "!" shortcut still work, because they never touch the
		// model.
		if runDone != nil && !strings.HasPrefix(line, "/") && !strings.HasPrefix(line, "!") {
			clean, imgs, err := extractPromptImages(line, rt.Workdir)
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				continue
			}
			if err := rt.Agent.EnqueueWithImages(clean, imgs); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
			} else {
				fmt.Printf("[queued: %s]\n", line)
			}
			continue
		}

		if strings.HasPrefix(line, "/") {
			if err := handleCommand(ctx, rt.Commands, line, os.Stdout, os.Stderr); errors.Is(err, harnessruntime.ErrExitREPL) {
				return
			}
			continue
		}
		if err := ctx.Err(); err != nil {
			return
		}
		// The "!" shortcut runs a shell command without asking the
		// model.
		if handled, err := rt.Shell.Handle(ctx, line); handled {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
			}
			continue
		}

		clean, imgs, err := extractPromptImages(line, rt.Workdir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			continue
		}
		if len(initialImages) > 0 {
			imgs = append(initialImages, imgs...)
			initialImages = nil
		}

		// A previous run may still be going; wait for it before starting
		// another, so two runs never interleave on one history.
		wait()
		startRun(clean, imgs)
	}
}

// handleCommand dispatches a slash line to the command registry.
func handleCommand(ctx context.Context, commands *ext.CommandRegistry, line string, out, errOut io.Writer) error {
	name, args := line, ""
	if i := strings.IndexAny(line, " \t"); i > 0 {
		name, args = line[:i], strings.TrimSpace(line[i+1:])
	}
	name = strings.TrimPrefix(name, "/")
	// Builtins take precedence over suffixed extension collisions.
	c, ok := commands.Get(name)
	if !ok {
		fmt.Fprintf(out, "unknown command /%s — try /help\n", name)
		return nil
	}
	if err := c.Handler(ctx, args); err != nil {
		if errors.Is(err, harnessruntime.ErrExitREPL) {
			return harnessruntime.ErrExitREPL
		}
		fmt.Fprintf(errOut, "/%s: %v\n", name, err)
	}
	return nil
}

func compactArgs(args []byte) string {
	s := string(args)
	if len(s) > 120 {
		s = s[:120] + "…"
	}
	return s
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "harness:", err)
	os.Exit(1)
}

// failStartup releases resources that would normally be closed by
// deferred calls. os.Exit skips those defers, so every startup failure
// after a resource has started must name its cleanup explicitly.
func failStartup(err error, cleanups ...func()) {
	for _, cleanup := range cleanups {
		if cleanup != nil {
			cleanup()
		}
	}
	fatal(err)
}

// exitStatus is the non-error counterpart used by inspection commands
// that need a non-zero exit code after printing a report.
func exitStatus(status int, cleanups ...func()) {
	for _, cleanup := range cleanups {
		if cleanup != nil {
			cleanup()
		}
	}
	os.Exit(status)
}

// redactorFunc exposes the runtime's redactor as a byte-level hook.
func redactorFunc(rt *harnessruntime.Runtime) func([]byte) []byte {
	if rt == nil || rt.Redact == nil {
		return nil
	}
	return rt.Redact.RedactBytes
}
