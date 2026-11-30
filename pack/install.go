package pack

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/NanQiaoMi/auto-harness/plugins"
)

const (
	// LockSchemaVersion is the installed-pack lockfile version.
	LockSchemaVersion = 1
	// LockFileName is the lockfile inside the installed-pack directory.
	LockFileName = "packs.lock.json"
	// maxPackTreeBytes bounds one installed pack tree.
	maxPackTreeBytes = 64 << 20
)

// LockFile records every installed pack and its immutable tree digest.
type LockFile struct {
	SchemaVersion int                   `json:"schema_version"`
	Packs         map[string]LockedPack `json:"packs"`
}

// LockedPack is one installed release.
type LockedPack struct {
	Version        string `json:"version"`
	Digest         string `json:"digest"`
	ArtifactSHA256 string `json:"artifact_sha256,omitempty"`
	Source         string `json:"source"`
	Publisher      string `json:"publisher,omitempty"`
	SignerKeyID    string `json:"signer_key_id,omitempty"`
}

// Record is returned after a successful install.
type Record struct {
	Name    string
	Version string
	Digest  string
}

// Installed is one lock entry with its on-disk health.
type Installed struct {
	Name        string
	Version     string
	Digest      string
	Source      string
	Publisher   string
	SignerKeyID string
	Healthy     bool
	Problem     string
}

// Issue describes one lock/tree mismatch.
type Issue struct {
	Pack    string
	Problem string
}

func (i Issue) String() string {
	if i.Pack == "" {
		return i.Problem
	}
	return fmt.Sprintf("%s: %s", i.Pack, i.Problem)
}

// ReadLock loads the installed-pack lockfile. A missing file is an
// empty lock, not an error.
func ReadLock(root string) (*LockFile, error) {
	data, err := os.ReadFile(filepath.Join(root, LockFileName))
	if err != nil {
		if os.IsNotExist(err) {
			return &LockFile{SchemaVersion: LockSchemaVersion, Packs: map[string]LockedPack{}}, nil
		}
		return nil, fmt.Errorf("pack install: read lock: %w", err)
	}
	var lock LockFile
	if err := json.Unmarshal(data, &lock); err != nil {
		return nil, fmt.Errorf("pack install: %s: %w", LockFileName, err)
	}
	if lock.SchemaVersion != LockSchemaVersion {
		return nil, fmt.Errorf("pack install: unsupported lock schema %d (want %d)", lock.SchemaVersion, LockSchemaVersion)
	}
	if lock.Packs == nil {
		lock.Packs = map[string]LockedPack{}
	}
	return &lock, nil
}

// WriteLock atomically replaces the installed-pack lockfile.
func WriteLock(root string, lock *LockFile) error {
	if lock == nil {
		return fmt.Errorf("pack install: lock is nil")
	}
	lock.SchemaVersion = LockSchemaVersion
	if lock.Packs == nil {
		lock.Packs = map[string]LockedPack{}
	}
	data, err := json.MarshalIndent(lock, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(root, ".packs-lock-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, filepath.Join(root, LockFileName))
}

// InstallLocal copies and validates a pack directory under root.
func InstallLocal(root, source string) (Record, error) {
	p, err := Load(source)
	if err != nil {
		return Record{}, err
	}
	sourcePath, err := filepath.Abs(p.Dir)
	if err != nil {
		return Record{}, err
	}
	return installTree(root, p.Dir, p.Manifest.Name, p.Manifest.Version, sourcePath, "", "", "")
}

// InstallRemote resolves a pack from a signed registry, verifies the
// archive's manifest, and installs it under root. Packs are single
// artifacts: an index entry that declares dependencies is rejected
// rather than partially installed.
func InstallRemote(root string, catalog *plugins.Catalog, name, constraint string) (Record, error) {
	if catalog == nil {
		return Record{}, fmt.Errorf("pack install: catalog is nil")
	}
	resolved, err := catalog.Resolve(name, constraint)
	if err != nil {
		return Record{}, err
	}
	if len(resolved) != 1 || resolved[0].Name != name {
		return Record{}, fmt.Errorf("pack install: %s resolves to %d artifacts; packs cannot declare dependencies", name, len(resolved))
	}
	item := resolved[0]
	data, err := catalog.FetchArtifact(item.Artifact)
	if err != nil {
		return Record{}, fmt.Errorf("pack %s %s: %w", name, item.Version, err)
	}
	root, err = prepareRoot(root)
	if err != nil {
		return Record{}, err
	}
	stage, err := os.MkdirTemp(root, ".stage-download-")
	if err != nil {
		return Record{}, err
	}
	defer os.RemoveAll(stage)
	raw := filepath.Join(stage, "raw")
	if err := plugins.ExtractArchive(data, raw); err != nil {
		return Record{}, fmt.Errorf("pack %s %s: %w", name, item.Version, err)
	}
	packRoot, err := findPackRoot(raw)
	if err != nil {
		return Record{}, fmt.Errorf("pack %s %s: %w", name, item.Version, err)
	}
	staged, err := Load(packRoot)
	if err != nil {
		return Record{}, fmt.Errorf("pack %s %s: %w", name, item.Version, err)
	}
	if staged.Manifest.Name != item.Name || staged.Manifest.Version != item.Version {
		return Record{}, fmt.Errorf("pack %s: archive manifest is %s %s, want %s %s",
			name, staged.Manifest.Name, staged.Manifest.Version, item.Name, item.Version)
	}
	return installTree(root, staged.Dir, item.Name, item.Version,
		catalog.Source, catalog.Publisher, catalog.SignerKeyID, item.Artifact.SHA256)
}

// installTree stages a validated tree, swaps it into place, and records
// it in the lockfile. A failure at any step leaves the previous version
// installed.
func installTree(root, sourceDir, name, version, source, publisher, keyID, artifactSHA string) (Record, error) {
	root, err := prepareRoot(root)
	if err != nil {
		return Record{}, err
	}
	lock, err := ReadLock(root)
	if err != nil {
		return Record{}, err
	}
	stage, err := os.MkdirTemp(root, ".stage-pack-")
	if err != nil {
		return Record{}, err
	}
	defer os.RemoveAll(stage)

	staged := filepath.Join(stage, name)
	if err := copyTree(sourceDir, staged); err != nil {
		return Record{}, err
	}
	if _, err := Load(staged); err != nil {
		return Record{}, err
	}
	digest, err := plugins.TreeDigest(staged)
	if err != nil {
		return Record{}, err
	}

	target := filepath.Join(root, name)
	if err := ensureInside(root, target); err != nil {
		return Record{}, err
	}
	backup := filepath.Join(stage, ".backup")
	hadOld := false
	if info, err := os.Lstat(target); err == nil {
		if !info.IsDir() {
			return Record{}, fmt.Errorf("pack install: %s exists and is not a directory", target)
		}
		if err := os.Rename(target, backup); err != nil {
			return Record{}, err
		}
		hadOld = true
	} else if !os.IsNotExist(err) {
		return Record{}, err
	}
	if err := os.Rename(staged, target); err != nil {
		if hadOld {
			_ = os.Rename(backup, target)
		}
		return Record{}, err
	}

	next := &LockFile{SchemaVersion: LockSchemaVersion, Packs: map[string]LockedPack{}}
	for key, value := range lock.Packs {
		next.Packs[key] = value
	}
	next.Packs[name] = LockedPack{
		Version:        version,
		Digest:         digest,
		ArtifactSHA256: artifactSHA,
		Source:         source,
		Publisher:      publisher,
		SignerKeyID:    keyID,
	}
	if err := WriteLock(root, next); err != nil {
		_ = os.RemoveAll(target)
		if hadOld {
			_ = os.Rename(backup, target)
		}
		return Record{}, err
	}
	return Record{Name: name, Version: version, Digest: digest}, nil
}

func prepareRoot(root string) (string, error) {
	if strings.TrimSpace(root) == "" {
		return DefaultDir(), nil
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return "", err
	}
	return abs, nil
}

func ensureInside(root, path string) error {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("pack install: %s is outside %s", path, root)
	}
	return nil
}

func findPackRoot(extracted string) (string, error) {
	if fileExists(filepath.Join(extracted, ManifestFile)) {
		return extracted, nil
	}
	entries, err := os.ReadDir(extracted)
	if err != nil {
		return "", err
	}
	if len(entries) == 1 && entries[0].IsDir() {
		candidate := filepath.Join(extracted, entries[0].Name())
		if fileExists(filepath.Join(candidate, ManifestFile)) {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("pack archive must contain %s at its root or inside one top-level directory", ManifestFile)
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// copyTree copies regular files and directories, preserving permission
// bits. Symlinks are refused: an installed pack must not point at
// anything outside itself.
func copyTree(src, dst string) error {
	var total int64
	return filepath.WalkDir(src, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("pack contains a symlink: %s", path)
		}
		relative, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, relative)
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return os.MkdirAll(target, info.Mode().Perm()|0o700)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("pack contains a special file: %s", relative)
		}
		total += info.Size()
		if total > maxPackTreeBytes {
			return fmt.Errorf("pack tree exceeds %d bytes", maxPackTreeBytes)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		mode := info.Mode().Perm()
		if mode == 0 {
			mode = 0o644
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	})
}

// List returns the installed packs and whether each one still matches
// its lock entry.
func List(root string) ([]Installed, error) {
	installed, _, err := Inspect(root)
	return installed, err
}

// Verify reports lock and tree problems, including directories that a
// stack of manual edits left behind.
func Verify(root string) ([]Issue, error) {
	_, issues, err := Inspect(root)
	return issues, err
}

// Inspect reads the lock, checks each installed tree, and reports both
// its entries and the problems found.
func Inspect(root string) ([]Installed, []Issue, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, nil, err
	}
	lock, err := ReadLock(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	names := make([]string, 0, len(lock.Packs))
	for name := range lock.Packs {
		names = append(names, name)
	}
	sort.Strings(names)
	var installed []Installed
	var issues []Issue
	for _, name := range names {
		entry := lock.Packs[name]
		item := Installed{
			Name:        name,
			Version:     entry.Version,
			Digest:      entry.Digest,
			Source:      entry.Source,
			Publisher:   entry.Publisher,
			SignerKeyID: entry.SignerKeyID,
			Healthy:     true,
		}
		target := filepath.Join(root, name)
		info, statErr := os.Lstat(target)
		switch {
		case statErr != nil:
			item.Healthy = false
			item.Problem = fmt.Sprintf("directory is missing: %v", statErr)
		case !info.IsDir():
			item.Healthy = false
			item.Problem = "path is not a directory"
		default:
			p, loadErr := Load(target)
			if loadErr != nil {
				item.Healthy = false
				item.Problem = loadErr.Error()
				break
			}
			if p.Manifest.Name != name {
				item.Healthy = false
				item.Problem = fmt.Sprintf("manifest name is %q, lockfile has %s", p.Manifest.Name, name)
				break
			}
			if p.Manifest.Version != entry.Version {
				item.Healthy = false
				item.Problem = fmt.Sprintf("manifest version is %q, lockfile has %s", p.Manifest.Version, entry.Version)
				break
			}
			digest, digestErr := plugins.TreeDigest(target)
			if digestErr != nil {
				item.Healthy = false
				item.Problem = digestErr.Error()
				break
			}
			if digest != entry.Digest {
				item.Healthy = false
				item.Problem = fmt.Sprintf("tree digest is %s, lockfile has %s", digest, entry.Digest)
			}
		}
		if !item.Healthy {
			issues = append(issues, Issue{Pack: name, Problem: item.Problem})
		}
		installed = append(installed, item)
	}

	entries, readErr := os.ReadDir(root)
	if readErr != nil && !os.IsNotExist(readErr) {
		return nil, nil, readErr
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") || entry.Name() == LockFileName {
			continue
		}
		if !entry.IsDir() {
			continue
		}
		if _, ok := lock.Packs[entry.Name()]; ok {
			continue
		}
		issues = append(issues, Issue{Pack: entry.Name(), Problem: "directory exists but is not recorded in the lockfile"})
	}
	return installed, issues, nil
}

// Remove uninstalls one managed pack.
func Remove(root, name string) error {
	root, err := prepareRoot(root)
	if err != nil {
		return err
	}
	lock, err := ReadLock(root)
	if err != nil {
		return err
	}
	if _, ok := lock.Packs[name]; !ok {
		return fmt.Errorf("pack %q is not installed", name)
	}
	target := filepath.Join(root, name)
	if err := ensureInside(root, target); err != nil {
		return err
	}
	if err := os.RemoveAll(target); err != nil {
		return err
	}
	delete(lock.Packs, name)
	return WriteLock(root, lock)
}

// LoadInstalled loads an installed pack by name.
func LoadInstalled(root, name string) (*Pack, error) {
	if !nameRE.MatchString(name) {
		return nil, fmt.Errorf("pack name %q is not valid", name)
	}
	lock, err := ReadLock(root)
	if err != nil {
		return nil, err
	}
	if _, ok := lock.Packs[name]; !ok {
		return nil, fmt.Errorf("pack %q is not installed (run \"harness pack install %s\")", name, name)
	}
	return Load(filepath.Join(root, name))
}

// Resolve loads a pack from a directory path or from the installed root.
// A selector that looks like a path is loaded directly, which is how a
// pack under development is tried before installation.
func Resolve(selector, root string) (*Pack, error) {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return nil, fmt.Errorf("pack selector is empty")
	}
	if looksLikePath(selector) {
		return Load(selector)
	}
	return LoadInstalled(root, selector)
}

func looksLikePath(selector string) bool {
	return strings.ContainsRune(selector, filepath.Separator) ||
		strings.Contains(selector, "/") ||
		strings.HasPrefix(selector, ".") ||
		strings.HasPrefix(selector, "~")
}

// MarshalLock renders a lockfile for diagnostics.
func MarshalLock(lock *LockFile) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(lock); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
