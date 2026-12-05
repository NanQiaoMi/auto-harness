package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/executor"
)

func TestRegistryCloneAndReplaceAreIndependent(t *testing.T) {
	registry := NewRegistry()
	if err := registry.Register(NewReadTool()); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(NewWriteTool()); err != nil {
		t.Fatal(err)
	}
	if err := registry.SetActiveToolsExact([]string{"read"}); err != nil {
		t.Fatal(err)
	}

	clone := registry.Clone()
	replacement := NewReadToolAt(t.TempDir())
	if err := clone.Replace(replacement); err != nil {
		t.Fatal(err)
	}
	original, _ := registry.Get("read")
	replaced, _ := clone.Get("read")
	if original == replaced {
		t.Fatal("clone replacement changed the parent registry")
	}
	if active := clone.GetActiveTools(); len(active) != 1 || active[0].Name != "read" {
		t.Fatalf("clone active tools = %+v", active)
	}
	missing := NewReadTool()
	missing.Name = "missing"
	if err := clone.Replace(missing); err == nil {
		t.Fatal("replacing a different name succeeded")
	}
}

func TestWorkspaceToolsConfineRelativePaths(t *testing.T) {
	root := t.TempDir()
	write := NewWriteToolAt(root)
	read := NewReadToolAt(root)

	result := execTool(t, write, `{"path":"sub/a.txt","content":"hello\n"}`)
	if result.IsError || !strings.Contains(result.Content, filepath.Join(root, "sub", "a.txt")) {
		t.Fatalf("write = %+v", result)
	}
	result = execTool(t, read, `{"path":"sub/a.txt"}`)
	if result.IsError || !strings.Contains(result.Content, "hello") {
		t.Fatalf("read = %+v", result)
	}
	result = execTool(t, write, `{"path":"../escape.txt","content":"no"}`)
	if !result.IsError || !strings.Contains(result.Content, "outside") {
		t.Fatalf("escape write = %+v", result)
	}
}

func TestBashToolAtUsesWorkspace(t *testing.T) {
	root := t.TempDir()
	tool := NewBashToolAt(root)
	// cmd.exe prints the working directory with a bare "cd"; a "pwd" on a
	// Windows PATH is usually MSYS's, which prints /tmp/… instead.
	printDir := "pwd"
	if runtime.GOOS == "windows" {
		printDir = "cd"
	}
	result := execTool(t, tool, `{"command":"`+printDir+`"}`)
	if result.IsError || strings.TrimSpace(result.Content) != root {
		t.Fatalf("pwd = %+v", result)
	}
	result = execTool(t, tool, `{"command":"pwd","workdir":".."}`)
	if !result.IsError || !strings.Contains(result.Content, "outside") {
		t.Fatalf("escaping workdir = %+v", result)
	}
}

func TestWorkspaceToolsRejectSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "outside")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	write := NewWriteToolAt(root)
	result := execTool(t, write, `{"path":"outside/escape.txt","content":"no"}`)
	if !result.IsError || !strings.Contains(result.Content, "outside") {
		t.Fatalf("symlink escape write = %+v", result)
	}
	if _, err := os.Stat(filepath.Join(outside, "escape.txt")); !os.IsNotExist(err) {
		t.Fatalf("write escaped through symlink: %v", err)
	}
}

func TestSandboxedBashToolAtPreservesWorkspaceRunner(t *testing.T) {
	root := t.TempDir()
	var gotWorkdir string
	tool := NewSandboxedBashToolAt(root, func(ctx context.Context, command, workdir string) (string, bool, error) {
		gotWorkdir = workdir
		return "ok", true, nil
	})
	result := execTool(t, tool, `{"command":"true"}`)
	if result.IsError || result.Content != "ok" {
		t.Fatalf("sandboxed result = %+v", result)
	}
	if gotWorkdir != root {
		t.Fatalf("sandbox workdir = %q, want %q", gotWorkdir, root)
	}
}

// writeSkillFixture writes a skill outside the workspace: a SKILL.md and
// the file it references relative to its own directory. It returns the
// workspace, the skills root and the skill's own directory.
func writeSkillFixture(t *testing.T) (workspace, skillRoot, skillDir string) {
	t.Helper()
	workspace = t.TempDir()
	skillRoot = t.TempDir()
	skillDir = filepath.Join(skillRoot, "release-notes")
	if err := os.MkdirAll(filepath.Join(skillDir, "references"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	body := "---\nname: release-notes\ndescription: How to write them.\n---\n\nRead references/format.md first.\n"
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "references", "format.md"), []byte("# format\n"), 0o644); err != nil {
		t.Fatalf("write reference: %v", err)
	}
	return workspace, skillRoot, skillDir
}

// pathArgs builds a read argument for an absolute path.
func pathArgs(path string) string {
	return fmt.Sprintf(`{"path":%q}`, path)
}

// TestReadToolReadsLoadedSkillDirs covers the progressive-disclosure
// contract: the system prompt advertises a skill by location and the
// model reads the file, which lives outside the workspace. Without the
// extra read-only roots every skill on a local run was unreadable.
func TestReadToolReadsLoadedSkillDirs(t *testing.T) {
	workspace, skillRoot, skillDir := writeSkillFixture(t)
	read := NewReadToolWithReadRoots(executor.NewLocal(workspace), workspace, []string{skillRoot})

	result := execTool(t, read, pathArgs(filepath.Join(skillDir, "SKILL.md")))
	if result.IsError {
		t.Fatalf("read SKILL.md = %s", result.Content)
	}
	if !strings.Contains(result.Content, "references/format.md") {
		t.Fatalf("SKILL.md content = %q", result.Content)
	}

	// The reference the skill names relatively has to be readable with
	// the same roots: a skill is a directory, not one file.
	result = execTool(t, read, pathArgs(filepath.Join(skillDir, "references", "format.md")))
	if result.IsError {
		t.Fatalf("read reference = %s", result.Content)
	}
	if !strings.Contains(result.Content, "# format") {
		t.Fatalf("reference content = %q", result.Content)
	}

	// The same path without the roots is still refused, so the access
	// comes from the read-only list and not from a wider rule.
	plain := NewReadToolAt(workspace)
	result = execTool(t, plain, pathArgs(filepath.Join(skillDir, "SKILL.md")))
	if !result.IsError || !strings.Contains(result.Content, "outside") {
		t.Fatalf("read without roots = %+v", result)
	}
}

// TestWriteAndEditKeepTheWorkspaceOnlyRule checks the half of the fix
// that must not move: the read-only roots are read-only. Write and edit
// are built without them, and a skill directory is refused like any
// other path outside the workspace.
func TestWriteAndEditKeepTheWorkspaceOnlyRule(t *testing.T) {
	workspace, _, skillDir := writeSkillFixture(t)
	skillFile := filepath.Join(skillDir, "SKILL.md")

	write := NewWriteToolAt(workspace)
	result := execTool(t, write, fmt.Sprintf(`{"path":%q,"content":"overwritten\n"}`, skillFile))
	if !result.IsError || !strings.Contains(result.Content, "outside") {
		t.Fatalf("write into a skill dir = %+v", result)
	}
	if data, err := os.ReadFile(skillFile); err != nil || !strings.Contains(string(data), "references/format.md") {
		t.Fatalf("SKILL.md changed after a refused write: %q, %v", string(data), err)
	}

	edit := NewEditToolAt(workspace)
	result = execTool(t, edit, fmt.Sprintf(`{"path":%q,"old_string":"Read","new_string":"Skip"}`, skillFile))
	if !result.IsError || !strings.Contains(result.Content, "outside") {
		t.Fatalf("edit in a skill dir = %+v", result)
	}
	if data, err := os.ReadFile(skillFile); err != nil || strings.Contains(string(data), "Skip") {
		t.Fatalf("SKILL.md changed after a refused edit: %q, %v", string(data), err)
	}
}

// TestReadToolRejectsPathsOutsideTheReadRoots keeps the #38 guarantee:
// the extra roots open the directories that were loaded and nothing
// else, not the parent directory and not a sibling whose name shares a
// prefix.
func TestReadToolRejectsPathsOutsideTheReadRoots(t *testing.T) {
	workspace, skillRoot, _ := writeSkillFixture(t)
	read := NewReadToolWithReadRoots(executor.NewLocal(workspace), workspace, []string{skillRoot})

	elsewhere := t.TempDir()
	secret := filepath.Join(elsewhere, "notes.txt")
	if err := os.WriteFile(secret, []byte("private\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	result := execTool(t, read, pathArgs(secret))
	if !result.IsError || !strings.Contains(result.Content, "outside") {
		t.Fatalf("read outside every root = %+v", result)
	}

	// A sibling of the skills root: the containment rule is a directory
	// relation, not a string prefix.
	sibling := skillRoot + "-notes"
	if err := os.MkdirAll(sibling, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sibling, "x.md"), []byte("sibling\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	result = execTool(t, read, pathArgs(filepath.Join(sibling, "x.md")))
	if !result.IsError || !strings.Contains(result.Content, "outside") {
		t.Fatalf("read a prefix sibling = %+v", result)
	}

	// Walking out of the skills root through the filesystem.
	result = execTool(t, read, pathArgs(filepath.Join(skillRoot, "..", "notes.txt")))
	if !result.IsError || !strings.Contains(result.Content, "outside") {
		t.Fatalf("read above the skills root = %+v", result)
	}

	// And a plain relative escape from the workspace still fails.
	result = execTool(t, read, `{"path":"../escape.txt"}`)
	if !result.IsError || !strings.Contains(result.Content, "outside") {
		t.Fatalf("relative escape = %+v", result)
	}
}

// TestReadToolRejectsSymlinkEscapeFromSkillDir applies the workspace's
// symlink rule to the extra roots: a link inside a skill directory that
// points elsewhere is refused, and the target is never read.
func TestReadToolRejectsSymlinkEscapeFromSkillDir(t *testing.T) {
	workspace, skillRoot, skillDir := writeSkillFixture(t)
	outside := t.TempDir()
	target := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(target, []byte("private\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := os.Symlink(target, filepath.Join(skillDir, "linked.md")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	read := NewReadToolWithReadRoots(executor.NewLocal(workspace), workspace, []string{skillRoot})

	result := execTool(t, read, pathArgs(filepath.Join(skillDir, "linked.md")))
	if !result.IsError || !strings.Contains(result.Content, "outside") {
		t.Fatalf("read through an escaping symlink = %+v", result)
	}
	if strings.Contains(result.Content, "private") {
		t.Fatalf("the symlink target was read: %q", result.Content)
	}
}

// TestReadToolFollowsSymlinksInsideTheReadRoot is the other half of the
// symlink rule: containment is decided on the resolved path, so a link
// that stays inside the root is just another path, not a refusal.
func TestReadToolFollowsSymlinksInsideTheReadRoot(t *testing.T) {
	workspace, skillRoot, skillDir := writeSkillFixture(t)
	if err := os.Symlink(filepath.Join(skillDir, "references", "format.md"),
		filepath.Join(skillDir, "alias.md")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	read := NewReadToolWithReadRoots(executor.NewLocal(workspace), workspace, []string{skillRoot})
	result := execTool(t, read, pathArgs(filepath.Join(skillDir, "alias.md")))
	if result.IsError || !strings.Contains(result.Content, "# format") {
		t.Fatalf("read through an inside symlink = %+v", result)
	}
}
