package runtime

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/agent"
	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/gitkit"
	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/orchestrator"
	"github.com/NanQiaoMi/auto-harness/session"
	"github.com/NanQiaoMi/auto-harness/tools"
)

// TestSubagentSkillRootsFollowTheParentExecutor pins the remote rule for
// delegated agents: the parent's skill roots come from skillReadRoots,
// which returns nothing when the parent runs on a container or an ssh
// host, so a child inherits no extra root there either. A host skill
// path stays unreadable, exactly as it is for the parent.
func TestSubagentSkillRootsFollowTheParentExecutor(t *testing.T) {
	isolateHome(t)
	workdir := t.TempDir()
	skillDir := writeSkill(t, t.TempDir(), "release-notes")
	remote := remoteExecutorStub{workspace: "/workspace"}

	roots := skillReadRoots(remote, []string{skillDir})
	if roots != nil {
		t.Fatalf("a remote parent contributed roots %v", roots)
	}

	sessionDir := t.TempDir()
	parentSession, err := session.New(sessionDir, "test-model")
	if err != nil {
		t.Fatal(err)
	}
	defer parentSession.Close()

	bus := ext.NewBus()
	registry := tools.NewRegistry()
	for _, tool := range []*tools.Tool{
		tools.NewBashTool(),
		tools.NewReadTool(),
		tools.NewWriteTool(),
		tools.NewEditTool(),
		gitkit.NewGitTool(workdir),
		gitkit.NewCheckpointTool(gitkit.NewCheckpointManager(workdir)),
	} {
		if err := registry.Register(tool); err != nil {
			t.Fatal(err)
		}
	}
	parent := agent.New(agent.Config{Model: "test-model", SystemPrompt: "parent prompt"}, bus, registry)
	parent.Session = parentSession
	parent.SetHistory(parentSession.Messages)

	rt := &subagentRuntime{
		parent:             parent,
		cfg:                &config.Config{Model: "test-model", SessionDir: sessionDir},
		bus:                bus,
		registry:           registry,
		llmReg:             llm.NewRegistry(),
		checkpointLimit:    10,
		checkpointsEnabled: false,
		maxDepth:           3,
		parentWorkdir:      workdir,
		storeDir:           filepath.Join(sessionDir, "subagents", parentSession.Meta.ID),
		sessionDir:         sessionDir,
		quiet:              true,
		// Exactly what Build hands a runtime whose executor is remote.
		skillReadRoots: roots,
	}
	rt.parentSessionPath.set(parentSession.Path)

	prepared, err := rt.factory(context.Background(), orchestrator.Task{
		ID:        "sub-skill-remote",
		Name:      "remote",
		Isolation: orchestrator.IsolationShared,
	})
	if err != nil {
		t.Fatalf("factory: %v", err)
	}
	defer func() { _ = prepared.Worker.Close() }()
	worker := delegatedChild(t, prepared)

	result := runChildTool(t, worker, "read", readArgs(filepath.Join(skillDir, "SKILL.md")))
	if !result.IsError || !strings.Contains(result.Content, "outside") {
		t.Fatalf("child read on a remote parent = %+v", result)
	}
	if strings.Contains(result.Content, "references/format.md") {
		t.Fatalf("the host skill file was read behind the executor: %q", result.Content)
	}
	if data, err := os.Stat(skillDir); err != nil || !data.IsDir() {
		t.Fatalf("fixture: %v", err)
	}
}
