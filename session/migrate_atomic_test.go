package session

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/llm"
)

// TestLegacyMigrationRenameFailureKeepsTheFile injects a failure in the
// last step of the rewrite. Rename is the only step that replaces the
// session file, so a failure there must leave the v1 bytes untouched, the
// temporary file removed, the v1 backup in place, and the append
// reporting the cause.
func TestLegacyMigrationRenameFailureKeepsTheFile(t *testing.T) {
	dir := t.TempDir()
	id := "20260101-120000.000000013"
	original := legacyV1File(id)
	path := writeSessionFixture(t, dir, id, string(original))

	s, err := Load(dir, id)
	if err != nil {
		t.Fatalf("load v1: %v", err)
	}
	defer s.Close()

	restore := renameFile
	renameFile = func(oldpath, newpath string) error {
		if newpath != path {
			t.Fatalf("rename target = %q, want %q", newpath, path)
		}
		return errors.New("injected rename failure")
	}
	t.Cleanup(func() { renameFile = restore })

	err = s.Append(llm.Message{Role: llm.RoleUser, Content: "third"})
	if err == nil {
		t.Fatal("append succeeded although the rewrite could not replace the file")
	}
	if !strings.Contains(err.Error(), "injected rename failure") {
		t.Fatalf("error does not carry the cause: %v", err)
	}
	if !strings.Contains(err.Error(), ".v1.bak") {
		t.Fatalf("error does not say where the v1 copy went: %v", err)
	}
	if got := readSessionFixture(t, path); !bytes.Equal(got, original) {
		t.Fatalf("a failed rename changed the session file:\n%s", got)
	}
	if backup := readSessionFixture(t, path+".v1.bak"); !bytes.Equal(backup, original) {
		t.Fatalf("the v1 backup does not match the original:\n%s", backup)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, ent := range entries {
		if strings.Contains(ent.Name(), ".migrate-") {
			t.Fatalf("a failed rewrite left a temporary file behind: %s", ent.Name())
		}
	}

	// With rename working again, a fresh load migrates and appends.
	renameFile = restore
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Load(dir, id)
	if err != nil {
		t.Fatalf("load after a failed rewrite: %v", err)
	}
	defer reloaded.Close()
	if err := reloaded.Append(llm.Message{Role: llm.RoleAssistant, Content: "fourth"}); err != nil {
		t.Fatalf("append after the cause was removed: %v", err)
	}
	if err := reloaded.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := Load(dir, id)
	if err != nil {
		t.Fatalf("load after the second migration: %v", err)
	}
	defer again.Close()
	if len(again.Messages) != 3 {
		t.Fatalf("messages = %d, want 3", len(again.Messages))
	}
	for i, want := range []string{"first", "second", "fourth"} {
		if got := again.Messages[i].Content; got != want {
			t.Fatalf("message %d = %q, want %q", i, got, want)
		}
	}
}

// TestLegacySessionMigratesBeforeOtherWrites covers the write paths that
// are not Append: renaming a resumed v1 session has to rewrite the file
// first, not append a tree entry to the v1 records.
func TestLegacySessionMigratesBeforeOtherWrites(t *testing.T) {
	dir := t.TempDir()
	id := "20260101-120000.000000014"
	original := legacyV1File(id)
	path := writeSessionFixture(t, dir, id, string(original))

	s, err := Load(dir, id)
	if err != nil {
		t.Fatalf("load v1: %v", err)
	}
	if err := s.SetName("renamed"); err != nil {
		t.Fatalf("set name on a v1 session: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if backup := readSessionFixture(t, path+".v1.bak"); !bytes.Equal(backup, original) {
		t.Fatalf("the v1 backup does not match the original:\n%s", backup)
	}

	reloaded, err := Load(dir, id)
	if err != nil {
		t.Fatalf("load after renaming a v1 session: %v", err)
	}
	defer reloaded.Close()
	if reloaded.Meta.Name != "renamed" {
		t.Fatalf("name = %q, want renamed", reloaded.Meta.Name)
	}
	if len(reloaded.Messages) != 2 {
		t.Fatalf("messages = %d, want 2", len(reloaded.Messages))
	}
}
