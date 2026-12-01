package plugins

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// SBOM is a software bill of materials for the managed plugins.
//
// It exists because "which plugins, at which versions, signed by whom" is a
// question a review has to answer months later, and the lockfile answers it in
// the shape the installer needs rather than the shape a person or a scanner
// needs. The format is the lockfile's facts, flattened and sorted, with the
// signatures and dependency edges spelled out.
type SBOM struct {
	SchemaVersion int    `json:"schema_version"`
	Format        string `json:"format"`
	GeneratedAt   string `json:"generated_at"`
	Root          string `json:"root"`
	// Components are the installed plugins, sorted by name.
	Components []SBOMComponent `json:"components"`
	// Skipped counts lock entries whose plugin directory is gone.
	Skipped int `json:"skipped,omitempty"`
}

// SBOMComponent is one plugin release.
type SBOMComponent struct {
	Type           string            `json:"type"`
	Name           string            `json:"name"`
	Version        string            `json:"version"`
	TreeDigest     string            `json:"tree_digest,omitempty"`
	ArtifactSHA256 string            `json:"artifact_sha256,omitempty"`
	Source         string            `json:"source,omitempty"`
	Publisher      string            `json:"publisher,omitempty"`
	SignerKeyID    string            `json:"signer_key_id,omitempty"`
	Dependencies   map[string]string `json:"dependencies,omitempty"`
	// Installed reports whether the plugin directory is present.
	Installed bool `json:"installed"`
}

// BuildSBOM reads a plugin root's lockfile.
func BuildSBOM(root string, now time.Time) (SBOM, error) {
	sbom := SBOM{
		SchemaVersion: 1,
		Format:        "harness-plugins/1",
		GeneratedAt:   now.UTC().Format(time.RFC3339),
		Root:          root,
	}
	lock, err := ReadLock(root)
	if err != nil {
		return SBOM{}, err
	}
	if lock == nil {
		return sbom, nil
	}
	names := make([]string, 0, len(lock.Plugins))
	for name := range lock.Plugins {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		entry := lock.Plugins[name]
		component := SBOMComponent{
			Type:           "harness-plugin",
			Name:           name,
			Version:        entry.Version,
			TreeDigest:     entry.Digest,
			ArtifactSHA256: entry.ArtifactSHA256,
			Source:         entry.Source,
			Publisher:      entry.Publisher,
			SignerKeyID:    entry.SignerKeyID,
			Dependencies:   entry.Dependencies,
		}
		if _, statErr := os.Stat(pluginDir(root, name)); statErr == nil {
			component.Installed = true
		} else {
			sbom.Skipped++
		}
		sbom.Components = append(sbom.Components, component)
	}
	return sbom, nil
}

// WriteSBOM writes the document as indented JSON.
func WriteSBOM(path string, sbom SBOM) error {
	data, err := json.MarshalIndent(sbom, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("plugins: %w", err)
	}
	return nil
}

// pluginDir is where one managed plugin's tree lives.
func pluginDir(root, name string) string {
	return filepath.Join(root, name)
}
