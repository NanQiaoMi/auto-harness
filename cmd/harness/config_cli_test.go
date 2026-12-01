package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/config"
)

// configV1Fixture is a version 1 config: no version key, and one key the
// schema does not define so migrate has something to report.
const configV1Fixture = `{
  "provider": "anthropic",
  "model": "cli-fixture-model",
  "max_turns": 7,
  "telemetry": true,
  "typo_key": true
}
`

// writeConfigFixture writes a config file inside a fresh temp dir.
func writeConfigFixture(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// readConfigBytes returns the file's bytes.
func readConfigBytes(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// configBackups lists the backups next to a config file.
func configBackups(t *testing.T, path string) []string {
	t.Helper()
	matches, err := filepath.Glob(path + ".bak.*")
	if err != nil {
		t.Fatal(err)
	}
	return matches
}

// TestConfigMigrateCommandWritesBackup is the acceptance path for
// `harness config migrate`: the original is copied to
// config.json.bak.<timestamp> and the file is rewritten in the current
// format.
func TestConfigMigrateCommandWritesBackup(t *testing.T) {
	path := writeConfigFixture(t, configV1Fixture)
	before := readConfigBytes(t, path)

	var out bytes.Buffer
	code, err := runConfigCommandTo([]string{"migrate", "-config", path}, &out)
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if code != 0 {
		t.Fatalf("code = %d", code)
	}
	text := out.String()
	for _, want := range []string{
		"config: " + path,
		"version: 1 -> 2",
		"backup: " + path + ".bak.",
		"unknown keys (ignored): typo_key",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("output lacks %q:\n%s", want, text)
		}
	}

	backups := configBackups(t, path)
	if len(backups) != 1 {
		t.Fatalf("backups = %v", backups)
	}
	if got := readConfigBytes(t, backups[0]); !bytes.Equal(got, before) {
		t.Fatalf("backup differs from the original:\nbackup:   %s\noriginal: %s", got, before)
	}

	migrated := readConfigBytes(t, path)
	version, err := config.DetectVersion(migrated)
	if err != nil {
		t.Fatalf("detect: %v", err)
	}
	if version != config.VersionCurrent {
		t.Fatalf("migrated version = %d", version)
	}
	if strings.Contains(string(migrated), "typo_key") {
		t.Fatalf("unknown key survived:\n%s", migrated)
	}
	cfg, _, err := config.ParseVersioned(migrated)
	if err != nil {
		t.Fatalf("parse migrated: %v", err)
	}
	if cfg.Model != "cli-fixture-model" || cfg.MaxTurns != 7 || !cfg.Telemetry || cfg.Version != config.VersionCurrent {
		t.Fatalf("migrated config = %+v", cfg)
	}
}

// TestConfigMigrateCommandUsesHarnessConfig checks the default path:
// no -config, HARNESS_CONFIG names the file.
func TestConfigMigrateCommandUsesHarnessConfig(t *testing.T) {
	path := writeConfigFixture(t, configV1Fixture)
	t.Setenv("HARNESS_CONFIG", path)

	var out bytes.Buffer
	code, err := runConfigCommandTo([]string{"migrate"}, &out)
	if err != nil || code != 0 {
		t.Fatalf("err = %v, code = %d", err, code)
	}
	if !strings.Contains(out.String(), "config: "+path) {
		t.Fatalf("output:\n%s", out.String())
	}
	if len(configBackups(t, path)) != 1 {
		t.Fatalf("no backup was written")
	}
}

// TestConfigMigrateCommandDryRun leaves the file alone and creates no
// backup, while still reporting what the migration would do.
func TestConfigMigrateCommandDryRun(t *testing.T) {
	path := writeConfigFixture(t, configV1Fixture)
	before := readConfigBytes(t, path)

	var out bytes.Buffer
	code, err := runConfigCommandTo([]string{"migrate", "-dry-run", "-config", path}, &out)
	if err != nil || code != 0 {
		t.Fatalf("err = %v, code = %d", err, code)
	}
	text := out.String()
	if !strings.Contains(text, "version: 1 -> 2") || !strings.Contains(text, "wrote: nothing (dry run)") {
		t.Fatalf("output:\n%s", text)
	}
	if after := readConfigBytes(t, path); !bytes.Equal(before, after) {
		t.Fatal("dry run rewrote the file")
	}
	if backups := configBackups(t, path); len(backups) != 0 {
		t.Fatalf("dry run created backups: %v", backups)
	}
}

// TestConfigMigrateCommandAlreadyCurrent reports the current version and
// does not touch a file that needs nothing.
func TestConfigMigrateCommandAlreadyCurrent(t *testing.T) {
	const current = `{"version":2,"model":"m"}`
	path := writeConfigFixture(t, current)

	var out bytes.Buffer
	code, err := runConfigCommandTo([]string{"migrate", "-config", path}, &out)
	if err != nil || code != 0 {
		t.Fatalf("err = %v, code = %d", err, code)
	}
	if !strings.Contains(out.String(), "version: 2 (current)") {
		t.Fatalf("output:\n%s", out.String())
	}
	if after := readConfigBytes(t, path); string(after) != current {
		t.Fatalf("current file was rewritten: %s", after)
	}
	if backups := configBackups(t, path); len(backups) != 0 {
		t.Fatalf("current file was backed up: %v", backups)
	}
}

// TestConfigMigrateCommandRejectsNewerVersion keeps the refusal loud and
// the file intact.
func TestConfigMigrateCommandRejectsNewerVersion(t *testing.T) {
	path := writeConfigFixture(t, `{"version": 9, "model": "future"}`)
	before := readConfigBytes(t, path)

	var out bytes.Buffer
	code, err := runConfigCommandTo([]string{"migrate", "-config", path}, &out)
	if err == nil {
		t.Fatal("migrate accepted a newer version")
	}
	if code != 1 {
		t.Fatalf("code = %d", code)
	}
	if !strings.Contains(err.Error(), "this config is from a newer harness") {
		t.Fatalf("err = %v", err)
	}
	if after := readConfigBytes(t, path); !bytes.Equal(before, after) {
		t.Fatal("a refused file was rewritten")
	}
	if backups := configBackups(t, path); len(backups) != 0 {
		t.Fatalf("a refused file was backed up: %v", backups)
	}
}

// TestConfigCommandUsage keeps a typo from silently doing nothing.
func TestConfigCommandUsage(t *testing.T) {
	var out bytes.Buffer
	if code, err := runConfigCommandTo([]string{"help"}, &out); err != nil || code != 0 {
		t.Fatalf("err = %v, code = %d", err, code)
	}
	if !strings.Contains(out.String(), "harness config <command>") {
		t.Fatalf("usage:\n%s", out.String())
	}
	if _, err := runConfigCommandTo([]string{"migrat"}, &out); err == nil ||
		!strings.Contains(err.Error(), "unknown config command") {
		t.Fatalf("err = %v", err)
	}
}
