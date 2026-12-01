package config

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// version1Fixture is a config file as a user would have written it before
// the format carried a version key. It mixes scalar, nested, pointer and
// unknown keys so the migration tests cover the shapes that matter.
const version1Fixture = `{
  "provider": "anthropic",
  "model": "fixture-model-v1",
  "max_tokens": 4096,
  "max_turns": 12,
  "session_dir": "/var/tmp/harness-sessions",
  "sandbox": true,
  "context": {"compact_at": 0.6, "keep_recent_messages": 4},
  "telemetry": true,
  "telemetry_endpoint": "http://collector:4318/v1/traces",
  "telemetry_file": false,
  "typo_key": "ignored"
}
`

// writeFixture writes a config file and returns its path.
func writeFixture(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// backupFiles lists the timestamped backups next to a config file.
func backupFiles(t *testing.T, path string) []string {
	t.Helper()
	matches, err := filepath.Glob(path + ".bak.*")
	if err != nil {
		t.Fatal(err)
	}
	return matches
}

// TestDetectVersion covers the version lookup: a missing key is the
// legacy format, an explicit one is honoured, and a nonsensical one is
// rejected before any field is decoded.
func TestDetectVersion(t *testing.T) {
	cases := []struct {
		name    string
		data    string
		version int
		wantErr string
	}{
		{"missing version is legacy", `{"model":"m"}`, VersionLegacy, ""},
		{"explicit current", `{"version":2}`, VersionCurrent, ""},
		{"explicit legacy", `{"version":1}`, VersionLegacy, ""},
		{"newer", `{"version":3}`, 3, ""},
		{"zero", `{"version":0}`, 0, "not a valid config version"},
		{"negative", `{"version":-1}`, 0, "not a valid config version"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := DetectVersion([]byte(tc.data))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if got != tc.version {
				t.Fatalf("version = %d, want %d", got, tc.version)
			}
		})
	}
}

// TestParseVersion1MigratesInMemory checks that a version 1 file is
// decoded into the current structure without the bytes changing: the
// migration is a read, not a write.
func TestParseVersion1MigratesInMemory(t *testing.T) {
	path := writeFixture(t, version1Fixture)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	cfg, from, err := ParseVersioned(before)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if from != VersionLegacy {
		t.Fatalf("source version = %d, want %d", from, VersionLegacy)
	}
	if cfg.Version != VersionCurrent {
		t.Fatalf("migrated version = %d, want %d", cfg.Version, VersionCurrent)
	}
	if cfg.Provider != "anthropic" || cfg.Model != "fixture-model-v1" || cfg.MaxTokens != 4096 {
		t.Fatalf("scalars lost: %+v", cfg)
	}
	if cfg.MaxTurns != 12 || cfg.SessionDir != "/var/tmp/harness-sessions" || !cfg.Sandbox {
		t.Fatalf("fields lost: %+v", cfg)
	}
	if cfg.Context == nil || cfg.Context.CompactAt != 0.6 || cfg.Context.KeepRecentMessages != 4 {
		t.Fatalf("context block lost: %+v", cfg.Context)
	}
	if !cfg.Telemetry || cfg.TelemetryEndpoint != "http://collector:4318/v1/traces" {
		t.Fatalf("telemetry block lost: %+v", cfg)
	}
	if cfg.TelemetryFile == nil || *cfg.TelemetryFile {
		t.Fatalf("explicit telemetry_file=false lost: %+v", cfg.TelemetryFile)
	}

	// LoadFile is the loader path Load uses. It must leave the file alone
	// and must not create a backup: backups belong to migrate only.
	loaded, loadedFrom, err := LoadFile(path)
	if err != nil {
		t.Fatalf("load file: %v", err)
	}
	if loadedFrom != VersionLegacy || loaded.Model != "fixture-model-v1" {
		t.Fatalf("load file = %+v, from %d", loaded, loadedFrom)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("LoadFile rewrote the file:\nbefore: %s\nafter:  %s", before, after)
	}
	if backups := backupFiles(t, path); len(backups) != 0 {
		t.Fatalf("loading created backups: %v", backups)
	}
}

// TestLoadMigratesVersion1InMemory exercises the public Load entry point
// with HARNESS_CONFIG, the way evaluation and CI runs isolate a config.
func TestLoadMigratesVersion1InMemory(t *testing.T) {
	path := writeFixture(t, version1Fixture)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HARNESS_CONFIG", path)
	t.Setenv("HARNESS_PROVIDER", "")
	t.Setenv("HARNESS_MODEL", "")
	t.Setenv("HARNESS_BASE_URL", "")
	t.Setenv("HARNESS_SESSION_DIR", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Version != VersionCurrent {
		t.Fatalf("version = %d, want %d", cfg.Version, VersionCurrent)
	}
	if cfg.Model != "fixture-model-v1" || cfg.Provider != "anthropic" || cfg.MaxTurns != 12 {
		t.Fatalf("effective config = %+v", cfg)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("Load rewrote the user's config file")
	}
}

// TestLoadRejectsNewerConfigVersion makes sure a file from a newer
// harness fails with the documented message instead of being decoded on
// a best-effort basis.
func TestLoadRejectsNewerConfigVersion(t *testing.T) {
	const newer = `{"version": 3, "model": "future-model", "shiny_new_key": true}`
	path := writeFixture(t, newer)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HARNESS_CONFIG", path)

	_, err = Load()
	if err == nil {
		t.Fatal("load succeeded on a newer config")
	}
	if !strings.Contains(err.Error(), "this config is from a newer harness") {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(err.Error(), path) {
		t.Fatalf("err does not name the file: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("a refused config was rewritten")
	}
	if backups := backupFiles(t, path); len(backups) != 0 {
		t.Fatalf("a refused config was backed up: %v", backups)
	}
}

// TestLoadDefaultsToCurrentVersion covers a machine with no config file.
func TestLoadDefaultsToCurrentVersion(t *testing.T) {
	t.Setenv("HARNESS_CONFIG", filepath.Join(t.TempDir(), "missing.json"))
	t.Setenv("HARNESS_PROVIDER", "")
	t.Setenv("HARNESS_MODEL", "")
	t.Setenv("HARNESS_BASE_URL", "")
	t.Setenv("HARNESS_SESSION_DIR", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Version != VersionCurrent || cfg.Model != "claude-sonnet-5-5" {
		t.Fatalf("defaults = %+v", cfg)
	}
}

// TestMigrateFileBacksUpAndStamps is the core write-back contract:
// original bytes into config.json.bak.<timestamp>, migrated structure
// into the file, unknown keys reported instead of silently dropped.
func TestMigrateFileBacksUpAndStamps(t *testing.T) {
	path := writeFixture(t, version1Fixture)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	report, err := MigrateFile(path)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if report.FromVersion != VersionLegacy || report.ToVersion != VersionCurrent {
		t.Fatalf("report versions = %d -> %d", report.FromVersion, report.ToVersion)
	}
	if report.AlreadyCurrent {
		t.Fatal("report claims a version 1 file was current")
	}
	if report.Backup == "" {
		t.Fatal("no backup recorded")
	}
	expected := path + ".bak."
	if !strings.HasPrefix(report.Backup, expected) {
		t.Fatalf("backup = %q, want prefix %q", report.Backup, expected)
	}
	if filepath.Dir(report.Backup) != filepath.Dir(path) {
		t.Fatalf("backup is not next to the config: %q", report.Backup)
	}

	backupBytes, err := os.ReadFile(report.Backup)
	if err != nil {
		t.Fatalf("read backup: %v", err)
	}
	if !bytes.Equal(backupBytes, before) {
		t.Fatalf("backup differs from the original:\nbackup:   %s\noriginal: %s", backupBytes, before)
	}

	migrated, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasSuffix(migrated, []byte("\n")) {
		t.Fatalf("migrated file does not end with a newline: %q", migrated)
	}
	version, err := DetectVersion(migrated)
	if err != nil {
		t.Fatalf("detect: %v", err)
	}
	if version != VersionCurrent {
		t.Fatalf("migrated file version = %d, want %d", version, VersionCurrent)
	}

	cfg, from, err := ParseVersioned(migrated)
	if err != nil {
		t.Fatalf("reparse: %v", err)
	}
	if from != VersionCurrent {
		t.Fatalf("reparsed source version = %d", from)
	}
	if cfg.Version != VersionCurrent || cfg.MaxTurns != 12 || cfg.Context == nil ||
		cfg.Context.CompactAt != 0.6 || cfg.TelemetryEndpoint != "http://collector:4318/v1/traces" {
		t.Fatalf("migrated structure = %+v", cfg)
	}
	// Pointer booleans keep their explicit value: false disables the
	// local JSONL file even when a path is configured.
	if cfg.TelemetryFile == nil || *cfg.TelemetryFile {
		t.Fatalf("telemetry_file lost in migration: %+v", cfg.TelemetryFile)
	}
	if strings.Contains(string(migrated), "typo_key") {
		t.Fatalf("unknown key survived the rewrite:\n%s", migrated)
	}
	if len(report.UnknownKeys) != 1 || report.UnknownKeys[0] != "typo_key" {
		t.Fatalf("unknown keys = %v", report.UnknownKeys)
	}
	unknown, err := UnknownKeys(migrated)
	if err != nil {
		t.Fatal(err)
	}
	if len(unknown) != 0 {
		t.Fatalf("migrated file still has unknown keys: %v", unknown)
	}
}

// TestMigrateFileLeavesCurrentVersionAlone checks the idempotence rule:
// migrate is not a reformatter, and a current file gets no backup.
func TestMigrateFileLeavesCurrentVersionAlone(t *testing.T) {
	const current = `{"version":2,   "model":"m",   "max_turns": 3}`
	path := writeFixture(t, current)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	report, err := MigrateFile(path)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if !report.AlreadyCurrent || report.Backup != "" {
		t.Fatalf("report = %+v", report)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("a current file was rewritten:\nbefore: %s\nafter:  %s", before, after)
	}
	if backups := backupFiles(t, path); len(backups) != 0 {
		t.Fatalf("a current file was backed up: %v", backups)
	}
}

// TestMigrateFileRejectsNewerVersion keeps a newer file intact and
// reports the refusal through the typed error.
func TestMigrateFileRejectsNewerVersion(t *testing.T) {
	path := writeFixture(t, `{"version": 7, "model": "future"}`)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	report, err := MigrateFile(path)
	if err == nil {
		t.Fatal("migrate accepted a newer version")
	}
	if !strings.Contains(err.Error(), "this config is from a newer harness") {
		t.Fatalf("err = %v", err)
	}
	var newer *NewerVersionError
	if !errors.As(err, &newer) {
		t.Fatalf("err = %T, want *NewerVersionError", err)
	}
	if newer.Version != 7 || newer.Supported != VersionCurrent {
		t.Fatalf("error carries %+v", newer)
	}
	if report.FromVersion != 7 {
		t.Fatalf("report = %+v", report)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("a refused file was rewritten")
	}
	if backups := backupFiles(t, path); len(backups) != 0 {
		t.Fatalf("a refused file was backed up: %v", backups)
	}
}

// TestInspectFileReportsWithoutWriting is the dry-run contract: the same
// report a migrate would produce, and no bytes touched.
func TestInspectFileReportsWithoutWriting(t *testing.T) {
	path := writeFixture(t, version1Fixture)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	report, err := InspectFile(path)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if report.FromVersion != VersionLegacy || report.ToVersion != VersionCurrent || report.AlreadyCurrent {
		t.Fatalf("report = %+v", report)
	}
	if report.Backup != "" {
		t.Fatalf("inspect created a backup: %q", report.Backup)
	}
	if len(report.UnknownKeys) != 1 || report.UnknownKeys[0] != "typo_key" {
		t.Fatalf("unknown keys = %v", report.UnknownKeys)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("inspect rewrote the file")
	}
	if backups := backupFiles(t, path); len(backups) != 0 {
		t.Fatalf("inspect created backups: %v", backups)
	}
}

// TestMigrateFileFollowsSymlink keeps a dotfile symlink a symlink: the
// rewrite lands in the real file, the backup sits next to the link the
// user named.
func TestMigrateFileFollowsSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks requires extra privileges on Windows")
	}
	dir := t.TempDir()
	real := filepath.Join(dir, "dotfiles-config.json")
	if err := os.WriteFile(real, []byte(version1Fixture), 0o600); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(real)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "config.json")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}

	report, err := MigrateFile(link)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("migrate replaced the symlink with a regular file")
	}
	if !strings.HasPrefix(report.Backup, link+".bak.") {
		t.Fatalf("backup = %q, want it next to the link", report.Backup)
	}
	backup, err := os.ReadFile(report.Backup)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(backup, before) {
		t.Fatal("backup differs from the original")
	}
	migrated, err := os.ReadFile(real)
	if err != nil {
		t.Fatal(err)
	}
	version, err := DetectVersion(migrated)
	if err != nil {
		t.Fatal(err)
	}
	if version != VersionCurrent {
		t.Fatalf("real file version = %d, want %d", version, VersionCurrent)
	}
}

// TestMigrateFileRepeatedKeepsFirstBackup makes sure a second migration
// cannot overwrite the only copy of what the user wrote.
func TestMigrateFileRepeatedKeepsFirstBackup(t *testing.T) {
	path := writeFixture(t, version1Fixture)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	first, err := MigrateFile(path)
	if err != nil {
		t.Fatalf("first migrate: %v", err)
	}
	second, err := MigrateFile(path)
	if err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if !second.AlreadyCurrent || second.Backup != "" {
		t.Fatalf("second report = %+v", second)
	}
	backup, err := os.ReadFile(first.Backup)
	if err != nil {
		t.Fatalf("read backup: %v", err)
	}
	if !bytes.Equal(backup, before) {
		t.Fatal("the first backup was overwritten")
	}
	if backups := backupFiles(t, path); len(backups) != 1 {
		t.Fatalf("backups = %v", backups)
	}
}
