package envprobe

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeTree creates the marker files a fixture project needs.
func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", name, err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	return dir
}

// names reduces an ecosystem list to its names.
func names(ecosystems []Ecosystem) []string {
	out := make([]string, 0, len(ecosystems))
	for _, ecosystem := range ecosystems {
		out = append(out, ecosystem.Name)
	}
	return out
}

func TestEcosystemsInGoProject(t *testing.T) {
	dir := writeTree(t, map[string]string{"go.mod": "module example.com/x\n"})
	found := EcosystemsIn(dir)
	if len(found) != 1 || found[0].Name != EcosystemGo {
		t.Fatalf("ecosystems = %+v", found)
	}
	if found[0].TestCommand != "go test ./..." || found[0].Marker != "go.mod" {
		t.Fatalf("ecosystem = %+v", found[0])
	}
}

func TestEcosystemsInNodeWithLockfile(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"package.json":   `{"scripts":{"test":"vitest run"}}`,
		"pnpm-lock.yaml": "lockfileVersion: 9\n",
	})
	found := EcosystemsIn(dir)
	if len(found) != 1 {
		t.Fatalf("ecosystems = %+v", found)
	}
	if found[0].PackageManager != "pnpm" || found[0].TestCommand != "pnpm test" {
		t.Fatalf("ecosystem = %+v", found[0])
	}
}

func TestEcosystemsInNodeWithoutTestScript(t *testing.T) {
	dir := writeTree(t, map[string]string{"package.json": `{"scripts":{"build":"tsc"}}`})
	found := EcosystemsIn(dir)
	if len(found) != 1 {
		t.Fatalf("ecosystems = %+v", found)
	}
	// node is present but has nothing to run: the verification loop must
	// see no test command rather than invent `npm test`.
	if found[0].TestCommand != "" {
		t.Fatalf("test command = %q", found[0].TestCommand)
	}
	if got := PrimaryTestCommand(found); got != "" {
		t.Fatalf("primary = %q", got)
	}
}

func TestEcosystemsInNodeBrokenManifest(t *testing.T) {
	dir := writeTree(t, map[string]string{"package.json": `{not json`})
	found := EcosystemsIn(dir)
	if len(found) != 1 || found[0].TestCommand != "" {
		t.Fatalf("ecosystems = %+v", found)
	}
}

func TestEcosystemsInPriorityOrder(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"go.mod":         "module x\n",
		"Makefile":       "test:\n\tgo test ./...\n",
		"pyproject.toml": "[project]\n",
	})
	found := EcosystemsIn(dir)
	got := strings.Join(names(found), ",")
	if got != "go,python,make" {
		t.Fatalf("order = %s", got)
	}
	if cmd := PrimaryTestCommand(found); cmd != "go test ./..." {
		t.Fatalf("primary = %q", cmd)
	}
}

func TestEcosystemsInMakefileWithoutTestTarget(t *testing.T) {
	dir := writeTree(t, map[string]string{"Makefile": "build:\n\tgo build ./...\n"})
	if found := EcosystemsIn(dir); len(found) != 0 {
		t.Fatalf("ecosystems = %+v", found)
	}
}

func TestEcosystemsInJavaAndOthers(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"pom.xml":       "<project/>",
		"Gemfile":       "source 'https://rubygems.org'\n",
		"Rakefile":      "task :test\n",
		"composer.json": `{"scripts":{"test":"phpunit"}}`,
	})
	found := EcosystemsIn(dir)
	if got := strings.Join(names(found), ","); got != "java,ruby,php" {
		t.Fatalf("order = %s", got)
	}
	commands := map[string]string{}
	for _, ecosystem := range found {
		commands[ecosystem.Name] = ecosystem.TestCommand
	}
	if commands["java"] != "mvn -q test" {
		t.Fatalf("java = %q", commands["java"])
	}
	if commands["ruby"] != "bundle exec rake test" {
		t.Fatalf("ruby = %q", commands["ruby"])
	}
	if commands["php"] != "composer test" {
		t.Fatalf("php = %q", commands["php"])
	}
}

func TestEcosystemsInEmptyDirectory(t *testing.T) {
	dir := t.TempDir()
	if found := EcosystemsIn(dir); len(found) != 0 {
		t.Fatalf("ecosystems = %+v", found)
	}
	if got := PrimaryTestCommand(nil); got != "" {
		t.Fatalf("primary = %q", got)
	}
}

func TestEcosystemsInGradleWrapper(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"build.gradle": "plugins { id 'java' }\n",
		"gradlew":      "#!/bin/sh\n",
	})
	found := EcosystemsIn(dir)
	if len(found) != 1 || found[0].TestCommand != "./gradlew test" {
		t.Fatalf("ecosystems = %+v", found)
	}
}
