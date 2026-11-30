package runtime

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/NanQiaoMi/auto-harness/agentprofile"
	"github.com/NanQiaoMi/auto-harness/pack"
	"github.com/NanQiaoMi/auto-harness/perm"
)

// packSetup is the selected pack and the pieces the runtime layers on
// top of the profile.
type packSetup struct {
	pack  *pack.Pack
	rules []perm.Rule
}

// packSelector resolves the flag and its environment fallback.
func packSelector(flagValue string) string {
	if strings.TrimSpace(flagValue) != "" {
		return flagValue
	}
	return os.Getenv("HARNESS_PACK")
}

// loadPackSetup loads a pack by installed name or directory path and
// checks its requirements. A missing binary or environment variable is
// a warning here: doctor reports it as a failure, but a run can still
// do work that does not need it.
func loadPackSetup(selector string) (*packSetup, error) {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return nil, nil
	}
	p, err := pack.Resolve(selector, pack.DefaultDir())
	if err != nil {
		return nil, err
	}
	setup := &packSetup{pack: p}
	if path, ok := p.PermissionsPath(); ok {
		set, err := perm.LoadFile(path)
		if err != nil {
			return nil, err
		}
		setup.rules = set.Rules
	}
	missing := p.CheckRequires()
	if len(missing.MissingBinaries) > 0 {
		fmt.Fprintf(os.Stderr, "[warn] pack %s: missing binaries: %s\n",
			p.Name(), strings.Join(missing.MissingBinaries, ", "))
	}
	if len(missing.MissingEnv) > 0 {
		fmt.Fprintf(os.Stderr, "[warn] pack %s: missing environment: %s\n",
			p.Name(), strings.Join(missing.MissingEnv, ", "))
	}
	return setup, nil
}

// applyProfile layers the pack's selections and directories onto the
// resolved profile. Nil means "use discovery" and an empty list means
// "none"; the pack never turns an explicit empty selection into one.
func (p *packSetup) applyProfile(resolved *agentprofile.Resolved) {
	if p == nil || p.pack == nil || resolved == nil {
		return
	}
	manifest := p.pack.Manifest
	profile := &resolved.Profile

	if len(manifest.Skills) > 0 {
		skills := mergeSelection(profile.Skills, manifest.Skills)
		if len(skills) > 0 && dirExists(p.pack.SkillsDir()) {
			profile.SkillDirs = appendUnique(profile.SkillDirs, p.pack.SkillsDir())
		}
		profile.Skills = skills
	}
	if len(manifest.Prompts) > 0 {
		prompts := mergeSelection(profile.Prompts, manifest.Prompts)
		if len(prompts) > 0 && dirExists(p.pack.PromptsDir()) {
			profile.PromptDirs = appendUnique(profile.PromptDirs, p.pack.PromptsDir())
		}
		profile.Prompts = prompts
	}
	profile.Plugins = mergeSelection(profile.Plugins, manifest.Plugins)
	profile.MCPServers = mergeSelection(profile.MCPServers, manifest.MCPServers)
}

func mergeSelection(current, extra []string) []string {
	if len(extra) == 0 {
		return current
	}
	if current == nil {
		return append([]string{}, extra...)
	}
	if len(current) == 0 {
		// An explicit empty selection means "none"; the pack must not
		// turn it back into a selection.
		return current
	}
	return appendUnique(append([]string{}, current...), extra...)
}

func appendUnique(values []string, extra ...string) []string {
	seen := make(map[string]bool, len(values)+len(extra))
	out := make([]string, 0, len(values)+len(extra))
	for _, value := range append(values, extra...) {
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// packProfile looks up a named profile inside the pack.
func (p *packSetup) profileByName(name string) (*agentprofile.Resolved, bool, error) {
	if p == nil || p.pack == nil {
		return nil, false, nil
	}
	for _, candidate := range p.pack.Manifest.Profiles {
		if candidate != name {
			continue
		}
		resolved, err := p.pack.Profile(name)
		if err != nil {
			return nil, true, err
		}
		return resolved, true, nil
	}
	return nil, false, nil
}

func profileLooksLikePath(selector string) bool {
	selector = strings.TrimSpace(selector)
	return filepath.IsAbs(selector) || strings.ContainsRune(selector, filepath.Separator) ||
		strings.Contains(selector, "/") || strings.HasPrefix(selector, ".") ||
		strings.HasPrefix(selector, "~") || strings.HasSuffix(strings.ToLower(selector), ".json")
}
