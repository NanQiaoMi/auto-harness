package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/executor"
)

// newTestRepoMap builds the tool with backend probes already settled.
// probeOnce is marked done so a host ctags/ripgrep never changes the
// path under test.
func newTestRepoMap(t *testing.T, root string, ctags, ripgrep bool) *Tool {
	t.Helper()
	ex := executor.NewLocal(root)
	r := &repoMapRunner{
		ex:          ex,
		root:        root,
		cache:       map[string][]string{},
		haveCtags:   ctags,
		haveRipgrep: ripgrep,
	}
	r.probeOnce.Do(func() {})
	tool := r.build()
	tool.ResetRetained = r.reset
	return tool
}

func testRepoTree(t *testing.T) string {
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
	write("README.md", "# Demo\n")
	write("go.mod", "module example.com/demo\n")
	write("cmd/app/main.go", "package main\n\nfunc main() {}\n")
	write("pkg/a.go", "package pkg\n\ntype Config struct{}\n\nfunc Alpha() {}\n\nfunc (c *Config) Beta() {}\n")
	write("pkg/b.go", "package pkg\n")
	write("node_modules/noise.js", "function Noise() {}\n")
	write(".git/config", "not a file to map\n")
	return root
}

func TestRepoMapRegexFallback(t *testing.T) {
	root := testRepoTree(t)
	tool := newTestRepoMap(t, root, false, false)

	res := executeTool(t, tool, `{}`)
	if res.IsError {
		t.Fatalf("repo_map = %+v", res)
	}
	for _, want := range []string{
		"Repository map:",
		"README.md",
		"go.mod",
		"cmd/app/main.go: main",
		"pkg/a.go: Config,",
		"Alpha",
		"Beta",
	} {
		if !strings.Contains(res.Content, want) {
			t.Fatalf("missing %q in:\n%s", want, res.Content)
		}
	}
	if strings.Contains(res.Content, "node_modules") || strings.Contains(res.Content, ".git/") {
		t.Fatalf("ignored directory leaked into the map:\n%s", res.Content)
	}
	// Entry points sort before the rest.
	if strings.Index(res.Content, "cmd/app/main.go") > strings.Index(res.Content, "pkg/a.go") {
		t.Fatalf("entry point was not ranked first:\n%s", res.Content)
	}
}

func TestRepoMapPathAndBudget(t *testing.T) {
	root := testRepoTree(t)
	tool := newTestRepoMap(t, root, false, false)

	scoped := executeTool(t, tool, `{"path":"pkg"}`)
	if scoped.IsError {
		t.Fatalf("repo_map = %+v", scoped)
	}
	if !strings.Contains(scoped.Content, "pkg/a.go") || strings.Contains(scoped.Content, "cmd/app") {
		t.Fatalf("path filter = %q", scoped.Content)
	}

	if err := os.MkdirAll(filepath.Join(root, "pkg", "bulk"), 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 300; i++ {
		name := filepath.Join("pkg", "bulk", fmt.Sprintf("bulk_file_%03d.go", i))
		if err := os.WriteFile(filepath.Join(root, name), []byte("package bulk\n\nfunc F() {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	limited := executeTool(t, tool, `{"max_tokens":500}`)
	if !strings.Contains(limited.Content, "omitted by the token budget") {
		t.Fatalf("budget note missing:\n%s", limited.Content)
	}
}

func TestRepoMapCtagsBackend(t *testing.T) {
	requirePOSIXShell(t, "ctags")
	root := testRepoTree(t)
	installFakeBinary(t, "ctags", `#!/bin/sh
cat <<'EOF'
{"_type":"tag","name":"CtTag","path":"pkg/a.go","kind":"function","line":3}
{"_type":"tag","name":"Outside","path":"../outside.go","kind":"function","line":1}
{"_type":"tag","name":"PackageTag","path":"pkg/a.go","kind":"package","line":1}
EOF
`)
	tool := newTestRepoMap(t, root, true, false)
	res := executeTool(t, tool, `{}`)
	if res.IsError {
		t.Fatalf("repo_map = %+v", res)
	}
	if !strings.Contains(res.Content, "pkg/a.go: CtTag") {
		t.Fatalf("ctags symbol missing:\n%s", res.Content)
	}
	if strings.Contains(res.Content, "Outside") || strings.Contains(res.Content, "PackageTag") {
		t.Fatalf("ctags filtering failed:\n%s", res.Content)
	}
}

func TestRepoMapRipgrepBackend(t *testing.T) {
	requirePOSIXShell(t, "rg")
	root := testRepoTree(t)
	installFakeBinary(t, "rg", `#!/bin/sh
cat <<'EOF'
pkg/a.go:3:func Alpha() {}
pkg/a.go:4:func (c *Config) Beta() {}
root.go:1:func Outside() {}
EOF
`)
	tool := newTestRepoMap(t, root, false, true)
	res := executeTool(t, tool, `{}`)
	if res.IsError {
		t.Fatalf("repo_map = %+v", res)
	}
	if !strings.Contains(res.Content, "pkg/a.go: Alpha, Beta") {
		t.Fatalf("rg symbols missing or duplicated:\n%s", res.Content)
	}
	if strings.Contains(res.Content, "Outside") {
		t.Fatalf("rg result outside the file list leaked in:\n%s", res.Content)
	}
}

func TestRepoMapResetRetainedClearsCache(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "a.go")
	if err := os.WriteFile(file, []byte("package a\n\nfunc Alpha() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tool := newTestRepoMap(t, root, false, false)
	if res := executeTool(t, tool, `{}`); !strings.Contains(res.Content, "Alpha") {
		t.Fatalf("initial map = %q", res.Content)
	}
	if err := os.WriteFile(file, []byte("package a\n\nfunc Gamma() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stale := executeTool(t, tool, `{}`)
	if !strings.Contains(stale.Content, "Alpha") {
		t.Fatalf("symbols were not cached: %q", stale.Content)
	}
	if tool.ResetRetained == nil {
		t.Fatal("ResetRetained is not wired")
	}
	tool.ResetRetained()
	fresh := executeTool(t, tool, `{}`)
	if !strings.Contains(fresh.Content, "Gamma") || strings.Contains(fresh.Content, "Alpha") {
		t.Fatalf("cache survived ResetRetained: %q", fresh.Content)
	}
}
