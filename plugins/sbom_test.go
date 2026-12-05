package plugins

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestBuildSBOM(t *testing.T) {
	root := t.TempDir()
	lock := LockFile{
		SchemaVersion: LockSchemaVersion,
		Plugins: map[string]LockedPlugin{
			"beta": {Version: "1.2.0", Digest: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", ArtifactSHA256: "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc", Source: "https://example.test/beta",
				Publisher: "acme", SignerKeyID: "ed25519:eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", Dependencies: map[string]string{"alpha": "^1.0.0"}},
			"alpha": {Version: "1.0.0", Digest: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", ArtifactSHA256: "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd", Source: "https://example.test/alpha"},
		},
	}
	data, err := json.Marshal(lock)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, LockFileName), data, 0o600); err != nil {
		t.Fatal(err)
	}
	// alpha is installed, beta is not.
	if err := os.MkdirAll(filepath.Join(root, "alpha"), 0o755); err != nil {
		t.Fatal(err)
	}

	sbom, err := BuildSBOM(root, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if sbom.Format != "harness-plugins/1" || sbom.GeneratedAt == "" {
		t.Fatalf("sbom = %+v", sbom)
	}
	if len(sbom.Components) != 2 {
		t.Fatalf("components = %d", len(sbom.Components))
	}
	if sbom.Components[0].Name != "alpha" || !sbom.Components[0].Installed {
		t.Fatalf("first = %+v", sbom.Components[0])
	}
	if sbom.Components[1].Name != "beta" || sbom.Components[1].Installed {
		t.Fatalf("second = %+v", sbom.Components[1])
	}
	if sbom.Components[1].Publisher != "acme" || !strings.HasPrefix(sbom.Components[1].SignerKeyID, "ed25519:") {
		t.Fatalf("signature facts were lost: %+v", sbom.Components[1])
	}
	if sbom.Components[1].Dependencies["alpha"] != "^1.0.0" {
		t.Fatalf("dependencies = %+v", sbom.Components[1].Dependencies)
	}
	if sbom.Skipped != 1 {
		t.Fatalf("skipped = %d", sbom.Skipped)
	}

	path := filepath.Join(t.TempDir(), "sbom.json")
	if err := WriteSBOM(path, sbom); err != nil {
		t.Fatalf("write: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Windows has no POSIX mode: Go reports 0666 whatever was asked for, so the
	// bits are checked only where they exist (docs/security.md §7).
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o", info.Mode().Perm())
	}
}

func TestBuildSBOMWithoutLock(t *testing.T) {
	sbom, err := BuildSBOM(t.TempDir(), time.Now())
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if len(sbom.Components) != 0 || sbom.Skipped != 0 {
		t.Fatalf("sbom = %+v", sbom)
	}
}
