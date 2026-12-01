package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Config file format versions.
//
// A file that omits "version" is a version 1 file: the format that
// existed before the key was introduced. VersionCurrent is what this
// build writes and what a migrated file carries.
//
// The numbers are a contract with other harness builds. A file whose
// version is higher than this build understands is refused instead of
// decoded on a best-effort basis: guessing at fields a build has never
// seen is how a configuration gets silently rewritten into something
// the user did not ask for.
const (
	// VersionLegacy is the format without a "version" key.
	VersionLegacy = 1
	// VersionCurrent is the current format.
	VersionCurrent = 2
)

// NewerVersionError reports a config file written by a newer harness.
type NewerVersionError struct {
	// Version is the version the file declares.
	Version int
	// Supported is the highest version this build reads.
	Supported int
}

// Error renders the refusal.
func (e *NewerVersionError) Error() string {
	return fmt.Sprintf("this config is from a newer harness: file version %d, this build reads up to %d",
		e.Version, e.Supported)
}

// DetectVersion returns the format version a config file declares.
//
// A missing key means VersionLegacy. A declared version is validated
// here, before any field is decoded: a version 0 or a negative one is
// not a format this harness ever wrote.
func DetectVersion(data []byte) (int, error) {
	var probe struct {
		Version *int `json:"version"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return 0, err
	}
	if probe.Version == nil {
		return VersionLegacy, nil
	}
	if *probe.Version < VersionLegacy {
		return 0, fmt.Errorf("version %d is not a valid config version", *probe.Version)
	}
	return *probe.Version, nil
}

// ParseVersioned decodes config bytes and returns the version the file
// declared next to the configuration migrated to the current format.
//
// The input is never modified. An older file is migrated in memory and
// stays on disk exactly as it was; MigrateFile is the only writer.
func ParseVersioned(data []byte) (Config, int, error) {
	from, err := DetectVersion(data)
	if err != nil {
		return Config{}, 0, err
	}
	if from > VersionCurrent {
		return Config{}, from, &NewerVersionError{Version: from, Supported: VersionCurrent}
	}
	raw, err := decodeObject(data)
	if err != nil {
		return Config{}, from, err
	}
	if _, err := migrateRaw(raw, from); err != nil {
		return Config{}, from, err
	}
	canonical, err := json.Marshal(raw)
	if err != nil {
		return Config{}, from, err
	}
	var fc Config
	if err := json.Unmarshal(canonical, &fc); err != nil {
		return Config{}, from, err
	}
	fc.Version = VersionCurrent
	return fc, from, nil
}

// Parse decodes config bytes and migrates them in memory to the current
// format. It is ParseVersioned without the source version, for callers
// that only need the effective configuration.
func Parse(data []byte) (Config, error) {
	fc, _, err := ParseVersioned(data)
	return fc, err
}

// decodeObject decodes the top-level JSON object of a config file.
//
// The raw map is the migration boundary: a step renames or reshapes
// keys before the typed Config sees them, so a typed field name is
// never a compatibility promise.
func decodeObject(data []byte) (map[string]json.RawMessage, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	if raw == nil {
		raw = map[string]json.RawMessage{}
	}
	return raw, nil
}

// migrationStep upgrades one version's raw keys to the next version.
type migrationStep func(raw map[string]json.RawMessage) ([]string, error)

// migrations maps a source version to the step that upgrades it.
//
// Every future format change is one entry here plus a bump of
// VersionCurrent. A missing step is an error, not a silent pass: a
// version the chain cannot reach the current format from must not be
// loaded as if it were current.
var migrations = map[int]migrationStep{
	VersionLegacy: migrateV1ToV2,
}

// migrateRaw applies every step from `from` up to VersionCurrent and
// returns a description of what changed.
func migrateRaw(raw map[string]json.RawMessage, from int) ([]string, error) {
	var changes []string
	for version := from; version < VersionCurrent; version++ {
		step, ok := migrations[version]
		if !ok {
			return nil, fmt.Errorf("no migration from version %d to %d", version, version+1)
		}
		applied, err := step(raw)
		if err != nil {
			return nil, err
		}
		changes = append(changes, applied...)
	}
	// The stamp is written after the steps: a step that fails leaves the
	// file untouched, and a migrated file always names its format.
	raw["version"] = json.RawMessage(strconv.Itoa(VersionCurrent))
	return changes, nil
}

// migrateV1ToV2 upgrades the pre-versioning format.
//
// Version 2 introduces the version key itself; every v1 field keeps its
// name and meaning, so the step changes nothing today. It is still a
// named step: a later v1-only spelling has a place to be folded into
// its v2 name, and the chain stays one entry per hop.
func migrateV1ToV2(raw map[string]json.RawMessage) ([]string, error) {
	return nil, nil
}

// LoadFile reads one config file and returns the configuration migrated
// to the current format, plus the version the file declared.
//
// The file is opened read-only. A migrated configuration lives in
// memory until the user runs `harness config migrate`.
func LoadFile(path string) (Config, int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, 0, fmt.Errorf("config: %w", err)
	}
	fc, from, err := ParseVersioned(data)
	if err != nil {
		return Config{}, 0, fmt.Errorf("config: %s: %w", path, err)
	}
	return fc, from, nil
}

// MigrationReport describes what `harness config migrate` does or did.
type MigrationReport struct {
	// Path is the config file.
	Path string
	// FromVersion is the version the file declared.
	FromVersion int
	// ToVersion is the version this build writes.
	ToVersion int
	// Backup is the backup file a write created; empty when nothing
	// was written.
	Backup string
	// UnknownKeys are top-level keys the schema does not define. They
	// are dropped silently on load; the report surfaces them so a typo
	// does not stay invisible forever.
	UnknownKeys []string
	// AlreadyCurrent reports that the file needed no migration.
	AlreadyCurrent bool
}

// InspectFile reports what a migration would do, without writing
// anything. It never creates a backup.
func InspectFile(path string) (MigrationReport, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return MigrationReport{}, fmt.Errorf("config: %w", err)
	}
	report := MigrationReport{Path: path, ToVersion: VersionCurrent}
	from, err := DetectVersion(data)
	if err != nil {
		return report, fmt.Errorf("config: %s: %w", path, err)
	}
	report.FromVersion = from
	if from > VersionCurrent {
		return report, fmt.Errorf("config: %s: %w", path,
			&NewerVersionError{Version: from, Supported: VersionCurrent})
	}
	// Validate the fields too: a dry run that reports "migratable" for a
	// file the decoder rejects would be a lie.
	if _, _, err := ParseVersioned(data); err != nil {
		return report, fmt.Errorf("config: %s: %w", path, err)
	}
	if from == VersionCurrent {
		report.AlreadyCurrent = true
	}
	unknown, err := UnknownKeys(data)
	if err != nil {
		return report, fmt.Errorf("config: %s: %w", path, err)
	}
	report.UnknownKeys = unknown
	return report, nil
}

// UnknownKeys returns the sorted top-level keys the configuration does
// not define.
func UnknownKeys(data []byte) ([]string, error) {
	raw, err := decodeObject(data)
	if err != nil {
		return nil, err
	}
	known := knownConfigKeys()
	var unknown []string
	for key := range raw {
		if _, ok := known[key]; !ok {
			unknown = append(unknown, key)
		}
	}
	sort.Strings(unknown)
	return unknown, nil
}

var (
	knownKeysOnce  sync.Once
	knownKeysCache map[string]struct{}
)

// knownConfigKeys is the set of JSON names Config defines.
func knownConfigKeys() map[string]struct{} {
	knownKeysOnce.Do(func() {
		knownKeysCache = map[string]struct{}{}
		structure := reflect.TypeOf(Config{})
		for index := 0; index < structure.NumField(); index++ {
			tag := structure.Field(index).Tag.Get("json")
			name, _, _ := strings.Cut(tag, ",")
			if name == "" || name == "-" {
				continue
			}
			knownKeysCache[name] = struct{}{}
		}
	})
	return knownKeysCache
}

// MigrateFile rewrites a config file in the current format.
//
// This is the only path that writes a config file. Before the rewrite
// the original bytes are copied to config.json.bak.<timestamp>, so the
// user keeps an exact copy of what they wrote. A file that is already
// current is left alone: migration is not an opportunity to reformat a
// file the user did not ask to change.
func MigrateFile(path string) (MigrationReport, error) {
	report, err := InspectFile(path)
	if err != nil {
		return report, err
	}
	if report.AlreadyCurrent {
		return report, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return report, fmt.Errorf("config: %w", err)
	}
	// Decode before touching the disk: a file that does not parse must
	// not leave a backup behind and then fail.
	fc, _, err := ParseVersioned(data)
	if err != nil {
		return report, fmt.Errorf("config: %s: %w", path, err)
	}
	migrated, err := encodeConfig(fc)
	if err != nil {
		return report, fmt.Errorf("config: %s: %w", path, err)
	}
	// A dotfile setup often symlinks config.json into a repository. The
	// backup stays next to the path the user named, but the rewrite must
	// land in the real file: replacing the link with a regular file would
	// quietly detach it.
	target := resolveTarget(path)
	info, err := os.Stat(target)
	if err != nil {
		return report, fmt.Errorf("config: %w", err)
	}
	backup, err := writeBackup(path, data, info.Mode().Perm())
	if err != nil {
		return report, err
	}
	if err := writeFileAtomic(target, migrated, info.Mode().Perm()); err != nil {
		return report, fmt.Errorf("config: %w", err)
	}
	report.Backup = backup
	return report, nil
}

// encodeConfig renders a configuration as the canonical file.
//
// It marshals through a map so empty values are dropped: the typed
// struct has required-name fields (provider, model, base_url) that
// would otherwise add three empty keys to a file the user never wrote
// them in.
func encodeConfig(fc Config) ([]byte, error) {
	encoded, err := json.Marshal(fc)
	if err != nil {
		return nil, err
	}
	var fields map[string]any
	if err := json.Unmarshal(encoded, &fields); err != nil {
		return nil, err
	}
	for key, value := range fields {
		if isEmptyJSONValue(value) {
			delete(fields, key)
		}
	}
	// A migrated file must always name its format, even if the
	// emptiness filter ever learns to drop integer zero.
	fields["version"] = VersionCurrent
	data, err := json.MarshalIndent(fields, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// isEmptyJSONValue reports whether a value carries no configuration.
// Booleans and numbers are kept: false and 0 are explicit answers for
// pointer fields such as telemetry_file.
func isEmptyJSONValue(value any) bool {
	switch typed := value.(type) {
	case nil:
		return true
	case string:
		return typed == ""
	case []any:
		return len(typed) == 0
	case map[string]any:
		return len(typed) == 0
	}
	return false
}

// writeBackup copies the original bytes to config.json.bak.<timestamp>.
//
// The file is created exclusively: an existing backup is never
// overwritten, so a repeated migrate cannot destroy the only copy of
// the version the user actually wrote.
func writeBackup(path string, data []byte, perm os.FileMode) (string, error) {
	stamp := time.Now().UTC().Format("20060102T150405.000000000Z")
	for attempt := 0; attempt < 100; attempt++ {
		name := path + ".bak." + stamp
		if attempt > 0 {
			name = fmt.Sprintf("%s.bak.%s-%d", path, stamp, attempt)
		}
		file, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("config: backup %s: %w", name, err)
		}
		_, writeErr := file.Write(data)
		closeErr := file.Close()
		if writeErr != nil {
			return "", fmt.Errorf("config: backup %s: %w", name, writeErr)
		}
		if closeErr != nil {
			return "", fmt.Errorf("config: backup %s: %w", name, closeErr)
		}
		return name, nil
	}
	return "", fmt.Errorf("config: cannot create a unique backup for %s", path)
}

// resolveTarget follows a symlinked config path when the link is
// resolvable. An unresolvable path is returned unchanged so the caller
// reports the real error.
func resolveTarget(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return path
}

// writeFileAtomic replaces a file through a temporary sibling, so a
// crash mid-write cannot leave a half-written config behind.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	temp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return err
	}
	name := temp.Name()
	remove := func() { os.Remove(name) }
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		remove()
		return err
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		remove()
		return err
	}
	if err := temp.Close(); err != nil {
		remove()
		return err
	}
	if err := os.Chmod(name, perm); err != nil {
		remove()
		return err
	}
	if err := os.Rename(name, path); err != nil {
		remove()
		return err
	}
	return nil
}
