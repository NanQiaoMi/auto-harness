package session

import (
	"bytes"
	"encoding/json"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/llm"
)

// legacyV1File builds the v1 transcript every pre-tree harness wrote: a
// meta record followed by the messages, all keyed by "kind".
func legacyV1File(id string) []byte {
	meta, _ := json.Marshal(map[string]any{
		"kind": "meta",
		"at":   "2026-01-01T12:00:00Z",
		"meta": map[string]any{
			"id":         id,
			"created_at": "2026-01-01T12:00:00Z",
			"model":      "legacy-model",
		},
	})
	first, _ := json.Marshal(map[string]any{
		"kind":    "message",
		"at":      "2026-01-01T12:00:01Z",
		"message": map[string]any{"role": "user", "content": "first"},
	})
	second, _ := json.Marshal(map[string]any{
		"kind":    "message",
		"at":      "2026-01-01T12:00:02Z",
		"message": map[string]any{"role": "assistant", "content": "second"},
	})
	var buf bytes.Buffer
	for _, rec := range [][]byte{meta, first, second} {
		buf.Write(rec)
		buf.WriteByte('\n')
	}
	return buf.Bytes()
}

// v1HeaderLine is the header a versioned v1 writer emitted.
func v1HeaderLine(id string) []byte {
	return []byte(`{"type":"session","version":1,"id":"` + id + `","timestamp":"2026-01-01T12:00:00Z"}` + "\n")
}

// headerVersion returns the format version the file's header declares.
func headerVersion(t *testing.T, path string) int {
	t.Helper()
	line, _, _ := strings.Cut(string(readSessionFixture(t, path)), "\n")
	var h Header
	if err := json.Unmarshal([]byte(line), &h); err != nil {
		t.Fatalf("header: %v", err)
	}
	if h.Type != "session" {
		t.Fatalf("first line is not a header: %s", line)
	}
	return h.Version
}

// TestLegacyV1SessionMigratesOnFirstAppend is the regression that used to
// break every v1 session: Append wrote a tree entry onto the end of a
// v1 file, so the next Load failed with "entry before header". The file
// must be rewritten as a tree before that first write, with the v1 bytes
// kept in a backup, and the messages must survive in order.
func TestLegacyV1SessionMigratesOnFirstAppend(t *testing.T) {
	dir := t.TempDir()
	id := "20260101-120000.000000010"
	original := legacyV1File(id)
	path := writeSessionFixture(t, dir, id, string(original))

	s, err := Load(dir, id)
	if err != nil {
		t.Fatalf("load v1: %v", err)
	}
	if len(s.Messages) != 2 {
		t.Fatalf("loaded messages = %d, want 2", len(s.Messages))
	}
	// Load stays a reader: nothing is rewritten until the first append.
	if got := readSessionFixture(t, path); !bytes.Equal(got, original) {
		t.Fatalf("Load rewrote the v1 file:\n%s", got)
	}

	if err := s.Append(llm.Message{Role: llm.RoleUser, Content: "third"}); err != nil {
		t.Fatalf("append to a v1 session: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	reloaded, err := Load(dir, id)
	if err != nil {
		t.Fatalf("load after migration: %v", err)
	}
	defer reloaded.Close()
	if len(reloaded.Messages) != 3 {
		t.Fatalf("messages after migration = %d, want 3: %+v", len(reloaded.Messages), reloaded.Messages)
	}
	for i, want := range []string{"first", "second", "third"} {
		if got := reloaded.Messages[i].Content; got != want {
			t.Fatalf("message %d = %q, want %q", i, got, want)
		}
	}
	if reloaded.Meta.Model != "legacy-model" {
		t.Fatalf("model = %q, want legacy-model", reloaded.Meta.Model)
	}

	// The migration keeps the v1 bytes as they were, and the file on
	// disk is a tree-format transcript now.
	if backup := readSessionFixture(t, path+".v1.bak"); !bytes.Equal(backup, original) {
		t.Fatalf("backup does not match the v1 original:\n%s", backup)
	}
	if version := headerVersion(t, path); version != VersionTree {
		t.Fatalf("header version = %d, want %d", version, VersionTree)
	}
	// The session list reads the migrated file: the model and the message
	// count survive, and the .v1.bak sibling is not mistaken for a session.
	list, err := List(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("listed sessions = %d, want 1: %+v", len(list), list)
	}
	if list[0].Messages != 3 || list[0].Model != "legacy-model" {
		t.Fatalf("listing after migration = %+v", list[0])
	}
}

// TestLegacyHeaderSessionMigratesOnFirstAppend covers the versioned v1
// shape: a version 1 header followed by the same kind-keyed records.
func TestLegacyHeaderSessionMigratesOnFirstAppend(t *testing.T) {
	dir := t.TempDir()
	id := "20260101-120000.000000011"
	original := append(v1HeaderLine(id), legacyV1File(id)...)
	path := writeSessionFixture(t, dir, id, string(original))

	s, err := Load(dir, id)
	if err != nil {
		t.Fatalf("load v1 with header: %v", err)
	}
	if len(s.Messages) != 2 {
		t.Fatalf("loaded messages = %d, want 2", len(s.Messages))
	}
	if got := readSessionFixture(t, path); !bytes.Equal(got, original) {
		t.Fatalf("Load rewrote the versioned v1 file:\n%s", got)
	}

	if err := s.Append(llm.Message{Role: llm.RoleAssistant, Content: "third"}); err != nil {
		t.Fatalf("append to a versioned v1 session: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Load(dir, id)
	if err != nil {
		t.Fatalf("load after migration: %v", err)
	}
	defer reloaded.Close()
	if len(reloaded.Messages) != 3 {
		t.Fatalf("messages after migration = %d, want 3", len(reloaded.Messages))
	}
	for i, want := range []string{"first", "second", "third"} {
		if got := reloaded.Messages[i].Content; got != want {
			t.Fatalf("message %d = %q, want %q", i, got, want)
		}
	}
	if reloaded.Messages[2].Role != llm.RoleAssistant {
		t.Fatalf("appended role = %q, want %q", reloaded.Messages[2].Role, llm.RoleAssistant)
	}

	if backup := readSessionFixture(t, path+".v1.bak"); !bytes.Equal(backup, original) {
		t.Fatalf("backup does not match the versioned v1 original:\n%s", backup)
	}
	if version := headerVersion(t, path); version != VersionTree {
		t.Fatalf("header version = %d, want %d", version, VersionTree)
	}
}

// TestLegacyMigrationFailureKeepsTheFile makes the rewrite impossible (no
// write permission on the directory) and checks the two promises of the
// failure path: the v1 file is byte-for-byte unchanged and the append
// reports why instead of writing a mixed-format transcript.
func TestLegacyMigrationFailureKeepsTheFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a directory's read-only attribute does not stop file creation on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("a read-only directory does not stop root")
	}
	dir := t.TempDir()
	id := "20260101-120000.000000012"
	original := legacyV1File(id)
	path := writeSessionFixture(t, dir, id, string(original))

	s, err := Load(dir, id)
	if err != nil {
		t.Fatalf("load v1: %v", err)
	}
	defer s.Close()

	// The rewrite has to create a backup and a temporary file next to
	// the session; without write permission it cannot even start.
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })

	err = s.Append(llm.Message{Role: llm.RoleUser, Content: "third"})
	if err == nil {
		t.Fatal("append succeeded although the v1 file could not be migrated")
	}
	if !strings.Contains(err.Error(), "v1 transcript was not migrated") {
		t.Fatalf("error does not explain the failed migration: %v", err)
	}
	if got := readSessionFixture(t, path); !bytes.Equal(got, original) {
		t.Fatalf("a failed migration changed the session file:\n%s", got)
	}
	if _, statErr := os.Stat(path + ".v1.bak"); statErr == nil {
		t.Fatal("a failed migration left a backup behind")
	}
	// The session stays readable but read-only: the next write reports
	// the same failure instead of touching the file.
	if len(s.Messages) != 2 {
		t.Fatalf("messages after a failed migration = %d, want 2", len(s.Messages))
	}
	if err := s.Append(llm.Message{Role: llm.RoleUser, Content: "fourth"}); err == nil {
		t.Fatal("the second append did not report the failure")
	}
	if got := readSessionFixture(t, path); !bytes.Equal(got, original) {
		t.Fatal("the session file changed on the second append")
	}
}
