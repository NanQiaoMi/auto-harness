package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/gitkit"
	"github.com/NanQiaoMi/auto-harness/orchestrator"
	"github.com/NanQiaoMi/auto-harness/rpc"
	harnessruntime "github.com/NanQiaoMi/auto-harness/runtime"
)

// runRPCMode runs the harness as a long-lived subprocess driven by
// JSON records on stdin.
//
// The mode is headless: stdout carries the protocol and nothing else,
// so the diagnostics that the REPL would print on stdout go to stderr
// instead. A client that reads stdout must never find anything but
// records there.
//
// The command registry is filled with the builtins, the prompt
// templates and the skills, so a client can ask what the harness
// knows and invoke any of it.
func runRPCMode(ctx context.Context, rt *harnessruntime.Runtime, quiet bool) error {
	// The builtins go on the registry so get_commands reports them and
	// a client can invoke them.
	commandOut := newCommandOutput(os.Stderr)
	rt.RegisterCommands(commandOut, &quiet)
	rt.InstallContentCommands(false)

	server := rpc.NewServer(rt.Agent, rt.Session, rt.Commands, os.Stdout)
	// A session new_session opened is the server's to close; the startup
	// session stays with the runtime.
	defer server.Close()
	server.OnSessionChange = rt.NotifySessionChange

	// The RPC server can replace the session (new_session), so resolve
	// the binding at checkpoint time instead of capturing the startup
	// session. User-shell snapshots belong to the current position, not
	// to a model turn.
	rt.Checkpoints.BindSession = func(kind gitkit.CheckpointKind, tool string) gitkit.SessionBinding {
		return harnessruntime.CheckpointSessionBinding(server.CurrentSession(), kind, tool)
	}
	server.SessionDir = rt.Config.SessionDir
	server.Profile = rt.ProfilePayload
	server.Plugins = rt.PluginsPayload
	if rt.Subagents != nil {
		server.Agents = func() []orchestrator.Task {
			return rt.Subagents.List("", true)
		}
		server.AgentTask = func(id string) (orchestrator.Task, error) {
			task, ok := rt.Subagents.Get(id)
			if !ok {
				return orchestrator.Task{}, fmt.Errorf("delegated agent %q not found", id)
			}
			return task, nil
		}
		server.CancelAgent = func(ctx context.Context, id string) error {
			if _, ok := rt.Subagents.Get(id); !ok {
				return fmt.Errorf("delegated agent %q not found", id)
			}
			return rt.Subagents.Cancel(ctx, id)
		}
	}
	if rt.Checkpoints != nil {
		server.Checkpoints = rt.Checkpoints.List
		server.CreateCheckpoint = func(ctx context.Context, label string) (gitkit.Checkpoint, bool, error) {
			if strings.TrimSpace(label) == "" {
				label = "manual checkpoint"
			}
			return rt.Checkpoints.Create(ctx, label, gitkit.CheckpointManual, "rpc")
		}
		server.RewindCheckpoint = func(ctx context.Context, selector string, resetHead bool) (gitkit.RewindResult, error) {
			return rt.Checkpoints.Rewind(ctx, selector, resetHead)
		}
		server.UndoTurn = func(ctx context.Context, selector string) (gitkit.TurnRewindResult, error) {
			return rt.UndoTurn(ctx, server.CurrentSession(), selector)
		}
	}
	server.Models = func() []rpc.ModelInfo {
		models := rt.LLM.Models()
		out := make([]rpc.ModelInfo, 0, len(models))
		for _, m := range models {
			out = append(out, rpc.ModelInfo{
				ID:       m.ID,
				Name:     m.Name,
				Provider: m.Provider,
				Protocol: m.Protocol,
			})
		}
		return out
	}
	// The bash command runs through the same tool the model uses, so
	// the sandbox and the permission layer apply to it.
	if rt.Shell != nil {
		runner := rt.Shell.Runner
		server.Bash = func(ctx context.Context, command string) (string, int, error) {
			result, err := runner.Run(ctx, command)
			if err != nil {
				return result.Content, result.ExitCode, err
			}
			// A non-zero exit is a failure even though the tool
			// reported no error: the tool says so in the result, and
			// the client needs to see it.
			if result.IsError {
				return result.Content, result.ExitCode, fmt.Errorf("command failed")
			}
			return result.Content, result.ExitCode, nil
		}
		// The command is the client's own, so it is not the model's
		// permission gate's business — but an extension that vetoes a
		// user's shell command must veto it here too. The event is the
		// same one the "!" shortcut emits.
		server.Gate = func(command string) error {
			ev := &ext.Event{Type: ext.EventUserBash, BashCommand: command}
			if err := rt.Bus.Emit(ev); err != nil {
				return err
			}
			if ev.Block {
				reason := ev.BlockReason
				if reason == "" {
					reason = "blocked by an extension"
				}
				return fmt.Errorf("shellext: %s", reason)
			}
			return nil
		}
	}

	// The events go to the client: the harness's own bus becomes the
	// event stream.
	unsubscribe := server.Install(rt.Bus)
	defer unsubscribe()

	if err := server.Serve(ctx, os.Stdin); err != nil {
		return fmt.Errorf("rpc: %w", err)
	}
	return nil
}
