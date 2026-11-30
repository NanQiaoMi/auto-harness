package tools

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/executor"
)

func marshalJSON(value string) string {
	data, _ := json.Marshal(value)
	return string(data)
}

func patchTestTool(t *testing.T) (*Tool, string) {
	t.Helper()
	root := t.TempDir()
	return NewApplyPatchTool(executor.NewLocal(root), root), root
}

func writePatchTestFile(t *testing.T, root, name, content string) {
	t.Helper()
	file := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readPatchTestFile(t *testing.T, root, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestApplyPatchModifyCreateDelete(t *testing.T) {
	tool, root := patchTestTool(t)
	writePatchTestFile(t, root, "a.txt", "one\ntwo\nthree\n")
	writePatchTestFile(t, root, "old.txt", "gone\n")

	patch := `diff --git a/a.txt b/a.txt
index 1111111..2222222 100644
--- a/a.txt
+++ b/a.txt
@@ -1,3 +1,3 @@
 one
-two
+two changed
 three
--- /dev/null
+++ b/new.txt
@@ -0,0 +1,2 @@
+hello
+world
--- a/old.txt
+++ /dev/null
@@ -1,1 +0,0 @@
-gone
`
	res := executeTool(t, tool, `{"patch":`+marshalJSON(patch)+`}`)
	if res.IsError {
		t.Fatalf("apply_patch = %+v", res)
	}
	if !strings.Contains(res.Content, "3 file(s)") ||
		!strings.Contains(res.Content, "M a.txt (+1 -1)") ||
		!strings.Contains(res.Content, "A new.txt (+2)") ||
		!strings.Contains(res.Content, "D old.txt") {
		t.Fatalf("summary = %q", res.Content)
	}
	if got := readPatchTestFile(t, root, "a.txt"); got != "one\ntwo changed\nthree\n" {
		t.Fatalf("a.txt = %q", got)
	}
	if got := readPatchTestFile(t, root, "new.txt"); got != "hello\nworld\n" {
		t.Fatalf("new.txt = %q", got)
	}
	if _, err := os.Stat(filepath.Join(root, "old.txt")); !os.IsNotExist(err) {
		t.Fatalf("old.txt still exists: %v", err)
	}
}

func TestApplyPatchConflictWritesNothing(t *testing.T) {
	tool, root := patchTestTool(t)
	writePatchTestFile(t, root, "a.txt", "alpha\n")
	writePatchTestFile(t, root, "b.txt", "beta\n")

	patch := `--- a/a.txt
+++ b/a.txt
@@ -1,1 +1,1 @@
-alpha
+ALPHA
--- a/b.txt
+++ b/b.txt
@@ -1,1 +1,1 @@
-wrong
+BETA
`
	res := executeTool(t, tool, `{"patch":`+marshalJSON(patch)+`}`)
	if !res.IsError || !strings.Contains(res.Content, "b.txt") || !strings.Contains(res.Content, "nothing was written") {
		t.Fatalf("conflict result = %+v", res)
	}
	if got := readPatchTestFile(t, root, "a.txt"); got != "alpha\n" {
		t.Fatalf("a.txt was written before validation: %q", got)
	}
	if got := readPatchTestFile(t, root, "b.txt"); got != "beta\n" {
		t.Fatalf("b.txt changed: %q", got)
	}
}

func TestApplyPatchFindsShiftedHunk(t *testing.T) {
	tool, root := patchTestTool(t)
	var b strings.Builder
	for i := 1; i <= 300; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	writePatchTestFile(t, root, "big.txt", b.String())

	// The hunk claims line 250 but the content is at line 200.
	patch := `--- a/big.txt
+++ b/big.txt
@@ -250,1 +250,1 @@
-line 200
+line two hundred
`
	res := executeTool(t, tool, `{"patch":`+marshalJSON(patch)+`}`)
	if res.IsError {
		t.Fatalf("shifted hunk = %+v", res)
	}
	got := readPatchTestFile(t, root, "big.txt")
	if !strings.Contains(got, "line two hundred\n") || strings.Contains(got, "line 200\n") {
		t.Fatalf("shifted hunk did not apply")
	}

	far := `--- a/big.txt
+++ b/big.txt
@@ -1,1 +1,1 @@
-line 300
+last
`
	farRes := executeTool(t, tool, `{"patch":`+marshalJSON(far)+`}`)
	if !farRes.IsError || !strings.Contains(farRes.Content, "does not match") {
		t.Fatalf("distant hunk = %+v", farRes)
	}
}

func TestApplyPatchRejectsAmbiguousContext(t *testing.T) {
	tool, root := patchTestTool(t)
	writePatchTestFile(t, root, "dup.txt", "same\nsame\n")
	patch := `--- a/dup.txt
+++ b/dup.txt
@@ -3,1 +3,1 @@
-same
+changed
`
	res := executeTool(t, tool, `{"patch":`+marshalJSON(patch)+`}`)
	if !res.IsError || !strings.Contains(res.Content, "add more context") {
		t.Fatalf("ambiguous hunk = %+v", res)
	}
	if got := readPatchTestFile(t, root, "dup.txt"); got != "same\nsame\n" {
		t.Fatalf("file changed on ambiguity: %q", got)
	}
}

func TestApplyPatchPreservesCRLF(t *testing.T) {
	tool, root := patchTestTool(t)
	writePatchTestFile(t, root, "crlf.txt", "one\r\ntwo\r\nthree\r\n")
	patch := `--- a/crlf.txt
+++ b/crlf.txt
@@ -1,3 +1,3 @@
 one
-two
+two!
 three
`
	res := executeTool(t, tool, `{"patch":`+marshalJSON(patch)+`}`)
	if res.IsError {
		t.Fatalf("crlf patch = %+v", res)
	}
	if got := readPatchTestFile(t, root, "crlf.txt"); got != "one\r\ntwo!\r\nthree\r\n" {
		t.Fatalf("CRLF style was not preserved: %q", got)
	}
}

func TestApplyPatchNoNewlineAtEnd(t *testing.T) {
	tool, root := patchTestTool(t)
	writePatchTestFile(t, root, "n.txt", "a\nb")
	patch := `--- a/n.txt
+++ b/n.txt
@@ -1,2 +1,2 @@
 a
-b
\ No newline at end of file
+c
\ No newline at end of file
`
	res := executeTool(t, tool, `{"patch":`+marshalJSON(patch)+`}`)
	if res.IsError {
		t.Fatalf("no-newline patch = %+v", res)
	}
	if got := readPatchTestFile(t, root, "n.txt"); got != "a\nc" {
		t.Fatalf("trailing newline changed: %q", got)
	}
}

func TestApplyPatchRejectsBadPaths(t *testing.T) {
	tool, root := patchTestTool(t)

	protected := `--- a/.env
+++ b/.env
@@ -1,1 +1,1 @@
-SECRET=old
+SECRET=new
`
	res := executeTool(t, tool, `{"patch":`+marshalJSON(protected)+`}`)
	if !res.IsError || !strings.Contains(res.Content, "protected path") {
		t.Fatalf("protected path = %+v", res)
	}

	outside := `--- /dev/null
+++ b/../escape.txt
@@ -0,0 +1,1 @@
+bad
`
	outsideRes := executeTool(t, tool, `{"patch":`+marshalJSON(outside)+`}`)
	if !outsideRes.IsError || !strings.Contains(outsideRes.Content, "outside") {
		t.Fatalf("outside path = %+v", outsideRes)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "escape.txt")); !os.IsNotExist(err) {
		t.Fatal("a file escaped the workspace")
	}
}

func TestApplyPatchRejectsDuplicateAndBadCounts(t *testing.T) {
	tool, root := patchTestTool(t)
	writePatchTestFile(t, root, "a.txt", "x\n")

	duplicate := `--- a/a.txt
+++ b/a.txt
@@ -1,1 +1,1 @@
-x
+y
--- a/a.txt
+++ b/a.txt
@@ -1,1 +1,1 @@
-y
+z
`
	res := executeTool(t, tool, `{"patch":`+marshalJSON(duplicate)+`}`)
	if !res.IsError || !strings.Contains(res.Content, "more than once") {
		t.Fatalf("duplicate = %+v", res)
	}

	bad := `--- a/a.txt
+++ b/a.txt
@@ -1,2 +1,1 @@
-x
+y
`
	badRes := executeTool(t, tool, `{"patch":`+marshalJSON(bad)+`}`)
	if !badRes.IsError || !strings.Contains(badRes.Content, "hunk header says") {
		t.Fatalf("bad counts = %+v", badRes)
	}

	exists := `--- /dev/null
+++ b/a.txt
@@ -0,0 +1,1 @@
+new
`
	existsRes := executeTool(t, tool, `{"patch":`+marshalJSON(exists)+`}`)
	if !existsRes.IsError || !strings.Contains(existsRes.Content, "already exists") {
		t.Fatalf("create over existing = %+v", existsRes)
	}
}
