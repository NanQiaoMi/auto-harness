package envprobe

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// makeTestTarget matches a Makefile `test:` rule at the start of a line.
var makeTestTarget = regexp.MustCompile(`(?m)^test\s*:`)

// Ecosystem names, in the priority order the harness tries them. A
// repository that has both go.mod and a Makefile that wraps `go test` must
// not run the same suite twice, so the first runnable ecosystem wins.
const (
	EcosystemGo     = "go"
	EcosystemNode   = "node"
	EcosystemPython = "python"
	EcosystemRust   = "rust"
	EcosystemJava   = "java"
	EcosystemRuby   = "ruby"
	EcosystemPHP    = "php"
	EcosystemDotNet = "dotnet"
	EcosystemSwift  = "swift"
	EcosystemElixir = "elixir"
	EcosystemMake   = "make"
)

// EcosystemsIn detects the ecosystems in one directory using the real
// filesystem. It is the entry point for callers that only need the
// detection (the verification loop, the doctor command, a pack's
// requirements), not a whole report.
func EcosystemsIn(workdir string) []Ecosystem {
	return detectEcosystems(Options{
		Workdir:  workdir,
		Stat:     os.Stat,
		ReadFile: os.ReadFile,
	})
}

// detectEcosystems inspects the workspace markers in priority order.
func detectEcosystems(opts Options) []Ecosystem {
	if opts.Workdir == "" {
		return nil
	}
	exists := func(name string) bool {
		if opts.Stat == nil {
			return false
		}
		info, err := opts.Stat(filepath.Join(opts.Workdir, name))
		return err == nil && !info.IsDir()
	}
	existsAny := func(names ...string) (string, bool) {
		for _, name := range names {
			if exists(name) {
				return name, true
			}
		}
		return "", false
	}
	read := func(name string) string {
		if opts.ReadFile == nil {
			return ""
		}
		data, err := opts.ReadFile(filepath.Join(opts.Workdir, name))
		if err != nil {
			return ""
		}
		return string(data)
	}

	var found []Ecosystem

	if exists("go.mod") {
		found = append(found, Ecosystem{Name: EcosystemGo, Marker: "go.mod", TestCommand: "go test ./..."})
	}

	if marker, ok := existsAny("package.json"); ok {
		ecosystem := Ecosystem{Name: EcosystemNode, Marker: marker}
		switch {
		case exists("pnpm-lock.yaml"):
			ecosystem.PackageManager = "pnpm"
		case exists("yarn.lock"):
			ecosystem.PackageManager = "yarn"
		case exists("bun.lockb"), exists("bun.lock"):
			ecosystem.PackageManager = "bun"
		default:
			ecosystem.PackageManager = "npm"
		}
		if nodeHasTestScript(read("package.json")) {
			switch ecosystem.PackageManager {
			case "pnpm":
				ecosystem.TestCommand = "pnpm test"
			case "yarn":
				ecosystem.TestCommand = "yarn test"
			case "bun":
				ecosystem.TestCommand = "bun test"
			default:
				ecosystem.TestCommand = "npm test"
			}
		}
		found = append(found, ecosystem)
	}

	if marker, ok := pythonMarker(opts, existsAny, exists); ok {
		found = append(found, Ecosystem{Name: EcosystemPython, Marker: marker, TestCommand: "python3 -m pytest -q"})
	}

	if exists("Cargo.toml") {
		found = append(found, Ecosystem{Name: EcosystemRust, Marker: "Cargo.toml", TestCommand: "cargo test"})
	}

	if marker, ok := existsAny("pom.xml", "build.gradle", "build.gradle.kts"); ok {
		ecosystem := Ecosystem{Name: EcosystemJava, Marker: marker}
		if marker == "pom.xml" {
			ecosystem.TestCommand = "mvn -q test"
		} else if exists("gradlew") {
			ecosystem.TestCommand = "./gradlew test"
		} else {
			ecosystem.TestCommand = "gradle test"
		}
		found = append(found, ecosystem)
	}

	if exists("Gemfile") {
		ecosystem := Ecosystem{Name: EcosystemRuby, Marker: "Gemfile"}
		if exists("Rakefile") {
			ecosystem.TestCommand = "bundle exec rake test"
		}
		found = append(found, ecosystem)
	}

	if exists("composer.json") {
		ecosystem := Ecosystem{Name: EcosystemPHP, Marker: "composer.json"}
		if composerHasTestScript(read("composer.json")) {
			ecosystem.TestCommand = "composer test"
		}
		found = append(found, ecosystem)
	}

	if project, ok := matchInDir(opts.Workdir, "*.csproj"); ok {
		found = append(found, Ecosystem{Name: EcosystemDotNet, Marker: project, TestCommand: "dotnet test"})
	}

	if exists("Package.swift") {
		found = append(found, Ecosystem{Name: EcosystemSwift, Marker: "Package.swift", TestCommand: "swift test"})
	}

	if exists("mix.exs") {
		found = append(found, Ecosystem{Name: EcosystemElixir, Marker: "mix.exs", TestCommand: "mix test"})
	}

	if content := read("Makefile"); content != "" && makeTestTarget.MatchString(content) {
		found = append(found, Ecosystem{Name: EcosystemMake, Marker: "Makefile", TestCommand: "make test"})
	}

	return found
}

// pythonMarker finds the entry points pytest projects use, including the
// shapes that only carry tests (a `tests` directory or `test_*.py` files)
// rather than a project manifest.
func pythonMarker(opts Options, existsAny func(...string) (string, bool), exists func(string) bool) (string, bool) {
	if marker, ok := existsAny("pyproject.toml", "pytest.ini", "tox.ini", "setup.cfg",
		"requirements.txt", "setup.py", "conftest.py"); ok {
		return marker, true
	}
	info, err := opts.Stat(filepath.Join(opts.Workdir, "tests"))
	if err == nil && info.IsDir() {
		return "tests/", true
	}
	if name, ok := matchInDir(opts.Workdir, "test_*.py"); ok {
		return name, true
	}
	return "", false
}

// matchInDir returns the first directory entry matching the pattern.
func matchInDir(workdir, pattern string) (string, bool) {
	if workdir == "" {
		return "", false
	}
	entries, err := os.ReadDir(workdir)
	if err != nil {
		return "", false
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if matched, err := filepath.Match(pattern, entry.Name()); err == nil && matched {
			return entry.Name(), true
		}
	}
	return "", false
}

// PrimaryTestCommand returns the first runnable test command in priority
// order, or empty when no detected ecosystem has one.
func PrimaryTestCommand(ecosystems []Ecosystem) string {
	for _, ecosystem := range ecosystems {
		if ecosystem.TestCommand != "" {
			return ecosystem.TestCommand
		}
	}
	return ""
}

// nodeHasTestScript reports whether package.json defines a test script.
// An unparseable manifest counts as no script: guessing would run a task
// that may not exist.
func nodeHasTestScript(manifest string) bool {
	if strings.TrimSpace(manifest) == "" {
		return false
	}
	var parsed struct {
		Scripts map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal([]byte(manifest), &parsed); err != nil {
		return false
	}
	return strings.TrimSpace(parsed.Scripts["test"]) != ""
}

// composerHasTestScript reports whether composer.json defines a test
// script.
func composerHasTestScript(manifest string) bool {
	if strings.TrimSpace(manifest) == "" {
		return false
	}
	var parsed struct {
		Scripts map[string]any `json:"scripts"`
	}
	if err := json.Unmarshal([]byte(manifest), &parsed); err != nil {
		return false
	}
	_, ok := parsed.Scripts["test"]
	return ok
}
