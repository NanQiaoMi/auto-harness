package runtime

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/pack"
	"github.com/NanQiaoMi/auto-harness/perm"
)

func writeRuntimePack(t *testing.T, profile string) string {
	t.Helper()
	dir := t.TempDir()
	if err := pack.Init(dir, "coding"); err != nil {
		t.Fatalf("pack.Init: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "profiles", "coding.json"), []byte(profile), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestPackActivationUsesPackProfileAndSkills(t *testing.T) {
	isolateHome(t)
	dir := writeRuntimePack(t, `{"schema_version":1,"name":"coding","tools":["read"],"mcp_servers":[]}`)
	setup, err := loadPackSetup(dir)
	if err != nil {
		t.Fatalf("loadPackSetup: %v", err)
	}
	profile, err := resolveProfile("", t.TempDir(), false, setup)
	if err != nil {
		t.Fatalf("resolveProfile: %v", err)
	}
	if profile.resolved == nil || profile.resolved.Profile.Name != "coding" {
		t.Fatalf("resolved profile = %+v", profile.resolved)
	}
	if filepath.Dir(profile.resolved.Path) != filepath.Join(dir, "profiles") {
		t.Fatalf("profile path = %s", profile.resolved.Path)
	}
	setup.applyProfile(profile.resolved)
	got := profile.resolved.Profile
	if len(got.Skills) != 1 || got.Skills[0] != "coding" {
		t.Fatalf("skills = %v", got.Skills)
	}
	if len(got.SkillDirs) != 1 || got.SkillDirs[0] != filepath.Join(dir, "skills") {
		t.Fatalf("skill dirs = %v", got.SkillDirs)
	}
	if len(got.Prompts) != 1 || got.Prompts[0] != "coding" {
		t.Fatalf("prompts = %v", got.Prompts)
	}
	if len(got.PromptDirs) != 1 || got.PromptDirs[0] != filepath.Join(dir, "prompts") {
		t.Fatalf("prompt dirs = %v", got.PromptDirs)
	}
}

func TestPackActivationRespectsExplicitEmptySelection(t *testing.T) {
	isolateHome(t)
	dir := writeRuntimePack(t,
		`{"schema_version":1,"name":"coding","tools":["read"],"skills":[],"prompts":[],"mcp_servers":[]}`)
	setup, err := loadPackSetup(dir)
	if err != nil {
		t.Fatalf("loadPackSetup: %v", err)
	}
	profile, err := resolveProfile("coding", t.TempDir(), false, setup)
	if err != nil {
		t.Fatalf("resolveProfile: %v", err)
	}
	setup.applyProfile(profile.resolved)
	got := profile.resolved.Profile
	if got.Skills == nil || len(got.Skills) != 0 {
		t.Fatalf("skills = %v, want an explicit empty selection", got.Skills)
	}
	if len(got.SkillDirs) != 0 {
		t.Fatalf("skill dirs = %v, want none", got.SkillDirs)
	}
	if len(got.Prompts) != 0 || len(got.PromptDirs) != 0 {
		t.Fatalf("prompts = %v, dirs = %v", got.Prompts, got.PromptDirs)
	}
}

func TestPackRulesSitBeforeBuiltins(t *testing.T) {
	isolateHome(t)
	workdir := t.TempDir()
	setup := loadPermissions(context.Background(), &config.Config{}, workdir, nil, false, false,
		[]perm.Rule{{
			Name:   "pack diagnostics",
			Tools:  []string{"bash"},
			Action: perm.ActionAllow,
		}}, nil)
	packIndex, builtinIndex := -1, -1
	for i, rule := range setup.set.Rules {
		if rule.Name == "pack diagnostics" {
			packIndex = i
			if !rule.Pack {
				t.Fatal("pack rule is not marked as pack state")
			}
		}
		if builtinIndex < 0 && rule.Builtin {
			builtinIndex = i
		}
	}
	if packIndex < 0 {
		t.Fatal("pack rule is missing from the set")
	}
	if builtinIndex < 0 || builtinIndex < packIndex {
		t.Fatalf("pack rule index %d, first builtin index %d", packIndex, builtinIndex)
	}
}
