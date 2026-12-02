package runtime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/session"
)

// ErrExitREPL tells the interactive loop to stop.
var ErrExitREPL = errors.New("exit requested")

// RegisterCommands wires the harness's built-in slash commands onto the
// registry extensions use.
//
// The registry is filled here rather than in the CLI because the RPC
// mode exposes the same commands to its client, and a future serve mode
// must not copy the list.
func (r *Runtime) RegisterCommands(out io.Writer, quiet *bool) {
	commands := r.Commands
	ag := r.Agent
	sess := r.Session
	cfg := r.Config
	llmReg := r.LLM
	extMgr := r.Extensions
	loader := r.loader
	mcpSetup := r.mcp
	permSetup := r.perms
	telemetrySetup := r.telemetry
	trustSetup := r.trust
	profileSetup := r.profile
	checkpointMgr := r.Checkpoints
	subagents := r.Subagents

	registerTreeCommands(commands, &treeSession{sess: sess, ag: ag, dir: cfg.SessionDir, bus: r.Bus})
	registerGitCommands(commands, checkpointMgr, ag, sess, out)
	registerAgentCommands(commands, subagents, out)
	registerMemoryCommands(commands, r.memory)
	registerKnowledgeCommands(commands, r.knowledge)
	commands.Register("trust", &ext.Command{
		Description: "show or set the project trust decision",
		Handler: func(ctx context.Context, args string) error {
			if strings.TrimSpace(args) == "" {
				trustSetup.report(func(line string) { fmt.Println(line) })
				return nil
			}
			msg, err := trustSetup.apply(args)
			if err != nil {
				return err
			}
			fmt.Println(msg)
			return nil
		},
	})
	commands.Register("help", &ext.Command{
		Description: "list available commands",
		Handler: func(ctx context.Context, args string) error {
			names := commands.List()
			sort.Strings(names)
			for _, n := range names {
				if c, ok := commands.Get(n); ok {
					fmt.Printf("/%-14s %s\n", n, c.Description)
				}
			}
			return nil
		},
	})
	commands.Register("tools", &ext.Command{
		Description: "list registered tools",
		Handler: func(ctx context.Context, args string) error {
			for _, t := range ag.Tools.GetAllTools() {
				fmt.Printf("%-10s %s\n", t.Name, t.Description)
			}
			return nil
		},
	})
	commands.Register("profile", &ext.Command{
		Description: "show the active agent environment profile and its assembly",
		Handler: func(ctx context.Context, args string) error {
			provider := ""
			if ag.Provider() != nil {
				provider = ag.Provider().Name()
			}
			profileSetup.report(cfg, ag.Tools, loader, mcpSetup, r.skills, r.prompts,
				ag.Config().Model, provider)
			return nil
		},
	})
	commands.Register("plugins", &ext.Command{
		Description: "list discovered plugins, versions and load state",
		Handler: func(ctx context.Context, args string) error {
			loader.report(extMgr)
			return nil
		},
	})
	commands.Register("model", &ext.Command{
		Description: "show or switch the model: /model <id> (cross-provider aware)",
		Handler: func(ctx context.Context, args string) error {
			if args == "" {
				fmt.Println(ag.Config().Model)
				return nil
			}
			// Validate the model resolves to a provider before switching.
			if _, err := llmReg.Resolve(args, ""); err != nil {
				return fmt.Errorf("%w (use /models to list known models)", err)
			}
			// A model outside the deployment allowlist would be refused
			// on its first request; say so here rather than switching the
			// session onto a model that cannot run.
			if allowlist := llmReg.ModelAllowlist(); !llm.AllowsModel(allowlist, args) {
				return fmt.Errorf("llm: model %q is not in the allowlist (allowed: %s)",
					args, strings.Join(allowlist, ", "))
			}
			ag.SetModel(args)
			sess.SetModel(args)
			fmt.Println("model set to", args)
			return nil
		},
	})
	commands.Register("models", &ext.Command{
		Description: "list known models and their providers",
		Handler: func(ctx context.Context, args string) error {
			models := llmReg.Models()
			if len(models) == 0 {
				fmt.Println("no models registered")
				return nil
			}
			cur := ag.Config().Model
			for _, m := range models {
				mark := " "
				if m.ID == cur {
					mark = "*"
				}
				proto := m.Protocol
				if proto == "" {
					proto = "-"
				}
				fmt.Printf("%s %-30s %-12s %-10s %s\n", mark, m.ID, proto, m.Provider, m.Name)
			}
			return nil
		},
	})
	commands.Register("sessions", &ext.Command{
		Description: "list saved sessions",
		Handler: func(ctx context.Context, args string) error {
			list, err := session.List(cfg.SessionDir)
			if err != nil {
				return err
			}
			for _, info := range list {
				fmt.Printf("%s  %3d msgs  %s\n", info.ID, info.Messages, info.CreatedAt.Local().Format("2006-01-02 15:04:05"))
			}
			return nil
		},
	})
	commands.Register("compact", &ext.Command{
		Description: "compress the conversation history into a summary",
		Handler: func(ctx context.Context, args string) error {
			before := len(ag.History())
			if err := ag.Compact(ctx); err != nil {
				return err
			}
			fmt.Printf("compacted: %d -> %d messages\n", before, len(ag.History()))
			return nil
		},
	})
	commands.Register("context", &ext.Command{
		Description: "show the context budget, estimate and last automatic compaction",
		Handler: func(ctx context.Context, args string) error {
			status, ok := ag.ContextStatus()
			if !ok {
				fmt.Println("context manager: not configured")
				return nil
			}
			percent := 0.0
			if status.PromptBudget > 0 {
				percent = float64(status.EstimatedTokens) / float64(status.PromptBudget) * 100
			}
			fmt.Printf("model:               %s\n", status.Model)
			fmt.Printf("context window:      %d tokens\n", status.ContextWindow)
			fmt.Printf("output reservation:  %d tokens\n", status.MaxOutputTokens)
			fmt.Printf("prompt budget:       %d tokens (%d safety reserve)\n",
				status.PromptBudget, status.ReserveTokens)
			fmt.Printf("current estimate:    %d tokens (%.1f%% of budget)\n",
				status.EstimatedTokens, percent)
			if status.EstimateScale > 0 {
				fmt.Printf("estimate calibration: x%.3f from %d request(s)\n",
					status.EstimateScale, status.EstimateSamples)
			}
			fmt.Printf("automatic compact:   %.0f%% of budget (%d tokens)\n",
				status.CompactAt*100, status.CompactThresholdTokens)
			fmt.Printf("recent history:      %d tokens / at least %d units\n",
				status.KeepRecentTokens, status.KeepRecentMessages)
			fmt.Printf("summary completion:  %d tokens\n", status.SummaryMaxTokens)
			if status.ArtifactDir != "" {
				fmt.Printf("artifact directory:  %s\n", status.ArtifactDir)
			}
			if last := status.LastCompaction; last != nil {
				fmt.Printf("last auto compact:   %d -> %d tokens, %d artifact(s), summary %d bytes, %s\n",
					last.TokensBefore, last.TokensAfter, last.Artifacts,
					last.SummaryBytes, last.At.Local().Format("2006-01-02 15:04:05"))
			} else {
				fmt.Println("last auto compact:   none in this process")
			}
			return nil
		},
	})
	commands.Register("quiet", &ext.Command{
		Description: "toggle tool/hook notices",
		Handler: func(ctx context.Context, args string) error {
			*quiet = !*quiet
			fmt.Println("quiet:", *quiet)
			return nil
		},
	})
	commands.Register("reload", &ext.Command{
		Description: "reload extensions: /reload [extension-dir]",
		Handler: func(ctx context.Context, args string) error {
			// An explicit directory overrides the configured ones for
			// this reload only.
			if strings.TrimSpace(args) != "" {
				loader.cfg.ExtensionDirs = append([]string{args}, loader.cfg.ExtensionDirs...)
			}
			before := len(extMgr.LoadedNames())
			extensions := loader.build()
			if err := loader.missingPluginError(); err != nil {
				return err
			}
			if err := extMgr.Reload(extensions...); err != nil {
				return err
			}
			if err := loader.selectedPluginError(extMgr); err != nil {
				return err
			}
			after := extMgr.LoadedNames()
			fmt.Printf("reloaded %d extensions: %s\n", len(after), strings.Join(after, ", "))
			if len(after) != before {
				fmt.Printf("(was %d)\n", before)
			}
			return nil
		},
	})
	commands.Register("extensions", &ext.Command{
		Description: "list loaded extensions",
		Handler: func(ctx context.Context, args string) error {
			names := extMgr.LoadedNames()
			if len(names) == 0 {
				fmt.Println("no extensions loaded")
				return nil
			}
			for _, n := range names {
				fmt.Println("•", n)
			}
			return nil
		},
	})
	commands.Register("mcp", &ext.Command{
		Description: "inspect MCP servers: /mcp | /mcp add <name> ... | /mcp remove <name>",
		Handler: func(ctx context.Context, args string) error {
			fields := strings.Fields(args)
			if len(fields) == 0 {
				mcpSetup.report()
				return nil
			}
			switch fields[0] {
			case "add":
				name, server, err := parseServerFlags(fields[1:])
				if err != nil {
					return err
				}
				if err := mcpSetup.addCommand(name, server); err != nil {
					return err
				}
				fmt.Printf("added MCP server %q to %s\n", name, mcpSetup.userPath)
				fmt.Println("run /reload to connect it in this session")
				return nil
			case "remove":
				if len(fields) < 2 {
					return fmt.Errorf("usage: /mcp remove <name>")
				}
				if err := mcpSetup.removeCommand(fields[1]); err != nil {
					return err
				}
				fmt.Printf("removed MCP server %q\n", fields[1])
				fmt.Println("run /reload to apply the change")
				return nil
			case "list":
				mcpSetup.listCommand()
				return nil
			default:
				return fmt.Errorf("usage: /mcp | /mcp add <name> [--url <url>] [--env K=V] -- <command> | /mcp remove <name>")
			}
		},
	})
	commands.Register("permissions", &ext.Command{
		Description: "show the permission rules: /permissions [allow <path>]",
		Handler: func(ctx context.Context, args string) error {
			fields := strings.Fields(args)
			if len(fields) == 0 {
				permSetup.report()
				return nil
			}
			switch fields[0] {
			case "allow":
				if len(fields) < 2 {
					return fmt.Errorf("usage: /permissions allow <path>")
				}
				return permSetup.allowPath(expandHomePath(fields[1]))
			default:
				return fmt.Errorf("usage: /permissions | /permissions allow <path>")
			}
		},
	})
	commands.Register("telemetry", &ext.Command{
		Description: "show the telemetry state: /telemetry [on|off|path|endpoint|prometheus]",
		Handler: func(ctx context.Context, args string) error {
			fields := strings.Fields(args)
			if len(fields) == 0 {
				telemetrySetup.report()
				return nil
			}
			switch fields[0] {
			case "on":
				cfg.Telemetry = true
				fmt.Println("telemetry on (takes effect on the next run)")
				return nil
			case "off":
				cfg.Telemetry = false
				fmt.Println("telemetry off (takes effect on the next run)")
				return nil
			case "path":
				fmt.Println(telemetrySetup.path)
				return nil
			case "endpoint":
				fmt.Println(telemetrySetup.endpoint)
				return nil
			case "prometheus":
				fmt.Println(telemetrySetup.prometheusEndpoint)
				return nil
			default:
				return fmt.Errorf("usage: /telemetry | /telemetry on | /telemetry off | /telemetry path | /telemetry endpoint | /telemetry prometheus")
			}
		},
	})
	commands.Register("exit", &ext.Command{
		Description: "quit the REPL",
		Handler: func(ctx context.Context, args string) error {
			return ErrExitREPL
		},
	})
}

// InstallContentCommands installs the prompt templates and skills as
// slash commands.
//
// reports adds /prompts and /skills, which describe what was loaded; the
// RPC mode installs the templates themselves without those two.
func (r *Runtime) InstallContentCommands(reports bool) {
	if r.prompts != nil {
		r.prompts.install(r.Commands, r.Agent)
		if reports {
			r.Commands.Register("prompts", &ext.Command{
				Description: "show the prompt templates and the project context files",
				Handler: func(ctx context.Context, args string) error {
					r.prompts.report(r.prompts.out)
					return nil
				},
			})
		}
	}
	if r.skills != nil {
		r.skills.install(r.Commands, r.Agent)
		if reports {
			r.Commands.Register("skills", &ext.Command{
				Description: "show the available skills and where they came from",
				Handler: func(ctx context.Context, args string) error {
					r.skills.report(r.skills.out)
					return nil
				},
			})
		}
	}
}
