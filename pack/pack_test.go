package pack

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/plugins"
)

const testProfile = `{
  "schema_version": 1,
  "name": "coding",
  "description": "test profile",
  "tools": ["read"]
}
`

const testSkill = `---
name: coding
description: test skill
---
# Coding

Read first.
`

const testPrompt = `---
description: test prompt
---
Do the task.
`

func testManifest() map[string]any {
	return map[string]any{
		"schema_version": 1,
		"name":           "coding",
		"version":        "0.1.0",
		"domain":         "coding",
		"description":    "test pack",
		"profiles":       []string{"coding"},
		"skills":         []string{"coding"},
		"prompts":        []string{"coding"},
	}
}

func writeTestPack(t *testing.T, dir string, manifest map[string]any) {
	t.Helper()
	files := map[string]string{
		"pack.json":              mustJSON(t, manifest),
		"profiles/coding.json":   testProfile,
		"skills/coding/SKILL.md": testSkill,
		"prompts/coding.md":      testPrompt,
	}
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestInitCreatesValidPack(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "my-pack")
	if err := Init(dir, "my-pack"); err != nil {
		t.Fatalf("Init: %v", err)
	}
	p, err := Load(dir)
	if err != nil {
		t.Fatalf("Load after Init: %v", err)
	}
	if p.Name() != "my-pack" || p.Manifest.Version != "0.1.0" {
		t.Fatalf("manifest = %+v", p.Manifest)
	}
	if name := p.DefaultProfile(); name != "my-pack" {
		t.Fatalf("DefaultProfile = %q", name)
	}
	if _, err := os.Stat(filepath.Join(dir, SkillsDirName, "my-pack", "SKILL.md")); err != nil {
		t.Fatalf("skill file: %v", err)
	}
	if err := Init(dir, "my-pack"); err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Fatalf("Init over a non-empty directory: %v", err)
	}
}

func TestLoadRejectsInvalidManifests(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(map[string]any)
		want   string
	}{
		{
			name:   "unknown field",
			mutate: func(m map[string]any) { m["mystery"] = true },
			want:   "unknown field",
		},
		{
			name:   "bad name",
			mutate: func(m map[string]any) { m["name"] = "Bad Name" },
			want:   "must match",
		},
		{
			name:   "missing skill",
			mutate: func(m map[string]any) { m["skills"] = []string{"absent"} },
			want:   "was not found",
		},
		{
			name:   "profile escape",
			mutate: func(m map[string]any) { m["permissions"] = "../outside.json" },
			want:   "escapes",
		},
		{
			name:   "unsupported schema",
			mutate: func(m map[string]any) { m["schema_version"] = 2 },
			want:   "unsupported schema_version",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			manifest := testManifest()
			tc.mutate(manifest)
			if tc.name == "profile escape" {
				// A permissions file outside the pack cannot be reached.
				if err := os.WriteFile(filepath.Join(filepath.Dir(dir), "outside.json"),
					[]byte(`{"rules":[]}`), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			writeTestPack(t, dir, manifest)
			_, err := Load(dir)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Load error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestInstallLocalListAndRemove(t *testing.T) {
	source := t.TempDir()
	writeTestPack(t, source, testManifest())
	root := filepath.Join(t.TempDir(), "packs")

	record, err := InstallLocal(root, source)
	if err != nil {
		t.Fatalf("InstallLocal: %v", err)
	}
	if record.Name != "coding" || record.Version != "0.1.0" || record.Digest == "" {
		t.Fatalf("record = %+v", record)
	}
	installed, err := LoadInstalled(root, "coding")
	if err != nil {
		t.Fatalf("LoadInstalled: %v", err)
	}
	if installed.Dir != filepath.Join(root, "coding") {
		t.Fatalf("installed dir = %s", installed.Dir)
	}
	items, issues, err := Inspect(root)
	if err != nil || len(issues) != 0 || len(items) != 1 || !items[0].Healthy {
		t.Fatalf("Inspect = %+v, %v, %v", items, issues, err)
	}

	// An edit after install breaks the tree digest.
	if err := os.WriteFile(filepath.Join(root, "coding", "profiles", "coding.json"),
		[]byte(`{"schema_version":1,"name":"coding","tools":["bash"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	_, issues, err = Inspect(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 1 || !strings.Contains(issues[0].Problem, "digest") {
		t.Fatalf("issues after tamper = %v", issues)
	}

	if err := Remove(root, "coding"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	lock, err := ReadLock(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(lock.Packs) != 0 {
		t.Fatalf("lock after remove = %+v", lock.Packs)
	}
	if _, err := os.Stat(filepath.Join(root, "coding")); !os.IsNotExist(err) {
		t.Fatalf("pack directory survived remove: %v", err)
	}
	if err := Remove(root, "coding"); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("second Remove error = %v", err)
	}
}

// testArchive builds a .tar.gz holding one top-level directory with a
// valid pack inside.
func testArchive(t *testing.T) []byte {
	t.Helper()
	files := map[string]string{
		"coding/pack.json":              mustJSON(t, testManifest()),
		"coding/profiles/coding.json":   testProfile,
		"coding/skills/coding/SKILL.md": testSkill,
		"coding/prompts/coding.md":      testPrompt,
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, name := range names {
		body := []byte(files[name])
		header := &tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestInstallRemoteFromLocalRegistry(t *testing.T) {
	data := testArchive(t)
	registry := t.TempDir()
	archiveName := "coding-0.1.0.tar.gz"
	if err := os.WriteFile(filepath.Join(registry, archiveName), data, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(data))
	index := map[string]any{
		"schema_version": 1,
		"plugins": map[string]any{
			"coding": map[string]any{
				"versions": map[string]any{
					"0.1.0": map[string]any{
						"artifact": map[string]any{"url": archiveName, "sha256": sum},
					},
				},
			},
		},
	}
	indexPath := filepath.Join(registry, "index.json")
	if err := os.WriteFile(indexPath, []byte(mustJSON(t, index)), 0o644); err != nil {
		t.Fatal(err)
	}
	catalog, err := plugins.OpenCatalogWithPolicy(indexPath, plugins.TrustPolicy{})
	if err != nil {
		t.Fatalf("OpenCatalogWithPolicy: %v", err)
	}
	root := filepath.Join(t.TempDir(), "packs")
	record, err := InstallRemote(root, catalog, "coding", "*")
	if err != nil {
		t.Fatalf("InstallRemote: %v", err)
	}
	if record.Version != "0.1.0" || record.Digest == "" {
		t.Fatalf("record = %+v", record)
	}
	lock, err := ReadLock(root)
	if err != nil {
		t.Fatal(err)
	}
	entry := lock.Packs["coding"]
	if entry.ArtifactSHA256 != sum || entry.Source != indexPath {
		t.Fatalf("lock entry = %+v", entry)
	}
	if _, err := LoadInstalled(root, "coding"); err != nil {
		t.Fatalf("LoadInstalled after remote install: %v", err)
	}
}

func TestRejectsDependentRemotePack(t *testing.T) {
	data := testArchive(t)
	registry := t.TempDir()
	archiveName := "coding-0.1.0.tar.gz"
	if err := os.WriteFile(filepath.Join(registry, archiveName), data, 0o644); err != nil {
		t.Fatal(err)
	}
	index := map[string]any{
		"schema_version": 1,
		"plugins": map[string]any{
			"coding": map[string]any{
				"versions": map[string]any{
					"0.1.0": map[string]any{
						"artifact":     map[string]any{"url": archiveName, "sha256": fmt.Sprintf("%x", sha256.Sum256(data))},
						"dependencies": map[string]string{"other": "*"},
					},
				},
			},
		},
	}
	indexPath := filepath.Join(registry, "index.json")
	if err := os.WriteFile(indexPath, []byte(mustJSON(t, index)), 0o644); err != nil {
		t.Fatal(err)
	}
	catalog, err := plugins.OpenCatalogWithPolicy(indexPath, plugins.TrustPolicy{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = InstallRemote(filepath.Join(t.TempDir(), "packs"), catalog, "coding", "*"); err == nil {
		t.Fatal("InstallRemote accepted a pack that declares dependencies")
	}
}

func TestCheckRequires(t *testing.T) {
	dir := t.TempDir()
	manifest := testManifest()
	manifest["requires"] = map[string]any{
		"binaries": []string{"definitely-not-a-binary-xyz"},
		"env":      []string{"HARNESS_TEST_MISSING_ENV"},
	}
	writeTestPack(t, dir, manifest)
	p, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HARNESS_TEST_MISSING_ENV", "")
	missing := p.CheckRequires()
	if len(missing.MissingBinaries) != 1 || len(missing.MissingEnv) != 1 {
		t.Fatalf("missing = %+v", missing)
	}
	if missing.OK() {
		t.Fatal("OK reported true with missing requirements")
	}
}
