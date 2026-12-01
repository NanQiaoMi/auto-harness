// Package toolsmith installs declarative tools after proving they work.
//
// A manifest is cheap to write and therefore easy to get wrong: a command
// that does not exist, an argument that never reaches the program, an
// output parse that hides the failure. So installing is not "copy the file":
// it is self-test, atomic swap, and rollback. The rule the model is held to
// is simple — a tool that has not run its own cases does not get installed.
package toolsmith

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/NanQiaoMi/auto-harness/executor"
	"github.com/NanQiaoMi/auto-harness/toolspec"
)

// ErrNoCases is returned when a manifest tries to install without proof.
var ErrNoCases = errors.New("toolsmith: a tool needs at least one case before it can be installed")

// Entry describes one installed tool.
type Entry struct {
	Name        string
	Path        string
	Description string
	ReadOnly    bool
	Cases       int
	InstalledAt time.Time
}

// InstallResult reports what happened.
type InstallResult struct {
	Name      string
	Path      string
	Replaced  bool
	BackupDir string
	Cases     []toolspec.CaseResult
}

// Manager owns one install root.
type Manager struct {
	// Dir is the install root, normally ~/.harness/tools. Each tool gets
	// its own subdirectory there.
	Dir string
	// Candidates is where drafts live before they are installed. It keeps
	// the install root free of half-finished files that a run would load.
	Candidates string
	// Runner executes the self-tests.
	Runner executor.ArgvRunner
	// Now is injectable for tests.
	Now func() time.Time
}

// NewManager builds a manager over one install root.
func NewManager(dir, candidates string, runner executor.ArgvRunner) *Manager {
	if candidates == "" {
		candidates = filepath.Join(filepath.Dir(dir), "tool-candidates")
	}
	return &Manager{Dir: dir, Candidates: candidates, Runner: runner, Now: time.Now}
}

// CandidatePath is where a draft with this name lives.
func (m *Manager) CandidatePath(name string) string {
	return filepath.Join(m.Candidates, name, toolspec.ManifestFile)
}

// WriteDraft writes (or replaces) a draft manifest, creating its directory.
//
// The draft is validated before it is written: a manifest that cannot even
// parse would only produce a confusing error later, from a different
// command.
func (m *Manager) WriteDraft(spec toolspec.Spec) (string, error) {
	if err := spec.Validate(); err != nil {
		return "", err
	}
	data, err := marshalManifest(spec)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(m.Candidates, spec.Name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, toolspec.ManifestFile)
	if err := writeAtomic(path, data, 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// SelfTest runs a manifest's cases.
func (m *Manager) SelfTest(ctx context.Context, spec toolspec.Spec) []toolspec.CaseResult {
	if len(spec.Cases) == 0 {
		return nil
	}
	return spec.RunCases(ctx, m.Runner)
}

// Install proves the manifest works, then swaps it into place atomically.
//
// The old version stays as a backup until the new one has been read back and
// validated; a failed install leaves the previous tool exactly as it was.
func (m *Manager) Install(ctx context.Context, spec toolspec.Spec) (InstallResult, error) {
	if err := spec.Validate(); err != nil {
		return InstallResult{}, err
	}
	if len(spec.Cases) == 0 {
		return InstallResult{}, ErrNoCases
	}
	results := spec.RunCases(ctx, m.Runner)
	failed := 0
	for _, result := range results {
		if !result.Passed {
			failed++
		}
	}
	if failed > 0 {
		return InstallResult{Name: spec.Name, Cases: results},
			fmt.Errorf("toolsmith: %s: %d of %d cases failed; nothing was installed", spec.Name, failed, len(results))
	}

	data, err := marshalManifest(spec)
	if err != nil {
		return InstallResult{Name: spec.Name, Cases: results}, err
	}
	if err := os.MkdirAll(m.Dir, 0o755); err != nil {
		return InstallResult{Name: spec.Name, Cases: results}, err
	}
	target := filepath.Join(m.Dir, spec.Name)
	stamp := m.Now().UTC().Format("20060102T150405")
	stage := filepath.Join(m.Dir, ".stage-"+spec.Name+"-"+stamp)
	if err := os.MkdirAll(stage, 0o755); err != nil {
		return InstallResult{Name: spec.Name, Cases: results}, err
	}
	defer os.RemoveAll(stage)
	if err := writeAtomic(filepath.Join(stage, toolspec.ManifestFile), data, 0o644); err != nil {
		return InstallResult{Name: spec.Name, Cases: results}, err
	}
	// Read the staged copy back: a manifest that does not survive a round
	// trip must not become the installed one.
	if _, err := toolspec.Load(stage); err != nil {
		return InstallResult{Name: spec.Name, Cases: results}, fmt.Errorf("toolsmith: staged manifest does not reload: %w", err)
	}

	result := InstallResult{Name: spec.Name, Path: target, Cases: results}
	backup := ""
	if _, err := os.Stat(target); err == nil {
		backup = filepath.Join(m.Dir, ".backup-"+spec.Name+"-"+stamp)
		if err := os.Rename(target, backup); err != nil {
			return result, err
		}
		result.Replaced = true
		result.BackupDir = backup
	}
	if err := os.Rename(stage, target); err != nil {
		if backup != "" {
			_ = os.Rename(backup, target)
		}
		return result, err
	}
	if backup != "" {
		// The swap worked; the backup has served its purpose. Keeping it
		// would leak a tool's files into the directory the harness scans.
		_ = os.RemoveAll(backup)
		result.BackupDir = ""
	}
	return result, nil
}

// InstallFile loads a manifest and installs it.
func (m *Manager) InstallFile(ctx context.Context, path string) (InstallResult, toolspec.Spec, error) {
	spec, err := toolspec.Load(path)
	if err != nil {
		return InstallResult{}, spec, err
	}
	result, err := m.Install(ctx, spec)
	return result, spec, err
}

// List returns the installed tools, sorted by name.
func (m *Manager) List() ([]Entry, error) {
	entries, err := os.ReadDir(m.Dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]Entry, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		spec, err := toolspec.Load(filepath.Join(m.Dir, entry.Name()))
		if err != nil {
			// A broken install is visible as an entry with no manifest
			// detail rather than making the whole listing fail.
			out = append(out, Entry{Name: entry.Name(), Path: filepath.Join(m.Dir, entry.Name()),
				Description: "broken: " + err.Error()})
			continue
		}
		info, _ := os.Stat(filepath.Join(m.Dir, entry.Name(), toolspec.ManifestFile))
		installed := m.Now()
		if info != nil {
			installed = info.ModTime()
		}
		out = append(out, Entry{
			Name:        spec.Name,
			Path:        filepath.Join(m.Dir, entry.Name()),
			Description: spec.Description,
			ReadOnly:    spec.ReadOnly,
			Cases:       len(spec.Cases),
			InstalledAt: installed,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Uninstall removes one installed tool.
func (m *Manager) Uninstall(name string) error {
	if strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return fmt.Errorf("toolsmith: invalid tool name %q", name)
	}
	target := filepath.Join(m.Dir, name)
	if _, err := os.Stat(target); err != nil {
		return fmt.Errorf("toolsmith: %s is not installed", name)
	}
	return os.RemoveAll(target)
}

// marshalManifest renders a spec as indented JSON.
func marshalManifest(spec toolspec.Spec) ([]byte, error) {
	// The Source field is json:"-", so a round trip does not leak the path
	// the draft came from into the installed file.
	type alias toolspec.Spec
	return jsonMarshalIndent(alias(spec))
}

// jsonMarshalIndent renders a value as indented JSON.
func jsonMarshalIndent(value any) ([]byte, error) {
	return json.MarshalIndent(value, "", "  ")
}

// writeAtomic writes a file through a temporary sibling and a rename.
func writeAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	temp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer os.Remove(name)
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Chmod(mode); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
