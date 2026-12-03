package runtime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/executor"
	"github.com/NanQiaoMi/auto-harness/gitkit"
	"github.com/NanQiaoMi/auto-harness/orchestrator"
	"github.com/NanQiaoMi/auto-harness/skills"
	"github.com/NanQiaoMi/auto-harness/tools"
)

// buildSubagentSkillsRuntime assembles a real Runtime with delegated
// agents enabled and no model endpoint that is ever called: the test
// drives the child's tools directly.
func buildSubagentSkillsRuntime(t *testing.T, home, workdir string) *Runtime {
	t.Helper()
	disabled := false
	cfg := &config.Config{
		Provider:   "openai",
		Model:      "mock-model",
		BaseURL:    "http://127.0.0.1:1/v1",
		APIKey:     "test-key",
		SessionDir: filepath.Join(home, ".harness", "sessions"),
		Planning:   &config.PlanningConfig{Enabled: &disabled},
		Memory:     &config.MemoryConfig{Enabled: &disabled},
	}
	rt, err := Build(context.Background(), Options{
		Config:           cfg,
		Workdir:          workdir,
		Quiet:            true,
		NoGitCheckpoints: true,
		NoMCP:            true,
	})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	return rt
}

// delegatedChild returns the agent a delegated task runs as.
func delegatedChild(t *testing.T, prepared orchestrator.Prepared) *delegatedWorker {
	t.Helper()
	worker, ok := prepared.Worker.(*delegatedWorker)
	if !ok {
		t.Fatalf("worker type = %T", prepared.Worker)
	}
	return worker
}

// runChildTool executes one of the child's tools the way the child's
// agent would, with no model in the loop.
func runChildTool(t *testing.T, worker *delegatedWorker, name, args string) tools.Result {
	t.Helper()
	tool, ok := worker.agent.Tools.Get(name)
	if !ok {
		t.Fatalf("the delegated agent has no %q tool", name)
	}
	result, err := tool.Execute(context.Background(), "test-call", json.RawMessage(args),
		func(tools.Update) {})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return result
}

// TestSubagentReadsLoadedSkillOutsideItsWorkspace is the regression for
// R5-5: the child inherits the parent's system prompt, so it sees the
// <available_skills> block and every <location> in it, but its read tool
// was rooted at the child workspace only. A user-level skill lives in
// ~/.harness/skills, outside every workspace, so the child could see the
// skill and not open it.
//
// Both isolation modes are covered: a shared workspace and a linked
// worktree resolve to different directories, and only the second one is
// outside the parent's tree.
func TestSubagentReadsLoadedSkillOutsideItsWorkspace(t *testing.T) {
	cases := []struct {
		name      string
		isolation orchestrator.Isolation
	}{
		{"shared", orchestrator.IsolationShared},
		{"worktree", orchestrator.IsolationWorktree},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			repo := newGitCommandRepo(t)
			if err := os.WriteFile(filepath.Join(repo, "tracked.txt"), []byte("base\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			runGitCommand(t, repo, "add", "tracked.txt")
			runGitCommand(t, repo, "commit", "-m", "base")

			home := isolateHome(t)
			skillDir := writeSkill(t, filepath.Join(home, skills.ConfigDirName, skills.SkillsDirName), "release-notes")
			skillFile := filepath.Join(skillDir, "SKILL.md")

			rt := buildSubagentSkillsRuntime(t, home, repo)
			if rt.skills == nil || rt.skills.registry.Len() != 1 {
				t.Fatalf("the parent loaded no skill: %+v", rt.skills)
			}
			if rt.subagentRT == nil {
				t.Fatal("the runtime has no delegated-agent factory")
			}
			prepared, err := rt.subagentRT.factory(context.Background(), orchestrator.Task{
				ID:        "sub-skill-" + tc.name,
				Name:      "skill reader",
				Isolation: tc.isolation,
			})
			if err != nil {
				t.Fatalf("factory: %v", err)
			}
			defer func() {
				_ = prepared.Worker.Close()
				if prepared.Isolation == orchestrator.IsolationWorktree {
					_ = gitkit.RemoveWorktree(context.Background(), repo, prepared.Workspace, true)
				}
			}()
			if prepared.Isolation != tc.isolation {
				t.Fatalf("isolation = %q, want %q", prepared.Isolation, tc.isolation)
			}
			worker := delegatedChild(t, prepared)

			// The premise: the skill is advertised to the child, by path.
			prompt := worker.agent.Config().SystemPrompt
			if !strings.Contains(prompt, "<available_skills>") {
				t.Fatalf("the child prompt carries no skill block:\n%s", prompt)
			}
			if !strings.Contains(prompt, skillFile) {
				t.Fatalf("the child prompt does not name %s:\n%s", skillFile, prompt)
			}

			// Seeing it must mean reading it.
			result := runChildTool(t, worker, "read", readArgs(skillFile))
			if result.IsError {
				t.Fatalf("child read SKILL.md = %s", result.Content)
			}
			if !strings.Contains(result.Content, "references/format.md") {
				t.Fatalf("child read SKILL.md = %q", result.Content)
			}
			// A file inside the same skill directory resolves too, which
			// is what "read references/format.md" in the prompt means.
			result = runChildTool(t, worker, "read", readArgs(filepath.Join(skillDir, "references", "format.md")))
			if result.IsError || !strings.Contains(result.Content, "# format") {
				t.Fatalf("child read reference = %+v", result)
			}

			// Read-only means read-only: the child's write tool keeps the
			// workspace-only rule.
			result = runChildTool(t, worker, "write",
				`{"path":`+quoteJSON(skillFile)+`,"content":"overwritten\n"}`)
			if !result.IsError || !strings.Contains(result.Content, "outside") {
				t.Fatalf("child write into a skill dir = %+v", result)
			}
			if data, err := os.ReadFile(skillFile); err != nil || strings.Contains(string(data), "overwritten") {
				t.Fatalf("SKILL.md changed: %q err=%v", string(data), err)
			}

			// The read root is the skills directory, not the home: a
			// sibling of it stays unreadable.
			neighbour := filepath.Join(home, skills.ConfigDirName, "neighbour.txt")
			if err := os.WriteFile(neighbour, []byte("private\n"), 0o644); err != nil {
				t.Fatalf("write: %v", err)
			}
			result = runChildTool(t, worker, "read", readArgs(neighbour))
			if !result.IsError || !strings.Contains(result.Content, "outside") {
				t.Fatalf("child read a sibling of the skills root = %+v", result)
			}
			if strings.Contains(result.Content, "private") {
				t.Fatalf("the neighbour was read: %q", result.Content)
			}
		})
	}
}

// TestSubagentReadRootsNeverWidenTheWorkspace pins the other half of the
// rule: a host path that is not a loaded skill directory is refused, and
// the refusal is the same message the workspace rule gives.
func TestSubagentReadRootsNeverWidenTheWorkspace(t *testing.T) {
	home := isolateHome(t)
	workdir := t.TempDir()
	rt := buildSubagentSkillsRuntime(t, home, workdir)
	if rt.subagentRT == nil {
		t.Fatal("the runtime has no delegated-agent factory")
	}
	prepared, err := rt.subagentRT.factory(context.Background(), orchestrator.Task{
		ID:        "sub-skill-narrow",
		Name:      "narrow",
		Isolation: orchestrator.IsolationShared,
	})
	if err != nil {
		t.Fatalf("factory: %v", err)
	}
	defer func() { _ = prepared.Worker.Close() }()
	worker := delegatedChild(t, prepared)

	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("private\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	result := runChildTool(t, worker, "read", readArgs(secret))
	if !result.IsError || !strings.Contains(result.Content, "outside") {
		t.Fatalf("child read of an unloaded path = %+v", result)
	}
	if strings.Contains(result.Content, "private") {
		t.Fatalf("the secret was read: %q", result.Content)
	}
}

// TestSkillDirsSkipDirectoriesWithNoSelectedSkill is the accompanying
// profile fix: with a partial selection, a directory whose skills were
// all filtered out must not enter the read-only roots. Otherwise a
// profile that names one skill silently opens every other skill
// directory the user happens to have on disk.
func TestSkillDirsSkipDirectoriesWithNoSelectedSkill(t *testing.T) {
	isolateHome(t)
	selectedRoot := t.TempDir()
	writeSkill(t, selectedRoot, "release-notes")
	otherRoot := t.TempDir()
	writeSkill(t, otherRoot, "commit-style")
	workdir := t.TempDir()

	setup := loadSkills(&config.Config{}, workdir, false,
		[]string{selectedRoot, otherRoot}, []string{"release-notes"})
	if names := setup.registry.Names(); len(names) != 1 || names[0] != "release-notes" {
		t.Fatalf("skills = %v", names)
	}
	if len(setup.dirs) != 1 || setup.dirs[0] != selectedRoot {
		t.Fatalf("dirs = %v, want only %s", setup.dirs, selectedRoot)
	}
	roots := skillReadRoots(executor.NewLocal(workdir), setup.dirs)
	if len(roots) != 1 || roots[0] != selectedRoot {
		t.Fatalf("roots = %v, want only %s", roots, selectedRoot)
	}
}
