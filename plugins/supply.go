package plugins

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// RevocationFile is where an operator's revocation list lives, inside the
// plugin root.
const RevocationFile = "revoked.json"

// Revocations is the list of releases and publisher keys that must not be
// installed.
//
// It is a local file rather than a signed remote feed: a revocation list that
// needs network access is unavailable exactly when an incident makes the
// network suspect. An operator who wants a feed can write the file from cron.
type Revocations struct {
	SchemaVersion int          `json:"schema_version"`
	Plugins       []Revocation `json:"plugins,omitempty"`
	UpdatedAt     string       `json:"updated_at,omitempty"`
}

// Revocation is one entry.
type Revocation struct {
	// Name is the plugin.
	Name string `json:"name"`
	// Versions lists the affected versions. Empty means every version,
	// which is what "this plugin is compromised" looks like.
	Versions []string `json:"versions,omitempty"`
	// PublisherKeyID revokes a signing key instead of a release: every
	// plugin signed with it is refused.
	PublisherKeyID string `json:"publisher_key_id,omitempty"`
	// Reason is shown in the error so an operator knows why.
	Reason string `json:"reason,omitempty"`
}

// RevocationPath is the list's location for a plugin root.
func RevocationPath(root string) string {
	return filepath.Join(root, RevocationFile)
}

// LoadRevocations reads a list. A missing file is an empty list, not an error:
// most installations have never revoked anything.
func LoadRevocations(path string) (*Revocations, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &Revocations{SchemaVersion: 1}, nil
		}
		return nil, fmt.Errorf("plugins: %w", err)
	}
	var list Revocations
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("plugins: %s: %w", path, err)
	}
	if list.SchemaVersion == 0 {
		list.SchemaVersion = 1
	}
	if list.SchemaVersion != 1 {
		return nil, fmt.Errorf("plugins: %s: unsupported revocation schema %d", path, list.SchemaVersion)
	}
	for index, entry := range list.Plugins {
		if strings.TrimSpace(entry.Name) == "" {
			return nil, fmt.Errorf("plugins: %s: entry %d has no name", path, index)
		}
	}
	return &list, nil
}

// Check refuses a revoked release.
//
// A version entry matches exactly, a key entry matches any version that key
// signed, and an entry with neither versions nor a key revokes the plugin
// outright.
func (r *Revocations) Check(name, version, keyID string) error {
	if r == nil {
		return nil
	}
	for _, entry := range r.Plugins {
		if entry.Name != name {
			continue
		}
		if entry.PublisherKeyID != "" {
			if keyID != "" && entry.PublisherKeyID == keyID {
				return revokedError(name, version, entry, "publisher key "+keyID)
			}
			continue
		}
		if len(entry.Versions) == 0 {
			return revokedError(name, version, entry, "all versions")
		}
		for _, revoked := range entry.Versions {
			if revoked == version {
				return revokedError(name, version, entry, "version "+version)
			}
		}
	}
	return nil
}

// revokedError builds the refusal.
func revokedError(name, version string, entry Revocation, what string) error {
	reason := entry.Reason
	if reason == "" {
		reason = "no reason given"
	}
	return fmt.Errorf("plugin %s %s is revoked (%s): %s", name, version, what, reason)
}

// CheckDowngrade refuses an install that would move a plugin backwards.
//
// A downgrade is how an attacker undoes a security fix, so it needs an explicit
// decision. A plugin that is not in the lock, or a version equal to the locked
// one, is unaffected.
func CheckDowngrade(lock *LockFile, name, version string) error {
	if lock == nil {
		return nil
	}
	locked, ok := lock.Plugins[name]
	if !ok {
		return nil
	}
	current, err := ParseVersion(locked.Version)
	if err != nil {
		return nil
	}
	next, err := ParseVersion(version)
	if err != nil {
		return fmt.Errorf("plugin %s: %w", name, err)
	}
	if next.Compare(current) < 0 {
		return fmt.Errorf("plugin %s: %s is older than the installed %s (pass -plugin-allow-downgrade to accept a downgrade)",
			name, version, locked.Version)
	}
	return nil
}

// InstallOptions refines Install.
type InstallOptions struct {
	// Revocations overrides the file-based list. Nil loads
	// <root>/revoked.json.
	Revocations *Revocations
	// AllowDowngrade permits installing an older version than the lock
	// records.
	AllowDowngrade bool
}

// InstallWith installs with supply-chain checks.
//
// The checks run before anything is downloaded: a revoked release should cost
// one file read, not a download.
func InstallWith(root string, catalog *Catalog, name, constraint string, opts InstallOptions) ([]InstalledRecord, error) {
	revocations := opts.Revocations
	if revocations == nil {
		loaded, err := LoadRevocations(RevocationPath(root))
		if err != nil {
			return nil, err
		}
		revocations = loaded
	}
	lock, err := ReadLock(root)
	if err != nil {
		return nil, err
	}
	resolved, err := catalog.Resolve(name, constraint)
	if err != nil {
		return nil, err
	}
	for _, item := range resolved {
		if err := revocations.Check(item.Name, item.Version, catalog.SignerKeyID); err != nil {
			return nil, err
		}
		if !opts.AllowDowngrade {
			if err := CheckDowngrade(lock, item.Name, item.Version); err != nil {
				return nil, err
			}
		}
	}
	return installResolved(root, catalog, resolved)
}
