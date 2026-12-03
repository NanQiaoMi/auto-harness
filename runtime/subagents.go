package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/NanQiaoMi/auto-harness/agent"
	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/contextmgr"
	"github.com/NanQiaoMi/auto-harness/executor"
	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/gitkit"
	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/orchestrator"
	"github.com/NanQiaoMi/auto-harness/sandbox"
	"github.com/NanQiaoMi/auto-harness/session"
	"github.com/NanQiaoMi/auto-harness/tools"
)

// subagentRuntime builds a fresh agent for each delegated task. The
// parent agent and each child share the extension bus (so permissions
// and telemetry still apply) but not sessions, context managers or
// workspace-bound tools.
type subagentRuntime struct {
	parent             *agent.Agent
	cfg                *config.Config
	bus                *ext.Bus
	registry           *tools.Registry
	llmReg             *llm.Registry
	routing            *routingOptions
	contextOpts        contextmgr.Options
	checkpointLimit    int
	checkpointsEnabled bool
	maxDepth           int
	parentWorkdir      string
	storeDir           string
	sessionDir         string
	quiet              bool
	parentSessionPath  pathRef
	// skillReadRoots are the directories this run loaded skills from.
	// A child inherits the parent's system prompt, which advertises
	// every skill by <location>, so the child's read-only tools have to
	// reach the same directories; otherwise the child can see a skill
	// and cannot open it. The value comes from the parent's executor
	// (see skillReadRoots), so a remote parent contributes nothing and
	// a child keeps the workspace-only rule there.
	skillReadRoots []string
}

type pathRef struct {
	mu    sync.RWMutex
	value string
}

func (p *pathRef) set(value string) {
	p.mu.Lock()
	p.value = value
	p.mu.Unlock()
}

func (p *pathRef) get() string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.value
}

// factory is the orchestrator worker factory for the real harness.
func (r *subagentRuntime) factory(ctx context.Context, task orchestrator.Task) (orchestrator.Prepared, error) {
	workspace, isolation, err := r.workspaceFor(ctx, task)
	if err != nil {
		return orchestrator.Prepared{}, err
	}
	cleanupWorkspace := isolation == orchestrator.IsolationWorktree
	defer func() {
		if cleanupWorkspace {
			_ = gitkit.RemoveWorktree(context.Background(), r.parentWorkdir, workspace, true)
		}
	}()
	model := strings.TrimSpace(task.Model)
	if model == "" {
		model = r.parent.Config().Model
	}
	sess, err := session.NewChild(r.sessionDir, model, r.parentSessionPath.get(),
		"subagent: "+task.Name)
	if err != nil {
		return orchestrator.Prepared{}, err
	}
	cleanupSession := true
	defer func() {
		if cleanupSession {
			_ = sess.Close()
		}
	}()

	checkpointMgr := gitkit.NewCheckpointManager(workspace)
	checkpointMgr.Limit = r.checkpointLimit
	checkpointMgr.BindSession = func(kind gitkit.CheckpointKind, tool string) gitkit.SessionBinding {
		return checkpointSessionBinding(sess, kind, tool)
	}

	gitDirs, _ := gitkit.GitDirs(ctx, workspace)
	allowNetwork := true
	if r.cfg.Sandbox {
		allowNetwork = r.cfg.SandboxAllowNetwork
	}
	childRegistry := r.registry.Clone()
	// The plan belongs to the parent session. A delegated agent writing
	// it would update the wrong transcript, so the tool is not exposed
	// to subagents; they still get the rest of the cloned registry.
	_ = childRegistry.Unregister("todo")
	// Background processes are parent-session state as well: the table
	// and its logs outlive one delegated task, and a child's workspace
	// may be a different worktree, so a child would start servers it
	// cannot clean up and the parent cannot see.
	_ = childRegistry.Unregister("process")
	// Memory belongs to the primary conversation: a child's session
	// scope would point at the parent's session file, and two writers
	// to the same store are not worth the coordination. The child still
	// has the rest of the cloned registry.
	_ = childRegistry.Unregister("memory_search")
	_ = childRegistry.Unregister("memory_write")
	_ = childRegistry.Unregister("memory_forget")
	// Ingesting documents is a deliberate, parent-level action: it
	// writes the shared store and may fetch the network. A child may
	// still search and list what the parent ingested.
	_ = childRegistry.Unregister("knowledge_ingest")
	// The forge installs into the user's tool directory and registers the
	// result in its own registry. A child must not write the shared
	// directory while another child (or the parent) is reading it.
	_ = childRegistry.Unregister("tool_forge")
	if err := replaceAgentTools(childRegistry, workspace, checkpointMgr, gitDirs, allowNetwork, r.skillReadRoots); err != nil {
		return orchestrator.Prepared{}, err
	}
	if task.Depth >= r.maxDepth {
		names := make([]string, 0)
		for _, tool := range childRegistry.GetActiveTools() {
			if tool.Name != "agent" {
				names = append(names, tool.Name)
			}
		}
		if err := childRegistry.SetActiveToolsExact(names); err != nil {
			return orchestrator.Prepared{}, err
		}
	}

	parentCfg := r.parent.Config()
	systemPrompt := parentCfg.SystemPrompt + subagentPrompt(task, workspace, isolation)
	artifactStore := contextmgr.NewFileArtifactStore(r.artifactDir(sess))
	ag := agent.New(agent.Config{
		Model:         model,
		SystemPrompt:  systemPrompt,
		AgentID:       task.ID,
		ParentAgentID: task.ParentID,
		Workspace:     workspace,
		Artifacts:     artifactStore,
		MaxTokens:     parentCfg.MaxTokens,
		ContextWindow: r.contextOpts.ContextWindow,
		MaxTurns:      parentCfg.MaxTurns,
		Guard:         parentCfg.Guard,
		PromptCache:   parentCfg.PromptCache,
		// Routing travels: a child must be able to finish when the
		// provider is down, and it should not retry a model the parent
		// just found unhealthy. The USD cap travels too, because it is
		// a per-run ceiling, not a tree-wide pool.
		Fallbacks:   parentCfg.Fallbacks,
		Health:      parentCfg.Health,
		MaxRunUSD:   parentCfg.MaxRunUSD,
		CostOf:      parentCfg.CostOf,
		Temperature: parentCfg.Temperature,
		Thinking:    parentCfg.Thinking,
		// The same tools fail the same way one level down, so the
		// retry policy travels with them. The token budget does not:
		// a delegated run has its own spend, and handing every child
		// the parent's limit would multiply it by the number of
		// children rather than bounding the tree.
		MaxRetries:              parentCfg.MaxRetries,
		RetryBaseDelay:          parentCfg.RetryBaseDelay,
		RetryMaxDelay:           parentCfg.RetryMaxDelay,
		RateLimitRetries:        parentCfg.RateLimitRetries,
		RateLimitRetryBaseDelay: parentCfg.RateLimitRetryBaseDelay,
		RateLimitRetryBudget:    parentCfg.RateLimitRetryBudget,
		ToolMaxRetries:          parentCfg.ToolMaxRetries,
		ToolRetryDelay:          parentCfg.ToolRetryDelay,
		ContextBudget: func(modelID string) (int, int) {
			if info, ok := r.llmReg.Model(modelID); ok {
				return info.ContextWindow, info.MaxOutput
			}
			return 0, 0
		},
		Resolver: func(modelID string) (llm.Provider, error) {
			return r.llmReg.ProviderFor(modelID, "")
		},
	}, r.bus, childRegistry)
	ag.Session = sess
	// A delegated agent shares the extension bus, so it shares the
	// context policies too: a policy that injects project rules or
	// replaces compaction must not silently stop applying one level
	// down.
	ag.ContextPolicy = r.parent.ContextPolicy
	if r.checkpointsEnabled {
		ag.Checkpointer = checkpointMgr
	}
	summarize := func(ctx context.Context, messages []llm.Message, maxTokens int) (string, error) {
		return summarizeWithRoutes(r.llmReg, r.routing, model, nil, ctx, messages, maxTokens)
	}
	ag.Compactor = func(ctx context.Context, messages []llm.Message) ([]llm.Message, error) {
		summary, err := summarize(ctx, messages, 2048)
		if err != nil {
			return nil, fmt.Errorf("agent: summarizer: %w", err)
		}
		return []llm.Message{contextmgr.SummaryMessage(summary)}, nil
	}
	ag.Logf = func(format string, args ...any) {
		if !r.quiet {
			fmt.Fprintf(os.Stderr, "[subagent %s] "+format+"\n",
				append([]any{task.ID}, args...)...)
		}
	}
	ag.SetHistory(sess.Messages)

	contextMgr := contextmgr.NewManager(
		r.contextOpts,
		nil,
		contextmgr.SummarizerFunc(summarize),
		artifactStore,
	)
	ag.SetContextManager(contextMgr)

	if r.checkpointsEnabled {
		if _, created, err := checkpointMgr.Create(ctx, "subagent start",
			gitkit.CheckpointManual, "subagent"); err != nil {
			if !errors.Is(err, gitkit.ErrNotRepository) {
				return orchestrator.Prepared{}, fmt.Errorf("subagent checkpoint: %w", err)
			}
		} else if created && !r.quiet {
			fmt.Fprintf(os.Stderr, "[subagent %s] workspace checkpoint created in %s\n",
				task.ID, workspace)
		}
	}

	cleanupSession = false
	cleanupWorkspace = false
	return orchestrator.Prepared{
		Worker: &delegatedWorker{
			agent: ag,
			sess:  sess,
		},
		SessionID:   sess.Meta.ID,
		SessionPath: sess.Path,
		Workspace:   workspace,
		Isolation:   isolation,
	}, nil
}

func (r *subagentRuntime) workspaceFor(ctx context.Context, task orchestrator.Task) (string, orchestrator.Isolation, error) {
	if task.Isolation == orchestrator.IsolationShared {
		return r.parentWorkdir, orchestrator.IsolationShared, nil
	}
	root, err := gitkit.Repository(ctx, r.parentWorkdir)
	if err != nil {
		if errors.Is(err, gitkit.ErrNotRepository) {
			if task.Isolation == orchestrator.IsolationWorktree {
				return "", "", fmt.Errorf("worktree isolation requires a Git repository")
			}
			return r.parentWorkdir, orchestrator.IsolationShared, nil
		}
		return "", "", err
	}
	path := filepath.Join(r.storeDir, "workspaces", task.ID)
	worktree, err := gitkit.AddDetachedWorktree(ctx, root, path)
	if err != nil {
		return "", "", fmt.Errorf("create isolated worktree: %w", err)
	}
	return worktree, orchestrator.IsolationWorktree, nil
}

// replaceAgentTools re-roots the cloned registry at the child's
// workspace. skillRoots is the read-only list the parent's read and
// document tools already carry (see skillReadRoots): the child's system
// prompt is the parent's, so the skills it advertises must stay
// readable one level down. Only the two read-only tools receive them —
// write, edit, apply_patch and bash keep the workspace-only rule.
func replaceAgentTools(registry *tools.Registry, workspace string, checkpointMgr *gitkit.Manager,
	gitDirs []string, allowNetwork bool, skillRoots []string) error {
	var bash *tools.Tool
	if runner := scopedSandboxRunner(workspace, gitDirs, allowNetwork); runner != nil {
		bash = tools.NewSandboxedBashToolAt(workspace, runner)
	} else {
		bash = tools.NewBashToolAt(workspace)
	}
	childExec := executor.NewLocal(workspace)
	for _, tool := range []*tools.Tool{
		bash,
		tools.NewReadToolWithReadRoots(childExec, workspace, skillRoots),
		tools.NewWriteToolAt(workspace),
		tools.NewEditToolAt(workspace),
		tools.NewGrepTool(childExec, workspace),
		tools.NewRepoMapTool(childExec, workspace),
		tools.NewApplyPatchTool(childExec, workspace),
		tools.NewDocumentToolWithReadRoots(childExec, workspace, skillRoots),
		gitkit.NewGitTool(workspace),
		gitkit.NewCheckpointTool(checkpointMgr),
	} {
		if _, ok := registry.Get(tool.Name); !ok {
			continue
		}
		if err := registry.Replace(tool); err != nil {
			return err
		}
	}
	return nil
}

func scopedSandboxRunner(workspace string, gitDirs []string, allowNetwork bool) tools.SandboxRunner {
	if !sandbox.Available() {
		return nil
	}
	profile := sandbox.DefaultProfile(workspace)
	profile.WritePaths = append(profile.WritePaths, gitDirs...)
	profile.AllowNetwork = allowNetwork
	return func(ctx context.Context, command, workdir string) (string, bool, error) {
		return sandbox.Exec(ctx, command, profile, workdir)
	}
}

func (r *subagentRuntime) artifactDir(sess *session.Session) string {
	base := ""
	if r.cfg.Context != nil {
		base = strings.TrimSpace(r.cfg.Context.ArtifactDir)
	}
	if base == "" {
		base = filepath.Join(filepath.Dir(sess.Path), "artifacts")
	}
	return filepath.Join(base, sess.Meta.ID)
}

func subagentPrompt(task orchestrator.Task, workspace string, isolation orchestrator.Isolation) string {
	var b strings.Builder
	b.WriteString("\n\n## Delegated subagent\n")
	fmt.Fprintf(&b, "You are delegated task %s", task.ID)
	if task.ParentID != "" {
		fmt.Fprintf(&b, " under parent task %s", task.ParentID)
	}
	b.WriteString(". Work independently and return a concise final report: what changed, what you verified, and any remaining risk.\n")
	fmt.Fprintf(&b, "Workspace: %s\n", workspace)
	if isolation == orchestrator.IsolationShared {
		b.WriteString("Isolation: shared parent workspace. Be especially careful not to overwrite unrelated user changes.\n")
	} else {
		b.WriteString("Isolation: linked Git worktree. Edit only inside this workspace; the parent workspace is read-only to you.\n")
	}
	b.WriteString("Use workspace-relative paths. Do not ask the parent for information that can be discovered from the workspace.\n")
	return b.String()
}

type delegatedWorker struct {
	agent *agent.Agent
	sess  *session.Session
}

func (w *delegatedWorker) Run(ctx context.Context, prompt string) (orchestrator.Outcome, error) {
	result, err := w.agent.Run(ctx, prompt)
	if result == nil {
		return orchestrator.Outcome{}, err
	}
	outcome := orchestrator.Outcome{
		Turns: result.Turns,
		Usage: result.Usage,
	}
	outcome.Summary = strings.TrimSpace(result.Final)
	if outcome.Summary == "" {
		outcome.Summary = fmt.Sprintf(
			"Delegated agent finished after %d turn(s) without a final text report.", result.Turns)
	}
	return outcome, err
}

func (w *delegatedWorker) Close() error {
	if w == nil || w.sess == nil {
		return nil
	}
	return w.sess.Close()
}
