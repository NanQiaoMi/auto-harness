package skilldraft

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeHome points the home directory at a temporary directory and returns it.
//
// The guard reads the home directory the way the harness does, so a test that
// only passed HomeDir would not prove the real install directory is refused.
// os.UserHomeDir reads USERPROFILE on Windows, not HOME, so both are set.
func fakeHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

func TestTargetGuardRefusesNamedInstallDirectories(t *testing.T) {
	home := fakeHome(t)
	repo := t.TempDir()
	// A pack looks like a pack: its skills directory has a pack.json beside it.
	writeFile(t, filepath.Join(repo, "packs", "coding", "pack.json"), `{"name":"coding"}`)

	guard := TargetGuard{RepoRoot: repo}
	refused := []struct {
		target string
		want   string
	}{
		{filepath.Join(home, ".harness", "skills", "fix-parse", "SKILL.md"), "skill install directory"},
		{filepath.Join(home, ".agents", "skills", "fix-parse", "SKILL.md"), "skill install directory"},
		// Case is not a way around it: the loader on a case-insensitive file
		// system would read the same file.
		{filepath.Join(home, ".harness", "Skills", "fix-parse", "SKILL.md"), "skill install directory"},
		{filepath.Join(repo, "skills", "fix-parse", "SKILL.md"), "skill directory"},
		{filepath.Join(repo, ".agents", "skills", "fix-parse", "SKILL.md"), "skill directory"},
		{filepath.Join(repo, "packs", "coding", "skills", "fix-parse", "SKILL.md"), "pack's skill directory"},
	}
	for _, test := range refused {
		err := guard.CheckTarget(test.target)
		if err == nil {
			t.Fatalf("%s was accepted", test.target)
		}
		if !strings.Contains(err.Error(), test.want) {
			t.Fatalf("%s: err = %v, want %q", test.target, err, test.want)
		}
	}

	allowed := []string{
		filepath.Join(repo, "docs", "skill-drafts", "fix-parse", "SKILL.md"),
		filepath.Join(t.TempDir(), "drafts", "fix-parse", "SKILL.md"),
	}
	for _, target := range allowed {
		if err := guard.CheckTarget(target); err != nil {
			t.Fatalf("%s was refused: %v", target, err)
		}
	}
}

func TestTargetGuardFollowsSymlinks(t *testing.T) {
	home := fakeHome(t)
	skills := filepath.Join(home, ".harness", "skills")
	writeFile(t, filepath.Join(skills, "existing", "SKILL.md"), "---\nname: existing\n---\n")

	// A drafts root that is a symlink into the install directory: the path
	// string looks innocent, the file it lands in does not.
	linked := filepath.Join(t.TempDir(), "linked-drafts")
	if err := os.Symlink(skills, linked); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	guard := TargetGuard{RepoRoot: t.TempDir()}
	err := guard.CheckTarget(filepath.Join(linked, "fix-parse", "SKILL.md"))
	if err == nil || !strings.Contains(err.Error(), "skill install directory") {
		t.Fatalf("err = %v", err)
	}
}

func TestFromReportRefusesRepositorySkillRoots(t *testing.T) {
	home := fakeHome(t)
	_ = home
	repo := t.TempDir()
	writeFile(t, filepath.Join(repo, "packs", "coding", "pack.json"), `{"name":"coding"}`)
	report := matrixFixture(
		[]map[string]any{failedTask("fix-parse", "Fix JSON parse error", "coding", "eval-fix-parse-1")},
		nil,
	)
	reportPath := filepath.Join(repo, "eval.json")
	writeFile(t, reportPath, report)
	writeFile(t, filepath.Join(repo, "traces", "eval-fix-parse-1.jsonl"), failingTrace)

	for _, outDir := range []string{
		filepath.Join(repo, "skills"),
		filepath.Join(repo, ".agents", "skills"),
		filepath.Join(repo, "packs", "coding", "skills"),
	} {
		result, err := FromReport(ReportOptions{
			ReportPath: reportPath,
			OutDir:     outDir,
			RepoRoot:   repo,
			Now:        fixedNow,
		})
		if err == nil {
			t.Fatalf("%s was accepted as a drafts root", outDir)
		}
		if len(result.Drafts) != 0 {
			t.Fatalf("%s: drafts = %v", outDir, result.Drafts)
		}
		if entries, readErr := os.ReadDir(outDir); readErr == nil && len(entries) > 0 {
			t.Fatalf("%s was written: %v", outDir, entries)
		}
	}
}
