package session

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeSessionFixture writes a JSONL session file and returns its path.
func writeSessionFixture(t *testing.T, dir, id, content string) string {
	t.Helper()
	path := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// readSessionFixture returns the file's bytes.
func readSessionFixture(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestLoadRejectsNewerSessionVersion checks that a transcript written by
// a newer harness is refused instead of being read with rules that do
// not match it. The file must stay byte-for-byte untouched.
func TestLoadRejectsNewerSessionVersion(t *testing.T) {
	dir := t.TempDir()
	id := "20260101-000000.000000002"
	content := `{"type":"session","version":3,"id":"` + id + `","timestamp":"2026-01-01T00:00:00Z"}` + "\n" +
		`{"type":"message","id":"m1","parentId":"","timestamp":"2026-01-01T00:00:01Z","message":{"role":"user","content":"future"}}` + "\n"
	path := writeSessionFixture(t, dir, id, content)
	before := readSessionFixture(t, path)

	_, err := Load(dir, id)
	if err == nil {
		t.Fatal("load accepted a newer session version")
	}
	if !strings.Contains(err.Error(), "this session is from a newer harness") {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(err.Error(), "version 3") {
		t.Fatalf("err does not name the version: %v", err)
	}
	after := readSessionFixture(t, path)
	if !bytes.Equal(before, after) {
		t.Fatal("a refused session file was rewritten")
	}
}

// TestLoadInvalidSessionVersion covers a nonsense version, which is an
// error rather than a silent fallback to the current reader.
func TestLoadInvalidSessionVersion(t *testing.T) {
	dir := t.TempDir()
	id := "20260101-000000.000000003"
	content := `{"type":"session","version":-2,"id":"` + id + `","timestamp":"2026-01-01T00:00:00Z"}` + "\n"
	path := writeSessionFixture(t, dir, id, content)
	before := readSessionFixture(t, path)

	_, err := Load(dir, id)
	if err == nil || !strings.Contains(err.Error(), "not valid") {
		t.Fatalf("err = %v", err)
	}
	if after := readSessionFixture(t, path); !bytes.Equal(before, after) {
		t.Fatal("an invalid session file was rewritten")
	}
}

// TestLoadSessionVersionFormats covers the three accepted shapes: an
// explicit current version, no version key at all, and a declared
// version 1 header over the legacy linear records. Every one loads into
// the current in-memory format and leaves the file alone.
func TestLoadSessionVersionFormats(t *testing.T) {
	cases := []struct {
		name     string
		content  string
		messages int
		model    string
	}{
		{
			name: "explicit current version",
			content: `{"type":"session","version":2,"id":"s1","timestamp":"2026-01-01T00:00:00Z"}` + "\n" +
				`{"type":"message","id":"m1","parentId":"","timestamp":"2026-01-01T00:00:01Z","message":{"role":"user","content":"hi"}}` + "\n",
			messages: 1,
		},
		{
			name: "missing version is current format",
			content: `{"type":"session","id":"s1","timestamp":"2026-01-01T00:00:00Z"}` + "\n" +
				`{"type":"message","id":"m1","parentId":"","timestamp":"2026-01-01T00:00:01Z","message":{"role":"user","content":"hi"}}` + "\n",
			messages: 1,
		},
		{
			name: "version one header with linear records",
			content: `{"type":"session","version":1,"id":"s1","timestamp":"2026-01-01T00:00:00Z"}` + "\n" +
				`{"kind":"meta","at":"2026-01-01T00:00:00Z","meta":{"id":"s1","created_at":"2026-01-01T00:00:00Z","model":"legacy-model"}}` + "\n" +
				`{"kind":"message","at":"2026-01-01T00:00:01Z","message":{"role":"user","content":"hi"}}` + "\n",
			messages: 1,
			model:    "legacy-model",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			id := "20260101-000000.000000004"
			path := writeSessionFixture(t, dir, id, tc.content)
			before := readSessionFixture(t, path)

			loaded, err := Load(dir, id)
			if err != nil {
				t.Fatalf("load: %v", err)
			}
			defer loaded.Close()
			if len(loaded.Messages) != tc.messages {
				t.Fatalf("messages = %d, want %d", len(loaded.Messages), tc.messages)
			}
			// The in-memory tree is always the current format.
			if got := loaded.Tree().Header().Version; got != VersionTree {
				t.Fatalf("in-memory header version = %d, want %d", got, VersionTree)
			}
			if tc.model != "" && loaded.Meta.Model != tc.model {
				t.Fatalf("model = %q, want %q", loaded.Meta.Model, tc.model)
			}
			if after := readSessionFixture(t, path); !bytes.Equal(before, after) {
				t.Fatalf("Load rewrote the session file:\nbefore: %s\nafter:  %s", before, after)
			}
		})
	}
}

// TestLoadHeaderMustComeFirst keeps a second header from silently
// resetting the tree that was already read.
func TestLoadHeaderMustComeFirst(t *testing.T) {
	dir := t.TempDir()
	id := "20260101-000000.000000005"
	content := `{"kind":"meta","at":"2026-01-01T00:00:00Z","meta":{"id":"s1"}}` + "\n" +
		`{"type":"session","version":2,"id":"s1","timestamp":"2026-01-01T00:00:00Z"}` + "\n"
	writeSessionFixture(t, dir, id, content)

	_, err := Load(dir, id)
	if err == nil || !strings.Contains(err.Error(), "header after the first record") {
		t.Fatalf("err = %v", err)
	}
}

// TestLoadMixedRecordsRejected covers a tree-format session that carries
// a legacy kind-keyed record: reading it as either format would lose
// data, so it is reported.
func TestLoadMixedRecordsRejected(t *testing.T) {
	dir := t.TempDir()
	id := "20260101-000000.000000006"
	content := `{"type":"session","version":2,"id":"s1","timestamp":"2026-01-01T00:00:00Z"}` + "\n" +
		`{"kind":"message","message":{"role":"user","content":"hi"}}` + "\n"
	writeSessionFixture(t, dir, id, content)

	_, err := Load(dir, id)
	if err == nil || !strings.Contains(err.Error(), "legacy record in a tree-format session") {
		t.Fatalf("err = %v", err)
	}
}
