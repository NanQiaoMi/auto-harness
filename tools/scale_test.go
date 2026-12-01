package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeLargeTree creates a repository-sized tree of Go files.
//
// The size is a compromise: a real repository has more files, but a test that
// writes 100k files takes minutes on a laptop and would be the slowest thing
// in the suite. 3000 files across 300 packages is enough to catch the
// accidental O(files²) or a per-file process spawn.
func writeLargeTree(t *testing.T, files int) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.test/large\n\ngo 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	perPackage := 10
	for index := 0; index < files; index++ {
		pkg := fmt.Sprintf("pkg%03d", index/perPackage)
		dir := filepath.Join(root, pkg)
		if index%perPackage == 0 {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		name := fmt.Sprintf("file%03d.go", index)
		body := fmt.Sprintf(`package %s

// Value%d is a top-level declaration the repo map should find.
func Value%d(input int) int {
	return input + %d
}

const Name%d = "value-%d"
`, pkg, index, index, index, index, index)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// TestRepoMapAndGrepScale is the large-repository guard: both tools must
// answer in bounded time and bounded output.
func TestRepoMapAndGrepScale(t *testing.T) {
	if testing.Short() {
		t.Skip("scale guard is skipped in -short")
	}
	root := writeLargeTree(t, 3000)

	started := time.Now()
	repoMap := executeTool(t, newTestRepoMap(t, root, false, false), `{"max_tokens": 4000}`)
	elapsed := time.Since(started)
	if repoMap.IsError {
		t.Fatalf("repo_map = %+v", repoMap)
	}
	if elapsed > 30*time.Second {
		t.Fatalf("repo_map took %s on 3000 files", elapsed)
	}
	if !strings.Contains(repoMap.Content, "Repository map:") {
		t.Fatalf("repo_map content = %q", repoMap.Content[:min(len(repoMap.Content), 200)])
	}
	// The budget is a budget: the map must not dump the whole tree.
	if len(repoMap.Content) > 64*1024 {
		t.Fatalf("repo_map returned %d bytes for a 4000-token budget", len(repoMap.Content))
	}

	started = time.Now()
	grepResult := executeTool(t, newGrepTool(nil, root, "go"), `{"pattern":"Value2500"}`)
	elapsed = time.Since(started)
	if grepResult.IsError {
		t.Fatalf("grep = %+v", grepResult)
	}
	if elapsed > 30*time.Second {
		t.Fatalf("grep took %s on 3000 files", elapsed)
	}
	if !strings.Contains(grepResult.Content, "file2500.go") {
		t.Fatalf("grep missed the match: %q", grepResult.Content[:min(len(grepResult.Content), 300)])
	}
}

// min is the smaller of two ints.
func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
