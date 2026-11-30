package pack

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var invalidNameChars = regexp.MustCompile(`[^a-z0-9._-]+`)

// Init scaffolds a pack directory. The name defaults to the directory's
// base name; an explicit name must already satisfy the manifest rules.
func Init(dir, name string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if strings.TrimSpace(name) == "" {
		name = normalizeName(filepath.Base(abs))
	}
	if !nameRE.MatchString(name) {
		return fmt.Errorf("pack name %q is not valid (use lowercase letters, digits, dots, dashes and underscores)", name)
	}
	if entries, err := os.ReadDir(abs); err == nil {
		if len(entries) > 0 {
			return fmt.Errorf("%s is not empty", abs)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	for _, sub := range []string{ProfilesDir, SkillsDirName, PromptsDirName, EvalsDirName} {
		if err := os.MkdirAll(filepath.Join(abs, sub), 0o755); err != nil {
			return err
		}
	}

	manifest := Manifest{
		SchemaVersion: SchemaVersion,
		Name:          name,
		Version:       "0.1.0",
		Domain:        name,
		Description:   "Describe the kind of work this pack supports.",
		Profiles:      []string{name},
		Skills:        []string{name},
		Prompts:       []string{name},
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(abs, ManifestFile), append(data, '\n'), 0o644); err != nil {
		return err
	}

	profile := map[string]any{
		"schema_version": 1,
		"name":           name,
		"description":    "Agent environment for the " + name + " pack",
		"max_turns":      30,
	}
	profileData, err := json.MarshalIndent(profile, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(abs, ProfilesDir, name+".json"), append(profileData, '\n'), 0o644); err != nil {
		return err
	}

	prompt := fmt.Sprintf(`---
description: Start a %s task with this pack
argument-hint: "[target]"
---
Work on ${1:-the requested task} using the %s pack.

State the goal, inspect the relevant files first, make the smallest correct change,
and verify the result before reporting.
`, name, name)
	if err := os.WriteFile(filepath.Join(abs, PromptsDirName, name+".md"), []byte(prompt), 0o644); err != nil {
		return err
	}

	skill := fmt.Sprintf(`---
name: %s
description: Approach for %s work; use when the task matches this domain.
---
# %s

Describe the procedure this skill should make the model follow.

1. Inspect the inputs.
2. Make the smallest correct change.
3. Verify the result and report what remains uncertain.
`, name, name, name)
	if err := os.MkdirAll(filepath.Join(abs, SkillsDirName, name), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(abs, SkillsDirName, name, "SKILL.md"), []byte(skill), 0o644); err != nil {
		return err
	}

	readme := fmt.Sprintf(`# %s pack

A harness domain pack scaffolded by "harness pack init".

- Edit pack.json for the name, version, tools and requirements.
- Edit profiles/%s.json for the agent environment.
- Put skills under skills/ and prompt templates under prompts/.
- Add eval tasks under evals/, then run:

    harness pack validate .
    harness pack install .
    harness pack eval %s

`, name, name, name)
	return os.WriteFile(filepath.Join(abs, "README.md"), []byte(readme), 0o644)
}

func normalizeName(base string) string {
	base = strings.ToLower(strings.TrimSpace(base))
	base = strings.ReplaceAll(base, " ", "-")
	base = strings.ReplaceAll(base, "_", "-")
	base = invalidNameChars.ReplaceAllString(base, "")
	base = strings.Trim(base, ".-")
	if base == "" {
		return "pack"
	}
	return base
}
