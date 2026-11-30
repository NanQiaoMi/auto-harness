// Package pack implements domain packs: declarative bundles that select
// an agent profile and add skills, prompts, permission rules, plugin
// dependencies and an eval suite for one kind of work.
//
// A pack is data. Loading one only changes what the harness assembles
// for this run; plugins and MCP servers it names still go through the
// normal trust and launch paths.
package pack

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/NanQiaoMi/auto-harness/agentprofile"
	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/eval"
	"github.com/NanQiaoMi/auto-harness/perm"
	"github.com/NanQiaoMi/auto-harness/plugins"
	"github.com/NanQiaoMi/auto-harness/prompts"
	"github.com/NanQiaoMi/auto-harness/skills"
)

const (
	// SchemaVersion is the pack manifest version this build accepts.
	SchemaVersion = 1
	// ManifestFile is the descriptor every pack carries.
	ManifestFile = "pack.json"
	// ProfilesDir holds the pack's agent profiles.
	ProfilesDir = "profiles"
	// SkillsDirName holds the pack's skills.
	SkillsDirName = "skills"
	// PromptsDirName holds the pack's prompt templates.
	PromptsDirName = "prompts"
	// EvalsDirName holds the pack's eval suite.
	EvalsDirName = "evals"
)

var (
	nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	itemRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]*$`)
	envRE  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// Requires declares the environment a pack needs. A missing binary is
// usually fatal to the pack's tasks; a missing environment variable is
// reported separately because it may only gate one optional tool.
type Requires struct {
	Binaries []string `json:"binaries,omitempty"`
	Env      []string `json:"env,omitempty"`
}

// Manifest is the on-disk pack descriptor.
type Manifest struct {
	SchemaVersion int      `json:"schema_version"`
	Name          string   `json:"name"`
	Version       string   `json:"version"`
	Domain        string   `json:"domain"`
	Description   string   `json:"description,omitempty"`
	Profiles      []string `json:"profiles"`
	Plugins       []string `json:"plugins,omitempty"`
	MCPServers    []string `json:"mcp_servers,omitempty"`
	Skills        []string `json:"skills,omitempty"`
	Prompts       []string `json:"prompts,omitempty"`
	Permissions   string   `json:"permissions,omitempty"`
	Evals         string   `json:"evals,omitempty"`
	Requires      Requires `json:"requires,omitempty"`
}

// Pack is a validated pack directory.
type Pack struct {
	Dir      string
	Manifest Manifest
}

// Load reads and validates the pack in dir.
func Load(dir string) (*Pack, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("pack: %s: %w", dir, err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, fmt.Errorf("pack: %s: %w", abs, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("pack: %s is not a directory", abs)
	}
	data, err := os.ReadFile(filepath.Join(abs, ManifestFile))
	if err != nil {
		return nil, fmt.Errorf("pack: %s: %w", abs, err)
	}
	manifest, err := Parse(data, abs)
	if err != nil {
		return nil, fmt.Errorf("pack: %s: %w", abs, err)
	}
	return &Pack{Dir: abs, Manifest: manifest}, nil
}

// Parse decodes and validates one manifest. Relative paths are resolved
// against dir, which is normally the pack directory.
func Parse(data []byte, dir string) (Manifest, error) {
	var m Manifest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return Manifest{}, err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return Manifest{}, fmt.Errorf("the file contains more than one JSON value")
		}
		return Manifest{}, err
	}
	base, err := filepath.Abs(dir)
	if err != nil {
		return Manifest{}, err
	}
	if err := Validate(&m, base); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

// Validate checks the manifest and every file it names.
func Validate(m *Manifest, dir string) error {
	if m == nil {
		return fmt.Errorf("pack manifest is nil")
	}
	if m.SchemaVersion != SchemaVersion {
		return fmt.Errorf("unsupported schema_version %d (want %d)", m.SchemaVersion, SchemaVersion)
	}
	if !nameRE.MatchString(m.Name) {
		return fmt.Errorf("name %q must match %s", m.Name, nameRE)
	}
	if !nameRE.MatchString(m.Domain) {
		return fmt.Errorf("domain %q must match %s", m.Domain, nameRE)
	}
	if _, err := plugins.ParseVersion(m.Version); err != nil {
		return fmt.Errorf("version: %w", err)
	}
	if len(m.Profiles) == 0 {
		return fmt.Errorf("profiles must name at least one profile")
	}
	if err := validateNames("profiles", m.Profiles, nameRE); err != nil {
		return err
	}
	for _, field := range []struct {
		name   string
		values []string
	}{
		{"plugins", m.Plugins},
		{"mcp_servers", m.MCPServers},
		{"skills", m.Skills},
		{"prompts", m.Prompts},
	} {
		if err := validateNames(field.name, field.values, itemRE); err != nil {
			return err
		}
	}
	if err := validateRequires(m.Requires); err != nil {
		return err
	}

	for _, name := range m.Profiles {
		path, err := safeJoin(dir, filepath.Join(ProfilesDir, name+".json"))
		if err != nil {
			return fmt.Errorf("profile %s: %w", name, err)
		}
		profile, err := agentprofile.Load(path, agentprofile.ScopeExplicit)
		if err != nil {
			return fmt.Errorf("profile %s: %w", name, err)
		}
		if profile.Profile.Name != name {
			return fmt.Errorf("profile file %s declares name %q, want %q", path, profile.Profile.Name, name)
		}
	}

	if len(m.Skills) > 0 {
		found, err := loadSkillNames(filepath.Join(dir, SkillsDirName))
		if err != nil {
			return err
		}
		for _, name := range m.Skills {
			if !found[name] {
				return fmt.Errorf("skill %q was not found in %s", name, filepath.Join(dir, SkillsDirName))
			}
		}
	}

	if len(m.Prompts) > 0 {
		found, err := loadPromptNames(filepath.Join(dir, PromptsDirName))
		if err != nil {
			return err
		}
		for _, name := range m.Prompts {
			if !found[name] {
				return fmt.Errorf("prompt %q was not found in %s", name, filepath.Join(dir, PromptsDirName))
			}
		}
	}

	if m.Permissions != "" {
		path, err := safeJoin(dir, m.Permissions)
		if err != nil {
			return fmt.Errorf("permissions: %w", err)
		}
		if _, err := perm.LoadFile(path); err != nil {
			return fmt.Errorf("permissions: %w", err)
		}
	}

	if m.Evals != "" {
		path, err := safeJoin(dir, m.Evals)
		if err != nil {
			return fmt.Errorf("evals: %w", err)
		}
		tasks, err := eval.Discover(path)
		if err != nil {
			return fmt.Errorf("evals: %w", err)
		}
		if len(tasks) == 0 {
			return fmt.Errorf("evals: %s holds no tasks", path)
		}
	}
	return nil
}

func validateNames(field string, values []string, re *regexp.Regexp) error {
	seen := map[string]bool{}
	for i, value := range values {
		if !re.MatchString(value) {
			return fmt.Errorf("%s[%d] %q is not a valid name", field, i, value)
		}
		if seen[value] {
			return fmt.Errorf("%s contains %q more than once", field, value)
		}
		seen[value] = true
	}
	return nil
}

func validateRequires(r Requires) error {
	if err := validateNames("requires.binaries", r.Binaries, itemRE); err != nil {
		return err
	}
	for i, name := range r.Env {
		if !envRE.MatchString(name) {
			return fmt.Errorf("requires.env[%d] %q is not a valid environment variable name", i, name)
		}
	}
	return nil
}

// safeJoin resolves rel inside root and refuses escapes, including a
// symlink that points out of the pack.
func safeJoin(root, rel string) (string, error) {
	if strings.TrimSpace(rel) == "" {
		return "", fmt.Errorf("path must not be empty")
	}
	if filepath.IsAbs(rel) {
		return "", fmt.Errorf("path %s must be relative", rel)
	}
	candidate := filepath.Join(root, filepath.Clean(rel))
	cleanRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	absCandidate, err := filepath.Abs(candidate)
	if err != nil {
		return "", err
	}
	if !within(cleanRoot, absCandidate) {
		return "", fmt.Errorf("path %s escapes the pack directory", rel)
	}
	realRoot, err := filepath.EvalSymlinks(cleanRoot)
	if err != nil {
		return "", err
	}
	realCandidate, err := filepath.EvalSymlinks(absCandidate)
	if err != nil {
		return "", err
	}
	if !within(realRoot, realCandidate) {
		return "", fmt.Errorf("path %s resolves outside the pack directory", rel)
	}
	return realCandidate, nil
}

func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func loadSkillNames(dir string) (map[string]bool, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("skills: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("skills: %s is not a directory", dir)
	}
	found, _ := skills.LoadFromDirs([]skills.Dir{{Path: dir, Mode: skills.ModeHarness}})
	names := make(map[string]bool, len(found))
	for _, skill := range found {
		names[skill.Name] = true
	}
	return names, nil
}

func loadPromptNames(dir string) (map[string]bool, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("prompts: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("prompts: %s is not a directory", dir)
	}
	found, err := prompts.LoadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("prompts: %w", err)
	}
	names := make(map[string]bool, len(found))
	for _, template := range found {
		names[template.Name] = true
	}
	return names, nil
}

// ProfilePath is the file for a named pack profile.
func (p *Pack) ProfilePath(name string) string {
	return filepath.Join(p.Dir, ProfilesDir, name+".json")
}

// SkillsDir is the pack's skills directory.
func (p *Pack) SkillsDir() string { return filepath.Join(p.Dir, SkillsDirName) }

// PromptsDir is the pack's prompt directory.
func (p *Pack) PromptsDir() string { return filepath.Join(p.Dir, PromptsDirName) }

// PermissionsPath is the pack's permission file, when declared.
func (p *Pack) PermissionsPath() (string, bool) {
	if p.Manifest.Permissions == "" {
		return "", false
	}
	return filepath.Join(p.Dir, filepath.FromSlash(p.Manifest.Permissions)), true
}

// EvalsDir is the pack's eval suite directory, when declared.
func (p *Pack) EvalsDir() (string, bool) {
	if p.Manifest.Evals == "" {
		return "", false
	}
	return filepath.Join(p.Dir, filepath.FromSlash(p.Manifest.Evals)), true
}

// DefaultProfile picks the profile used when -profile is not given: the
// one named after the pack, or the only one. An empty result means the
// caller must ask for one explicitly.
func (p *Pack) DefaultProfile() string {
	for _, name := range p.Manifest.Profiles {
		if name == p.Manifest.Name {
			return name
		}
	}
	if len(p.Manifest.Profiles) == 1 {
		return p.Manifest.Profiles[0]
	}
	return ""
}

// Requirements is the result of checking a pack against this host.
type Requirements struct {
	MissingBinaries []string
	MissingEnv      []string
}

// OK reports whether every requirement is present.
func (r Requirements) OK() bool { return len(r.MissingBinaries) == 0 && len(r.MissingEnv) == 0 }

// CheckRequires looks for the declared binaries and environment
// variables. It never fails: the caller decides whether a missing item
// is fatal or only worth a warning.
func (p *Pack) CheckRequires() Requirements {
	var out Requirements
	for _, name := range p.Manifest.Requires.Binaries {
		if _, err := exec.LookPath(name); err != nil {
			out.MissingBinaries = append(out.MissingBinaries, name)
		}
	}
	for _, name := range p.Manifest.Requires.Env {
		if strings.TrimSpace(os.Getenv(name)) == "" {
			out.MissingEnv = append(out.MissingEnv, name)
		}
	}
	return out
}

// Profile loads one named profile from the pack.
func (p *Pack) Profile(name string) (*agentprofile.Resolved, error) {
	for _, candidate := range p.Manifest.Profiles {
		if candidate == name {
			return agentprofile.Load(p.ProfilePath(name), agentprofile.ScopeExplicit)
		}
	}
	return nil, fmt.Errorf("pack %s has no profile %q (available: %s)",
		p.Manifest.Name, name, strings.Join(p.Manifest.Profiles, ", "))
}

// Name returns the pack's name.
func (p *Pack) Name() string { return p.Manifest.Name }

// Version returns the pack's version.
func (p *Pack) Version() string { return p.Manifest.Version }

// Summary is one line for listings.
func (p *Pack) Summary() string {
	description := p.Manifest.Description
	if description == "" {
		description = p.Manifest.Domain
	}
	return fmt.Sprintf("%s %s  %s", p.Manifest.Name, p.Manifest.Version, description)
}

// DefaultDir is the user's installed-pack directory.
func DefaultDir() string {
	return filepath.Join(config.Dir(), "packs")
}

// SortPacks sorts packs by name.
func SortPacks(packs []*Pack) {
	sort.Slice(packs, func(i, j int) bool {
		return packs[i].Manifest.Name < packs[j].Manifest.Name
	})
}
