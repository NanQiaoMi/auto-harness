package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// FuzzLoad feeds arbitrary bytes through the session JSONL loader.
//
// The loader reads a file other tools may have written, so a malformed
// transcript must produce an error, never a panic.
func FuzzLoad(f *testing.F) {
	f.Add([]byte(`{"type":"session","version":2,"id":"seed","timestamp":"2026-01-01T00:00:00Z"}` + "\n"))
	f.Add([]byte(`{"type":"session","version":2,"id":"seed","timestamp":"2026-01-01T00:00:00Z"}` + "\n" +
		`{"type":"message","id":"m1","parentId":"","timestamp":"2026-01-01T00:00:01Z","message":{"role":"user","content":"hi"}}` + "\n"))
	f.Add([]byte(`{"kind":"meta","meta":{"id":"legacy"}}` + "\n" +
		`{"kind":"message","message":{"role":"user","content":"legacy"}}` + "\n"))
	f.Add([]byte("\n\n"))
	f.Add([]byte("not json\n"))
	f.Add([]byte{})

	dir := f.TempDir()
	f.Fuzz(func(t *testing.T, data []byte) {
		file, err := os.CreateTemp(dir, "fuzz-*.jsonl")
		if err != nil {
			t.Fatal(err)
		}
		path := file.Name()
		if _, err := file.Write(data); err != nil {
			file.Close()
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
		id := strings.TrimSuffix(filepath.Base(path), ".jsonl")
		loaded, err := Load(dir, id)
		if err == nil {
			_ = loaded.Close()
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	})
}
