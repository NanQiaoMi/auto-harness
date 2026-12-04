package audit

import (
	"path/filepath"
	"testing"
)

// TestRotationWhileAnotherLoggerHoldsTheFile rotates the log through one
// logger while a second logger still holds its descriptor on the active
// file, then lets the second logger write.
//
// POSIX allows renaming an open file, so this always passed there. On
// Windows the rename failed with "being used by another process" until
// every handle on a log file was opened with FILE_SHARE_DELETE
// (open_windows.go). The second logger must then notice the rotation and
// continue the chain in the new active file.
func TestRotationWhileAnotherLoggerHoldsTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	options := Options{MaxFileBytes: 600}
	rotator, err := OpenWithOptions(path, options)
	if err != nil {
		t.Fatalf("open rotator: %v", err)
	}
	defer rotator.Close()
	holder, err := OpenWithOptions(path, options)
	if err != nil {
		t.Fatalf("open holder: %v", err)
	}
	defer holder.Close()

	if _, err := holder.Log("test", "holder", "write", "before"); err != nil {
		t.Fatalf("holder write: %v", err)
	}
	for i := 0; i < 8; i++ {
		if _, err := rotator.Log("test", "rotator", "write", "fills the file"); err != nil {
			t.Fatalf("rotator write %d: %v", i, err)
		}
	}
	if _, err := holder.Log("test", "holder", "write", "after"); err != nil {
		t.Fatalf("holder write after rotation: %v", err)
	}
	if err := rotator.Close(); err != nil {
		t.Fatal(err)
	}
	if err := holder.Close(); err != nil {
		t.Fatal(err)
	}

	report := checkContiguousChain(t, path, 10)
	if len(report.Files) < 2 {
		t.Fatalf("expected at least one rotation, files = %v", report.Files)
	}
}

// TestRotationWhileAReaderHoldsTheFile rotates while a reader (as Verify or
// Tail in another process would) has the active file open.
func TestRotationWhileAReaderHoldsTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	logger, err := OpenWithOptions(path, Options{MaxFileBytes: 600})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer logger.Close()
	if _, err := logger.Log("test", "s", "write", "first"); err != nil {
		t.Fatal(err)
	}
	reader, err := openRead(path)
	if err != nil {
		t.Fatalf("open reader: %v", err)
	}
	defer reader.Close()

	for i := 0; i < 8; i++ {
		if _, err := logger.Log("test", "s", "write", "fills the file"); err != nil {
			t.Fatalf("write %d with a reader open: %v", i, err)
		}
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if err := logger.Close(); err != nil {
		t.Fatal(err)
	}
	report := checkContiguousChain(t, path, 9)
	if len(report.Files) < 2 {
		t.Fatalf("expected at least one rotation, files = %v", report.Files)
	}
}
