package plugins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadRevocations(t *testing.T) {
	dir := t.TempDir()
	// A missing file is an empty list, not an error.
	list, err := LoadRevocations(filepath.Join(dir, "missing.json"))
	if err != nil {
		t.Fatalf("missing: %v", err)
	}
	if list == nil || len(list.Plugins) != 0 {
		t.Fatalf("list = %+v", list)
	}

	path := filepath.Join(dir, "revoked.json")
	body := `{"schema_version":1,"plugins":[
	  {"name":"bad","versions":["1.0.0","1.0.1"],"reason":"credential leak"},
	  {"name":"worse","reason":"compromised"},
	  {"name":"keyed","publisher_key_id":"ed25519:abc","reason":"key rotated"}]}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err = LoadRevocations(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(list.Plugins) != 3 {
		t.Fatalf("list = %+v", list)
	}

	// Malformed and unsupported documents are errors: a revocation list that
	// silently fails to load is worse than none.
	if err := os.WriteFile(path, []byte(`{"schema_version":2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRevocations(path); err == nil {
		t.Fatal("an unsupported schema must fail")
	}
	if err := os.WriteFile(path, []byte(`{"schema_version":1,"plugins":[{"versions":["1.0.0"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRevocations(path); err == nil {
		t.Fatal("an entry without a name must fail")
	}
	if err := os.WriteFile(path, []byte(`not json`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRevocations(path); err == nil {
		t.Fatal("invalid JSON must fail")
	}
}

func TestRevocationsCheck(t *testing.T) {
	list := &Revocations{SchemaVersion: 1, Plugins: []Revocation{
		{Name: "bad", Versions: []string{"1.0.0"}, Reason: "credential leak"},
		{Name: "worse", Reason: "compromised"},
		{Name: "keyed", PublisherKeyID: "ed25519:abc", Reason: "key rotated"},
	}}
	cases := []struct {
		name, version, key string
		revoked            bool
		reason             string
	}{
		{"bad", "1.0.0", "", true, "credential leak"},
		{"bad", "1.0.1", "", false, ""},
		{"worse", "9.9.9", "", true, "compromised"},
		{"keyed", "1.0.0", "ed25519:abc", true, "key rotated"},
		{"keyed", "1.0.0", "ed25519:other", false, ""},
		{"fine", "1.0.0", "", false, ""},
	}
	for _, testCase := range cases {
		err := list.Check(testCase.name, testCase.version, testCase.key)
		if testCase.revoked {
			if err == nil {
				t.Fatalf("%+v should be revoked", testCase)
			}
			if !strings.Contains(err.Error(), testCase.reason) {
				t.Fatalf("%+v error = %v", testCase, err)
			}
		} else if err != nil {
			t.Fatalf("%+v should be allowed: %v", testCase, err)
		}
	}
	var none *Revocations
	if err := none.Check("anything", "1.0.0", ""); err != nil {
		t.Fatalf("a nil list allows everything: %v", err)
	}
}

func TestCheckDowngrade(t *testing.T) {
	lock := &LockFile{SchemaVersion: 1, Plugins: map[string]LockedPlugin{
		"app": {Version: "1.2.0"},
	}}
	if err := CheckDowngrade(lock, "app", "1.2.0"); err != nil {
		t.Fatalf("same version: %v", err)
	}
	if err := CheckDowngrade(lock, "app", "1.3.0"); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	if err := CheckDowngrade(lock, "app", "1.1.0"); err == nil {
		t.Fatal("a downgrade must be refused")
	} else if !strings.Contains(err.Error(), "older than the installed") {
		t.Fatalf("err = %v", err)
	}
	if err := CheckDowngrade(lock, "new-plugin", "0.1.0"); err != nil {
		t.Fatalf("an uninstalled plugin has nothing to downgrade: %v", err)
	}
	if err := CheckDowngrade(nil, "app", "0.1.0"); err != nil {
		t.Fatalf("a nil lock allows everything: %v", err)
	}
}

// TestInstallRefusesRevokedAndDowngrade is the end-to-end rule: the checks
// happen before any artifact is fetched.
func TestInstallRefusesRevokedAndDowngrade(t *testing.T) {
	catalog := testCatalog(t, t.TempDir(), map[string][]testPluginVersion{
		"app": {{version: "1.0.0"}, {version: "1.1.0"}},
	})
	root := t.TempDir()

	if _, err := Install(root, catalog, "app", "1.1.0"); err != nil {
		t.Fatalf("install: %v", err)
	}

	// Downgrade is refused by default.
	_, err := Install(root, catalog, "app", "1.0.0")
	if err == nil || !strings.Contains(err.Error(), "older than the installed") {
		t.Fatalf("downgrade err = %v", err)
	}
	// ... and allowed when the operator says so.
	if _, err := InstallWith(root, catalog, "app", "1.0.0", InstallOptions{AllowDowngrade: true}); err != nil {
		t.Fatalf("allowed downgrade: %v", err)
	}

	// A revoked release is refused even without a lock entry.
	revocations := &Revocations{SchemaVersion: 1, Plugins: []Revocation{
		{Name: "app", Versions: []string{"1.0.0"}, Reason: "test revocation"},
	}}
	_, err = InstallWith(root, catalog, "app", "1.0.0", InstallOptions{Revocations: revocations, AllowDowngrade: true})
	if err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Fatalf("revoked err = %v", err)
	}

	// The file-based list is honoured without a flag.
	if err := os.WriteFile(RevocationPath(root),
		[]byte(`{"schema_version":1,"plugins":[{"name":"app","reason":"compromised"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(root, catalog, "app", "1.1.0"); err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Fatalf("file revocation err = %v", err)
	}
}
