package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/NanQiaoMi/auto-harness/executor"
	"github.com/NanQiaoMi/auto-harness/mcp"
	harnessruntime "github.com/NanQiaoMi/auto-harness/runtime"
	"github.com/NanQiaoMi/auto-harness/skills"
	"github.com/NanQiaoMi/auto-harness/tools"
)

const mcpServeUsage = `usage: harness mcp-serve [options]

Exposes harness tools to another MCP host (an editor, a desktop client,
another agent) over stdio. The workspace is also exposed read-only as
resources, and the loaded skills as prompts.

options:
  -tools <list>       comma-separated tool names, or "all" (default: the
                      read-oriented set below)
  -agent              also expose ask_harness: run this harness with a prompt
  -allow-shell        permit bash and process in the exposure list
  -workdir <path>     project root (default: current directory)
  -model <id>         model for the runtime behind the tools
  -profile <name>     agent profile
  -pack <name>        domain pack
  -timeout <seconds>  per-call budget (default 120)

default tools: read, grep, repo_map, webfetch, websearch, document,
knowledge_search, knowledge_list, memory_search

The default set is read-oriented on purpose. bash, process and tool_forge
can run anything the user can, so they need -allow-shell even when named
explicitly. Permission questions have no terminal here: a call that needs
confirmation is denied, exactly like the other non-interactive modes.

resources: the workspace's text files, as file:///absolute-path URIs,
bounded by depth/count/size (see docs/mcp-serve.md). prompts: one per
loaded skill. Nothing watches the filesystem: send SIGHUP to re-announce
the lists (notifications/resources/list_changed and
notifications/prompts/list_changed) after the skill library changes.
`

// defaultMCPTools is the read-oriented surface.
var defaultMCPTools = []string{
	"read", "grep", "repo_map", "webfetch", "websearch", "document",
	"knowledge_search", "knowledge_list", "memory_search",
}

// shellTools are the tools that run arbitrary programs.
var shellTools = map[string]bool{"bash": true, "process": true, "tool_forge": true}

// runMCPServeCommand handles "harness mcp-serve ...".
func runMCPServeCommand(args []string) (int, error) {
	flags := flag.NewFlagSet("mcp-serve", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	toolList := flags.String("tools", "", "tool names or all")
	withAgent := flags.Bool("agent", false, "expose ask_harness")
	allowShell := flags.Bool("allow-shell", false, "permit bash and process")
	workdir := flags.String("workdir", "", "project root")
	model := flags.String("model", "", "model")
	profile := flags.String("profile", "", "agent profile")
	packName := flags.String("pack", "", "domain pack")
	timeout := flags.Int("timeout", 120, "per-call budget in seconds")
	if err := flags.Parse(args); err != nil {
		fmt.Fprint(os.Stderr, mcpServeUsage)
		return 1, err
	}
	if flags.NArg() > 0 {
		return 1, fmt.Errorf("usage: harness mcp-serve [options]")
	}

	dir := *workdir
	if dir == "" {
		current, err := os.Getwd()
		if err != nil {
			return 1, err
		}
		dir = current
	}
	// The runtime is built once: every tool call shares the workspace,
	// session and permission set of this process.
	rt, err := harnessruntime.Build(context.Background(), harnessruntime.Options{
		Workdir: dir,
		Model:   *model,
		Profile: *profile,
		Pack:    *packName,
		Quiet:   true,
	})
	if err != nil {
		return 1, err
	}
	defer rt.Close()

	exposed, err := selectServerTools(rt.Tools, *toolList, *allowShell, time.Duration(*timeout)*time.Second)
	if err != nil {
		return 1, err
	}
	if *withAgent {
		exposed = append(exposed, agentTool(rt))
	}
	if len(exposed) == 0 {
		return 1, fmt.Errorf("nothing to expose: every selected tool is missing")
	}

	server := mcp.NewServer(mcp.ServerOptions{
		Name:         "auto-harness",
		Title:        "auto-harness tools",
		Version:      version,
		Instructions: "Tools from an auto-harness workspace. Calls that would need confirmation are denied: this process has no terminal.",
		Tools:        exposed,
		Resources:    workspaceResources(rt, logf),
		Prompts: &mcp.SkillPrompts{
			Skills: func(context.Context) ([]*skills.Skill, error) {
				return rt.SkillList(), nil
			},
		},
		Logf: logf,
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// stdout belongs to the protocol; diagnostics are on stderr.
	fmt.Fprintf(os.Stderr, "harness mcp-serve: exposing %d tool(s)\n", len(exposed))
	go announceReloads(ctx, server)
	if err := server.Serve(ctx, os.Stdin, os.Stdout); err != nil {
		return 1, err
	}
	return 0, nil
}

// logf writes one diagnostic line to stderr.
func logf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "[mcp-serve] "+format+"\n", args...)
}

// workspaceResources exposes the runtime's workspace as read-only resources.
//
// The path rule is the tool layer's, injected rather than reimplemented: a
// resource that resolves here is a path the read tool could open, and an
// escape is refused with the same message. The workspace root is the
// executor's, so a docker run serves /workspace/... rather than the host
// path that mounts it.
func workspaceResources(rt *harnessruntime.Runtime, logf func(string, ...any)) mcp.ResourceSource {
	ex := rt.Executor()
	if ex == nil {
		return nil
	}
	root := ex.Workspace()
	return &mcp.WorkspaceResources{
		Root:     root,
		Remote:   executor.IsRemote(ex),
		Resolve:  func(path string) (string, error) { return tools.ResolveToolPath(root, path, ex) },
		ReadFile: ex.ReadFile,
		Logf:     logf,
	}
}

// announceReloads sends the list_changed notifications on SIGHUP.
//
// Nothing watches the workspace or the skills directory: the resource and
// prompt lists are enumerated when the client asks, so the only thing a
// watcher could do is turn every editor save into protocol traffic. The
// explicit trigger is the operator's signal, which is also what a future
// reload path would call through the same two methods.
func announceReloads(ctx context.Context, server *mcp.Server) {
	reload := make(chan os.Signal, 1)
	signal.Notify(reload, syscall.SIGHUP)
	defer signal.Stop(reload)
	for {
		select {
		case <-ctx.Done():
			return
		case <-reload:
			resources := server.NotifyResourcesListChanged()
			prompts := server.NotifyPromptsListChanged()
			logf("reload: resources list_changed=%t prompts list_changed=%t", resources, prompts)
		}
	}
}

// selectServerTools resolves a selection into MCP tools.
//
// A name that does not exist is an error rather than a silent omission: a
// client that cannot see a tool it expected should hear about it at startup,
// not on the first call.
func selectServerTools(registry *tools.Registry, selection string, allowShell bool, callTimeout time.Duration) ([]mcp.ServerTool, error) {
	if registry == nil {
		return nil, fmt.Errorf("no tool registry")
	}
	var names []string
	// An explicit selection is a promise: a name that does not exist is a
	// mistake worth stopping for. The default list is a wish: it names the
	// tools this build usually has, and a registry without web search
	// simply exposes fewer of them.
	selection = strings.TrimSpace(selection)
	explicit := selection != ""
	switch {
	case !explicit:
		names = defaultMCPTools
	case strings.EqualFold(selection, "all"):
		for _, tool := range registry.GetAllTools() {
			names = append(names, tool.Name)
		}
	default:
		for _, part := range strings.Split(selection, ",") {
			if name := strings.TrimSpace(part); name != "" {
				names = append(names, name)
			}
		}
	}

	var out []mcp.ServerTool
	var missing []string
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		tool, ok := registry.Get(name)
		if !ok {
			missing = append(missing, name)
			continue
		}
		if shellTools[name] && !allowShell {
			// Refusing loudly beats silently dropping: a client that
			// asked for bash needs to know why it is absent.
			return nil, fmt.Errorf("tool %q runs arbitrary programs; add -allow-shell to expose it", name)
		}
		out = append(out, adaptTool(tool, callTimeout))
	}
	if len(missing) > 0 && explicit {
		return nil, fmt.Errorf("unknown tool(s): %s", strings.Join(missing, ", "))
	}
	return out, nil
}

// adaptTool wraps a harness tool as an MCP tool.
func adaptTool(tool *tools.Tool, callTimeout time.Duration) mcp.ServerTool {
	var counter atomic.Int64
	return mcp.ServerTool{
		Name:        tool.Name,
		Title:       tool.Label,
		Description: tool.Description,
		InputSchema: tool.Parameters,
		Call: func(ctx context.Context, args map[string]any) (mcp.ServerToolResult, error) {
			encoded, err := json.Marshal(args)
			if err != nil {
				return mcp.ServerToolResult{}, err
			}
			callID := fmt.Sprintf("mcp-%d", counter.Add(1))
			if callTimeout > 0 {
				// A client that vanishes must not leave a tool running
				// forever; the caller's own deadline may be absent.
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, callTimeout)
				defer cancel()
			}
			result, err := tool.Execute(ctx, callID, encoded, nil)
			if err != nil {
				return mcp.ServerToolResult{}, err
			}
			content := []mcp.Content{{Type: "text", Text: result.Content}}
			return mcp.ServerToolResult{
				Content:    content,
				Structured: result.Structured,
				IsError:    result.IsError,
			}, nil
		},
	}
}

// agentTool exposes the whole agent as one MCP tool: a client that wants
// multi-step work calls it with a prompt.
func agentTool(rt *harnessruntime.Runtime) mcp.ServerTool {
	return mcp.ServerTool{
		Name:        "ask_harness",
		Title:       "Run the harness agent",
		Description: "Run this coding agent with a prompt and return its final answer. Use it for multi-step work; single tool calls are cheaper.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"prompt": map[string]any{"type": "string", "description": "What to do."},
			},
			"required": []any{"prompt"},
		},
		Call: func(ctx context.Context, args map[string]any) (mcp.ServerToolResult, error) {
			prompt, _ := args["prompt"].(string)
			if strings.TrimSpace(prompt) == "" {
				return mcp.ServerToolResult{
					Content: []mcp.Content{{Type: "text", Text: "prompt is required"}},
					IsError: true,
				}, nil
			}
			// A long agent run must still end: the client's deadline is
			// usually shorter than the run.
			runCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
			defer cancel()
			result, err := rt.Agent.RunWithImages(runCtx, prompt, nil)
			if err != nil {
				return mcp.ServerToolResult{}, err
			}
			text := result.Final
			if strings.TrimSpace(text) == "" {
				text = "(the agent finished without a final message: " + string(result.StopReason) + ")"
			}
			return mcp.TextResult(text), nil
		},
	}
}
