package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/executor"
)

// TestCodingToolsEndToEnd registers the suite like runtime does and
// drives one small repository through search, map and patch.
func TestCodingToolsEndToEnd(t *testing.T) {
	root := t.TempDir()
	ex := executor.NewLocal(root)
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pkg", "a.go"), []byte("package pkg\n\nfunc Hello() string { return \"hi\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := NewRegistry()
	for _, tool := range []*Tool{
		NewReadToolWithExecutor(ex, root),
		NewGrepTool(ex, root),
		NewRepoMapTool(ex, root),
		NewApplyPatchTool(ex, root),
	} {
		if err := reg.Register(tool); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"read", "grep", "repo_map", "apply_patch"} {
		if _, ok := reg.Get(name); !ok {
			t.Fatalf("%s was not registered", name)
		}
	}

	grepTool, _ := reg.Get("grep")
	found := executeTool(t, grepTool, `{"pattern":"func Hello"}`)
	if found.IsError || !strings.Contains(found.Content, filepath.FromSlash("pkg/a.go")+":3:func Hello()") {
		t.Fatalf("grep = %+v", found)
	}

	mapTool, _ := reg.Get("repo_map")
	mapped := executeTool(t, mapTool, `{}`)
	if mapped.IsError || !strings.Contains(mapped.Content, "pkg/a.go: Hello") {
		t.Fatalf("repo_map = %+v", mapped)
	}

	patch := `--- a/pkg/a.go
+++ b/pkg/a.go
@@ -1,3 +1,4 @@
 package pkg

-func Hello() string { return "hi" }
+func Hello() string { return "hello world" }
+func Extra() {}
--- /dev/null
+++ b/docs/note.md
@@ -0,0 +1,1 @@
+updated
`
	patchTool, _ := reg.Get("apply_patch")
	applied := executeTool(t, patchTool, `{"patch":`+marshalJSON(patch)+`}`)
	if applied.IsError {
		t.Fatalf("apply_patch = %+v", applied)
	}
	if !strings.Contains(applied.Content, "2 file(s)") {
		t.Fatalf("summary = %q", applied.Content)
	}

	readTool, _ := reg.Get("read")
	read := executeTool(t, readTool, `{"path":"pkg/a.go"}`)
	if read.IsError || !strings.Contains(read.Content, "hello world") || !strings.Contains(read.Content, "func Extra") {
		t.Fatalf("read = %+v", read)
	}
	created, err := os.ReadFile(filepath.Join(root, "docs", "note.md"))
	if err != nil || string(created) != "updated\n" {
		t.Fatalf("created file = %q, %v", created, err)
	}
}
