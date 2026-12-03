package version_test

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/version"
)

// semverish is the shape a version literal must have for the scan to be
// meaningful. A malformed value would make the needle empty or a substring
// of everything, and the guard would pass for the wrong reason.
var semverish = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:[-+][0-9A-Za-z.+-]+)?$`)

// repoRoot is the checkout root, derived from this file's path rather than
// the working directory so `go test ./version/` and `go test ./...` agree.
func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed: cannot locate the repository root")
	}
	return filepath.Dir(filepath.Dir(file))
}

// ignoredDir reports whether a directory is outside the literal guard: VCS
// data, build output, the version package itself, eval fixtures and prose.
func ignoredDir(root, dir string) bool {
	rel, err := filepath.Rel(root, dir)
	if err != nil {
		return false
	}
	rel = filepath.ToSlash(rel)
	switch rel {
	case ".git", "bin", "dist", "version", "evals", "docs":
		return true
	}
	return strings.HasPrefix(rel, "evals/") || strings.HasPrefix(rel, "docs/")
}

// ignoredFile reports whether a file may name the version on purpose.
func ignoredFile(rel string) bool {
	return rel == "CHANGELOG.md"
}

// looksBinary rejects files that cannot carry a source-level literal, so the
// scan does not depend on the checkout containing only text files.
func looksBinary(data []byte) bool {
	head := data
	if len(head) > 8000 {
		head = head[:8000]
	}
	return bytes.IndexByte(head, 0) >= 0
}

// TestNoHardcodedVersionLiteral is the release guard: version.Version is the
// only place the number may appear. The version package itself is skipped
// (that is where the value lives), as are eval fixtures, CHANGELOG.md and
// docs/ — those describe releases and may quote the number.
//
// Every offence is reported as "path:line: <source line>" so the fix is
// obvious without rerunning the test by hand.
func TestNoHardcodedVersionLiteral(t *testing.T) {
	root := repoRoot(t)
	needle := strings.TrimPrefix(version.Version, "v")
	if !semverish.MatchString(needle) {
		t.Fatalf("version.Version = %q is not a x.y.z version; the literal scan would be meaningless", version.Version)
	}

	// These files used to hardcode the version. The scan must actually see
	// them, otherwise a broken walker would let the guard pass silently.
	required := []string{
		"cmd/harness/main.go",
		"cmd/harness/eval_cmd.go",
		"cmd/harness/mcp_cli.go",
		"cmd/harness/tui_repl.go",
		"llm/llm.go",
		"mcp/client.go",
		"mcp/server.go",
		"scripts/release.sh",
		"telemetrybackend/backend.go",
	}
	seen := make(map[string]bool, len(required))
	scanned := 0
	var offenders []string

	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if ignoredDir(root, path) {
				return fs.SkipDir
			}
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if ignoredFile(rel) {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if looksBinary(data) {
			return nil
		}
		scanned++
		seen[rel] = true
		for lineNo, line := range strings.Split(string(data), "\n") {
			if strings.Contains(line, needle) {
				offenders = append(offenders, fmt.Sprintf("%s:%d: %s", rel, lineNo+1, strings.TrimSpace(line)))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}

	for _, want := range required {
		if !seen[want] {
			t.Errorf("scan did not cover %s: the walker is not reading the repository", want)
		}
	}
	if scanned < 100 {
		t.Errorf("scan read only %d files under %s: the walker is not reading the repository", scanned, root)
	}
	if len(offenders) > 0 {
		t.Fatalf("version %q is hardcoded outside the version package; read version.Version instead:\n%s",
			version.Version, strings.Join(offenders, "\n"))
	}
}

// TestVersionIsAVariableForLdflags pins the property release builds depend
// on: the value must be assignable, because `-ldflags -X` can only rewrite
// package-level string variables, never constants.
func TestVersionIsAVariableForLdflags(t *testing.T) {
	original := version.Version
	t.Cleanup(func() { version.Version = original })

	version.Version = "v9.9.9-linktest"
	if got := version.Version; got != "v9.9.9-linktest" {
		t.Fatalf("version.Version = %q after assignment; -ldflags -X cannot work", got)
	}
}
