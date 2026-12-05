package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/executor"
)

func testGrepWorkspace(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write := func(name, content string) {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a.go", "package a\n\nfunc Alpha() {}\n\n// AlphaDocs describes it.\n")
	write("sub/b.go", "package b\n\nfunc Beta() {}\n")
	write("notes.md", "Alpha and beta are mentioned here.\nALPHA in caps.\n")
	write("node_modules/noise.js", "const Alpha = 1\n")
	write("data.bin", "\x00Alpha\x00")
	return root
}

func TestGrepGoFallback(t *testing.T) {
	root := testGrepWorkspace(t)
	tool := newGrepTool(executor.NewLocal(root), root, "go")

	res := executeTool(t, tool, `{"pattern":"Alpha"}`)
	if res.IsError {
		t.Fatalf("grep = %+v", res)
	}
	if !strings.Contains(res.Content, "a.go:3:func Alpha() {}") ||
		!strings.Contains(res.Content, "notes.md:1:") {
		t.Fatalf("missing matches: %q", res.Content)
	}
	if beta := executeTool(t, tool, `{"pattern":"Beta"}`); !strings.Contains(beta.Content, filepath.FromSlash("sub/b.go")+":3:func Beta() {}") {
		t.Fatalf("subdirectory search missed the file: %q", beta.Content)
	}
	if strings.Contains(res.Content, "node_modules") || strings.Contains(res.Content, "data.bin") {
		t.Fatalf("ignored or binary content was searched: %q", res.Content)
	}

	insensitive := executeTool(t, tool, `{"pattern":"alpha","ignore_case":true}`)
	if !strings.Contains(insensitive.Content, "ALPHA in caps.") {
		t.Fatalf("case-insensitive search missed the line: %q", insensitive.Content)
	}

	globbed := executeTool(t, tool, `{"pattern":"Alpha","glob":"*.md"}`)
	if strings.Contains(globbed.Content, "a.go") || !strings.Contains(globbed.Content, "notes.md") {
		t.Fatalf("glob = %q", globbed.Content)
	}

	noMatch := executeTool(t, tool, `{"pattern":"zzz"}`)
	if noMatch.IsError || !strings.Contains(noMatch.Content, "No matches") {
		t.Fatalf("no-match result = %+v", noMatch)
	}

	bad := executeTool(t, tool, `{"pattern":"("}`)
	if !bad.IsError {
		t.Fatal("an invalid pattern was accepted")
	}
}

func TestGrepGoFallbackContextAndLimit(t *testing.T) {
	root := t.TempDir()
	var b strings.Builder
	b.WriteString("line one\nline two Alpha\nline three\nline four\nline five\nline six\nline seven\nline eight Alpha\nline nine\n")
	if err := os.WriteFile(filepath.Join(root, "x.txt"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	tool := newGrepTool(executor.NewLocal(root), root, "go")

	res := executeTool(t, tool, `{"pattern":"Alpha","context":1}`)
	for _, want := range []string{"x.txt:2:line two Alpha", "x.txt-1-line one", "x.txt-3-line three",
		"x.txt:8:line eight Alpha", "x.txt-7-line seven", "x.txt-9-line nine"} {
		if !strings.Contains(res.Content, want) {
			t.Fatalf("missing %q in %q", want, res.Content)
		}
	}
	if !strings.Contains(res.Content, "--") {
		t.Fatalf("no block separator between distant matches: %q", res.Content)
	}

	limited := executeTool(t, tool, `{"pattern":"Alpha","max_matches":1}`)
	if !strings.Contains(limited.Content, "more than 1 matches") {
		t.Fatalf("limit note missing: %q", limited.Content)
	}
	if strings.Count(limited.Content, "Alpha") != 1 {
		t.Fatalf("limit did not apply: %q", limited.Content)
	}
}

func TestGrepRipgrepJSON(t *testing.T) {
	requirePOSIXShell(t, "rg")
	root := testGrepWorkspace(t)
	installFakeBinary(t, "rg", `#!/bin/sh
cat <<'EOF'
{"type":"begin","data":{"path":{"text":"a.go"}}}
{"type":"match","data":{"path":{"text":"a.go"},"lines":{"text":"func Alpha() {}\n"},"line_number":3,"submatches":[]}}
{"type":"context","data":{"path":{"text":"a.go"},"lines":{"text":"// AlphaDocs describes it.\n"},"line_number":4,"submatches":[]}}
{"type":"end","data":{"path":{"text":"a.go"},"binary_offset":null}}
EOF
`)
	tool := newGrepTool(executor.NewLocal(root), root, "rg")
	res := executeTool(t, tool, `{"pattern":"Alpha","context":1}`)
	if res.IsError {
		t.Fatalf("grep = %+v", res)
	}
	if !strings.Contains(res.Content, "a.go:3:func Alpha() {}") ||
		!strings.Contains(res.Content, "a.go-4-// AlphaDocs") {
		t.Fatalf("rg output = %q", res.Content)
	}
}

func TestGrepTextBackend(t *testing.T) {
	requirePOSIXShell(t, "grep")
	root := testGrepWorkspace(t)
	installFakeBinary(t, "grep", `#!/bin/sh
cat <<'EOF'
a.go:3:func Alpha() {}
a.go-4-// AlphaDocs describes it.
--
notes.md:1:Alpha and beta are mentioned here.
EOF
`)
	tool := newGrepTool(executor.NewLocal(root), root, "grep")
	res := executeTool(t, tool, `{"pattern":"Alpha","context":1}`)
	if res.IsError {
		t.Fatalf("grep = %+v", res)
	}
	if !strings.Contains(res.Content, "a.go:3:func Alpha() {}") ||
		!strings.Contains(res.Content, "notes.md:1:Alpha and beta") {
		t.Fatalf("grep output = %q", res.Content)
	}
	if !strings.Contains(res.Content, "a.go-4-// AlphaDocs") {
		t.Fatalf("context line was not parsed: %q", res.Content)
	}
}

func TestGrepUnavailableBackend(t *testing.T) {
	root := testGrepWorkspace(t)
	// No forced backend and no rg on PATH: the local fallback is Go,
	// so a missing container backend is simulated by forcing an empty
	// kind through an executor that reports Docker.
	tool := newGrepTool(&dockerLikeExecutor{}, root, "")
	res := executeTool(t, tool, `{"pattern":"Alpha"}`)
	if !res.IsError || !strings.Contains(res.Content, "ripgrep") {
		t.Fatalf("missing backend = %+v", res)
	}
}

func installFakeBinary(t *testing.T, name, script string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// dockerLikeExecutor has no ArgvRunner, so grep cannot fall back to a
// host walk under it.
type dockerLikeExecutor struct{}

func (d *dockerLikeExecutor) Name() string      { return executor.BackendDocker }
func (d *dockerLikeExecutor) Workspace() string { return "/workspace" }
func (d *dockerLikeExecutor) Run(ctx context.Context, req executor.Command) (executor.Result, error) {
	return executor.Result{}, nil
}
func (d *dockerLikeExecutor) ReadFile(ctx context.Context, path string) ([]byte, error) {
	return nil, os.ErrNotExist
}
func (d *dockerLikeExecutor) WriteFile(ctx context.Context, path string, data []byte, mode os.FileMode) error {
	return nil
}
func (d *dockerLikeExecutor) Stat(ctx context.Context, path string) (executor.FileInfo, error) {
	return executor.FileInfo{}, os.ErrNotExist
}
func (d *dockerLikeExecutor) Close() error { return nil }
