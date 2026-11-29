// Package verify runs a project's checks after the agent changes the
// workspace and feeds bounded failures back into the run.
//
// It is a kernel feature rather than an extension: the evidence has to
// reach the model before the agent can settle, and a model that could
// disable its own verifier would defeat the point. The trust boundary
// is the configuration, not the model: commands come from config.json
// or a trusted agent profile, never from tool arguments.
package verify

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/NanQiaoMi/auto-harness/config"
)

var makeTestTarget = regexp.MustCompile(`(?m)^test\s*:`)

// Detect picks the checks for a project. It returns at most one
// ecosystem's commands, in priority order, so a repository that has
// both a go.mod and a Makefile wrapping `go test` does not run the same
// suite twice.
//
// A nil result means no supported project was found; the caller decides
// whether that is a skip or a configuration error.
func Detect(workdir string) []config.VerificationCommand {
	if isFile(filepath.Join(workdir, "go.mod")) {
		return []config.VerificationCommand{{
			Name:           "go test",
			Command:        "go test ./...",
			TimeoutSeconds: config.DefaultVerificationTimeoutSeconds,
		}}
	}
	if packageHasTestScript(filepath.Join(workdir, "package.json")) {
		return []config.VerificationCommand{{
			Name:           "npm test",
			Command:        "npm test",
			TimeoutSeconds: config.DefaultVerificationTimeoutSeconds,
		}}
	}
	if isPythonProject(workdir) {
		return []config.VerificationCommand{{
			Name:           "pytest",
			Command:        "python3 -m pytest -q",
			TimeoutSeconds: config.DefaultVerificationTimeoutSeconds,
		}}
	}
	if makefileHasTestTarget(filepath.Join(workdir, "Makefile")) {
		return []config.VerificationCommand{{
			Name:           "make test",
			Command:        "make test",
			TimeoutSeconds: config.DefaultVerificationTimeoutSeconds,
		}}
	}
	return nil
}

// packageHasTestScript reports whether a package.json declares a test
// script. Running `npm test` without one would only produce npm's
// "missing script" error, which says nothing about the code.
func packageHasTestScript(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		return false
	}
	return strings.TrimSpace(pkg.Scripts["test"]) != ""
}

// isPythonProject looks for the usual pytest entry points. It does not
// require pytest itself to be installed: a missing runner becomes a
// real verification failure the model can report.
func isPythonProject(workdir string) bool {
	for _, name := range []string{"pyproject.toml", "pytest.ini", "tox.ini", "setup.cfg"} {
		if isFile(filepath.Join(workdir, name)) {
			return true
		}
	}
	if info, err := os.Stat(filepath.Join(workdir, "tests")); err == nil && info.IsDir() {
		return true
	}
	matches, err := filepath.Glob(filepath.Join(workdir, "test_*.py"))
	return err == nil && len(matches) > 0
}

// makefileHasTestTarget looks for a target named "test" at the start of
// a line. A Makefile without one would fail with "No rule to make
// target", which is not a useful check.
func makefileHasTestTarget(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return makeTestTarget.Match(data)
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
