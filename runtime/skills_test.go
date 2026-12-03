package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/executor"
	"github.com/NanQiaoMi/auto-harness/skills"
	"github.com/NanQiaoMi/auto-harness/tools"
)

// writeSkill puts one skill and the file it references under a skills
// root, which is the layout discovery expects: <root>/<name>/SKILL.md.
// It returns the skill's directory.
func writeSkill(t *testing.T, root, name string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Join(dir, "references"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	body := "---\nname: " + name + "\ndescription: How to write release notes.\n---\n\nRead references/format.md first.\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "references", "format.md"), []byte("# format\n"), 0o644); err != nil {
		t.Fatalf("write reference: %v", err)
	}
	return dir
}

// buildSkillsRuntime assembles a real runtime against a model endpoint
// that is never called: the test drives the tools directly, so no model
// interface is involved.
func buildSkillsRuntime(t *testing.T, home, workdir string) *Runtime {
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
		NoSubagents:      true,
		NoGitCheckpoints: true,
		NoMCP:            true,
	})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	return rt
}

// runRegisteredTool executes a built-in tool the way the agent would,
// with no model in the loop.
func runRegisteredTool(t *testing.T, rt *Runtime, name, args string) tools.Result {
	t.Helper()
	tool, ok := rt.Tools.Get(name)
	if !ok {
		t.Fatalf("tool %q is not registered", name)
	}
	result, err := tool.Execute(context.Background(), "test-call", json.RawMessage(args),
		func(tools.Update) {})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return result
}

func readArgs(path string) string {
	return `{"path":` + quoteJSON(path) + `}`
}

// quoteJSON quotes a path for a tool argument.
func quoteJSON(s string) string {
	data, err := json.Marshal(s)
	if err != nil {
		return `""`
	}
	return string(data)
}

// TestUserSkillsAreReadableOutsideTheWorkspace is the regression for
// R5-1: the system prompt advertises a skill by location, the model
// reads SKILL.md, and the user's skills live in ~/.harness/skills —
// outside the workspace. Before the read roots, every one of them failed
// with "outside the delegated workspace" on a local run.
func TestUserSkillsAreReadableOutsideTheWorkspace(t *testing.T) {
	home := isolateHome(t)
	skillDir := writeSkill(t, filepath.Join(home, skills.ConfigDirName, skills.SkillsDirName), "release-notes")
	workdir := t.TempDir()
	rt := buildSkillsRuntime(t, home, workdir)

	if rt.skills == nil || rt.skills.registry.Len() != 1 {
		t.Fatalf("skills = %+v", rt.skills)
	}

	result := runRegisteredTool(t, rt, "read", readArgs(filepath.Join(skillDir, "SKILL.md")))
	if result.IsError {
		t.Fatalf("read SKILL.md = %s", result.Content)
	}
	if !strings.Contains(result.Content, "references/format.md") {
		t.Fatalf("SKILL.md content = %q", result.Content)
	}

	// The reference beside SKILL.md resolves against the skill's
	// directory, which is inside the same read-only root.
	result = runRegisteredTool(t, rt, "read", readArgs(filepath.Join(skillDir, "references", "format.md")))
	if result.IsError || !strings.Contains(result.Content, "# format") {
		t.Fatalf("read reference = %+v", result)
	}

	// Read-only means read-only: the write and edit tools are built
	// without the roots and keep refusing the same path.
	skillFile := filepath.Join(skillDir, "SKILL.md")
	result = runRegisteredTool(t, rt, "write",
		`{"path":`+quoteJSON(skillFile)+`,"content":"overwritten\n"}`)
	if !result.IsError || !strings.Contains(result.Content, "outside") {
		t.Fatalf("write into a skill dir = %+v", result)
	}
	result = runRegisteredTool(t, rt, "edit",
		`{"path":`+quoteJSON(skillFile)+`,"old_string":"Read","new_string":"Skip"}`)
	if !result.IsError || !strings.Contains(result.Content, "outside") {
		t.Fatalf("edit in a skill dir = %+v", result)
	}
	if data, err := os.ReadFile(skillFile); err != nil || strings.Contains(string(data), "Skip") {
		t.Fatalf("SKILL.md changed: %q, %v", string(data), err)
	}

	// The roots are the skills directories, not ~/.harness and not
	// $HOME: a file one level above them stays unreadable.
	neighbour := filepath.Join(home, skills.ConfigDirName, "neighbour.txt")
	if err := os.WriteFile(neighbour, []byte("private\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	result = runRegisteredTool(t, rt, "read", readArgs(neighbour))
	if !result.IsError || !strings.Contains(result.Content, "outside") {
		t.Fatalf("read a sibling of the skills root = %+v", result)
	}

	// A skill directory may hold a symlink; it may not be a way out.
	outside := t.TempDir()
	target := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(target, []byte("private\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := os.Symlink(target, filepath.Join(skillDir, "escape.md")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	result = runRegisteredTool(t, rt, "read", readArgs(filepath.Join(skillDir, "escape.md")))
	if !result.IsError || !strings.Contains(result.Content, "outside") {
		t.Fatalf("read through an escaping symlink = %+v", result)
	}
	if strings.Contains(result.Content, "private") {
		t.Fatalf("the symlink target was read: %q", result.Content)
	}
}

// TestSkillReadRootsAreOnlyTheLoadedDirectories keeps the roots narrow:
// a directory that contributed no skill is not opened, so adding an
// empty directory to a profile does not widen the file tools.
func TestSkillReadRootsAreOnlyTheLoadedDirectories(t *testing.T) {
	isolateHome(t)
	skillRoot := t.TempDir()
	writeSkill(t, skillRoot, "release-notes")
	empty := t.TempDir()
	workdir := t.TempDir()

	setup := loadSkills(&config.Config{}, workdir, false, []string{empty, skillRoot}, nil)
	if setup.registry.Len() != 1 {
		t.Fatalf("skills = %v", setup.registry.Names())
	}
	roots := skillReadRoots(executor.NewLocal(workdir), setup.dirs)
	if len(roots) != 1 || roots[0] != skillRoot {
		t.Fatalf("roots = %v, want only %s", roots, skillRoot)
	}
	if roots := skillReadRoots(executor.NewLocal(workdir), nil); roots != nil {
		t.Fatalf("a run without skills got roots %v", roots)
	}
}

// TestSkillReadRootsStopAtARemoteExecutor pins the documented behavior:
// a skill file lives on the host, the read tool's bytes come from the
// container or the ssh host, so a remote run keeps the workspace-only
// rule instead of reading a second filesystem behind the executor's
// back.
func TestSkillReadRootsStopAtARemoteExecutor(t *testing.T) {
	isolateHome(t)
	skillRoot := t.TempDir()
	skillDir := writeSkill(t, skillRoot, "release-notes")
	workdir := t.TempDir()
	remote := remoteExecutorStub{workspace: "/workspace"}

	roots := skillReadRoots(remote, []string{skillDir})
	if roots != nil {
		t.Fatalf("remote roots = %v, want none", roots)
	}
	// The same rule the tool gets: no roots, so the workspace-only
	// container rule refuses a host path.
	read := tools.NewReadToolWithReadRoots(remote, remote.Workspace(), roots)
	result, err := read.Execute(context.Background(), "test-call",
		json.RawMessage(readArgs(filepath.Join(skillDir, "SKILL.md"))), func(tools.Update) {})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !result.IsError || !strings.Contains(result.Content, "outside") {
		t.Fatalf("remote read = %+v", result)
	}
	// The local executor with the same directories does open them, so
	// the test is measuring the backend and not an empty fixture.
	local := executor.NewLocal(workdir)
	if roots := skillReadRoots(local, []string{skillDir}); len(roots) != 1 {
		t.Fatalf("local roots = %v", roots)
	}
}

// remoteExecutorStub is an executor whose paths are not host paths. Only
// the backend identity is used by the path policy; the file methods are
// never reached.
type remoteExecutorStub struct {
	workspace string
}

func (s remoteExecutorStub) Name() string      { return executor.BackendSSH }
func (s remoteExecutorStub) Workspace() string { return s.workspace }
func (s remoteExecutorStub) Close() error      { return nil }

func (s remoteExecutorStub) Run(context.Context, executor.Command) (executor.Result, error) {
	return executor.Result{}, errors.New("remote stub")
}

func (s remoteExecutorStub) ReadFile(context.Context, string) ([]byte, error) {
	return nil, errors.New("remote stub")
}

func (s remoteExecutorStub) WriteFile(context.Context, string, []byte, fs.FileMode) error {
	return errors.New("remote stub")
}

func (s remoteExecutorStub) Stat(context.Context, string) (executor.FileInfo, error) {
	return executor.FileInfo{}, errors.New("remote stub")
}
