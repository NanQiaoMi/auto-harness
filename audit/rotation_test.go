package audit

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// rotationClock is fixed so entry sizes are stable across runs.
func rotationClock() time.Time {
	return time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
}

// openRotating opens a log with rotation settings in a temp directory.
func openRotating(t *testing.T, maxBytes int64, keep int) (*Logger, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	logger, err := OpenWithOptions(path, Options{MaxFileBytes: maxBytes, KeepFiles: keep})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	logger.SetClock(rotationClock)
	t.Cleanup(func() { _ = logger.Close() })
	return logger, path
}

// writeEntries writes count entries with predictable content.
func writeEntries(t *testing.T, logger *Logger, count int) {
	t.Helper()
	for index := 0; index < count; index++ {
		if _, err := logger.Log(KindTool, fmt.Sprintf("tool-%02d", index), "ok", "rotation test detail"); err != nil {
			t.Fatalf("log: %v", err)
		}
	}
}

// fileEntries reads one generation for assertions.
func fileEntries(t *testing.T, path string) []Entry {
	t.Helper()
	entries, err := readEntries(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return entries
}

// TestRotationVerifiesAcrossFiles rotates three or more generations and
// verifies them as one chain, including after a reopen.
func TestRotationVerifiesAcrossFiles(t *testing.T) {
	logger, path := openRotating(t, 1200, 0)
	writeEntries(t, logger, 18)

	report, err := Verify(path)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if !report.Valid || report.Entries != 18 {
		t.Fatalf("report = %+v", report)
	}
	if len(report.Files) < 4 {
		t.Fatalf("expected at least 3 rotated files plus the active one, files = %v", report.Files)
	}
	if report.FirstSeq != 1 || report.Pruned {
		t.Fatalf("report = %+v", report)
	}

	// Every file starts with the previous file's last hash. This is the
	// anchor that makes the chain continuous across the boundary.
	var prevHash string
	var prevSeq int64
	for index, file := range report.Files {
		entries := fileEntries(t, file)
		if len(entries) == 0 {
			t.Fatalf("file %d (%s) is empty", index, file)
		}
		if entries[0].Seq != prevSeq+1 {
			t.Fatalf("file %d starts at seq %d, want %d", index, entries[0].Seq, prevSeq+1)
		}
		if entries[0].Prev != prevHash {
			t.Fatalf("file %d first prev = %q, want %q", index, entries[0].Prev, prevHash)
		}
		prevHash = entries[len(entries)-1].Hash
		prevSeq = entries[len(entries)-1].Seq
	}

	// Reopening reads every generation before appending.
	if err := logger.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	reopened, err := OpenWithOptions(path, Options{MaxFileBytes: 1200})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	reopened.SetClock(rotationClock)
	writeEntries(t, reopened, 2)
	report, err = Verify(path)
	if err != nil {
		t.Fatalf("verify after reopen: %v", err)
	}
	if !report.Valid || report.Entries != 20 {
		t.Fatalf("report after reopen = %+v", report)
	}
}

// TestRotationTamperReportsTheBrokenFile edits a middle entry of the second
// generation and checks broken_at and broken_file point at it.
func TestRotationTamperReportsTheBrokenFile(t *testing.T) {
	logger, path := openRotating(t, 1200, 0)
	writeEntries(t, logger, 24)
	if err := logger.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	before, err := Verify(path)
	if err != nil || !before.Valid {
		t.Fatalf("report = %+v err = %v", before, err)
	}
	if len(before.Files) < 3 {
		t.Fatalf("expected several files, files = %v", before.Files)
	}
	second := before.Files[1]
	data, err := os.ReadFile(second)
	if err != nil {
		t.Fatalf("read %s: %v", second, err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) < 3 {
		t.Fatalf("%s has %d entries, need a middle one", second, len(lines))
	}
	var target Entry
	if err := json.Unmarshal([]byte(lines[1]), &target); err != nil {
		t.Fatalf("decode: %v", err)
	}
	// Keep the line valid JSON but change its content: its hash no longer
	// matches, and every following entry links to the old hash.
	lines[1] = strings.Replace(lines[1], `"detail":"rotation test detail"`, `"detail":"tampered detail xxxx"`, 1)
	if err := os.WriteFile(second, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	report, err := Verify(path)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if report.Valid {
		t.Fatal("an edited entry must break the chain")
	}
	if report.BrokenAt != target.Seq {
		t.Fatalf("broken_at = %d, want %d", report.BrokenAt, target.Seq)
	}
	if report.BrokenFile != second {
		t.Fatalf("broken_file = %q, want %q", report.BrokenFile, second)
	}
	if len(report.Files) != len(before.Files) {
		t.Fatalf("files = %v, want the whole log %v", report.Files, before.Files)
	}
	if !strings.Contains(report.Problem, "hash") {
		t.Fatalf("problem = %q", report.Problem)
	}
}

// TestConcurrentWritesKeepTheChain rotates while several goroutines append.
func TestConcurrentWritesKeepTheChain(t *testing.T) {
	logger, path := openRotating(t, 800, 0)
	const writers = 8
	const perWriter = 15
	var wait sync.WaitGroup
	errs := make(chan error, writers*perWriter)
	for writer := 0; writer < writers; writer++ {
		wait.Add(1)
		go func(writer int) {
			defer wait.Done()
			for index := 0; index < perWriter; index++ {
				if _, err := logger.Log(KindTool, fmt.Sprintf("w%d-%02d", writer, index), "ok", "concurrent"); err != nil {
					errs <- err
					return
				}
			}
		}(writer)
	}
	wait.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("log: %v", err)
	}

	report, err := Verify(path)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if !report.Valid || report.Entries != writers*perWriter {
		t.Fatalf("report = %+v", report)
	}
	if len(report.Files) < 2 {
		t.Fatalf("expected rotation under concurrent writes, files = %v", report.Files)
	}
}

// TestZeroMaxFileBytesDisablesRotation is the backward-compatible path: one
// file, no generations, the same chain as before rotation existed.
func TestZeroMaxFileBytesDisablesRotation(t *testing.T) {
	for name, open := range map[string]func(string) (*Logger, error){
		"options": func(path string) (*Logger, error) {
			return OpenWithOptions(path, Options{MaxFileBytes: 0, KeepFiles: 5})
		},
		"open": Open,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "audit.jsonl")
			logger, err := open(path)
			if err != nil {
				t.Fatalf("open: %v", err)
			}
			logger.SetClock(rotationClock)
			writeEntries(t, logger, 40)
			if err := logger.Close(); err != nil {
				t.Fatalf("close: %v", err)
			}

			report, err := Verify(path)
			if err != nil {
				t.Fatalf("verify: %v", err)
			}
			if !report.Valid || report.Entries != 40 {
				t.Fatalf("report = %+v", report)
			}
			if len(report.Files) != 1 || report.Files[0] != path {
				t.Fatalf("files = %v, want only %s", report.Files, path)
			}
			matches, err := filepath.Glob(filepath.Join(filepath.Dir(path), "audit.*.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			if len(matches) != 0 {
				t.Fatalf("rotation happened despite max_file_bytes=0: %v", matches)
			}
		})
	}
}

// TestLegacySingleFileRotatesOnNextWrite keeps a pre-rotation log readable and
// verifiable after the first rotation.
func TestLegacySingleFileRotatesOnNextWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	legacy, err := Open(path)
	if err != nil {
		t.Fatalf("open legacy: %v", err)
	}
	legacy.SetClock(rotationClock)
	writeEntries(t, legacy, 3)
	if err := legacy.Close(); err != nil {
		t.Fatalf("close legacy: %v", err)
	}

	rotating, err := OpenWithOptions(path, Options{MaxFileBytes: 1})
	if err != nil {
		t.Fatalf("reopen with rotation: %v", err)
	}
	rotating.SetClock(rotationClock)
	writeEntries(t, rotating, 1)
	if err := rotating.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	report, err := Verify(path)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if !report.Valid || report.Entries != 4 {
		t.Fatalf("report = %+v", report)
	}
	if len(report.Files) != 2 {
		t.Fatalf("files = %v, want the legacy file and the new active file", report.Files)
	}
	first := fileEntries(t, report.Files[0])
	if len(first) != 3 || first[0].Seq != 1 {
		t.Fatalf("legacy file = %+v", first)
	}
	second := fileEntries(t, report.Files[1])
	if len(second) != 1 || second[0].Seq != 4 || second[0].Prev != first[2].Hash {
		t.Fatalf("new active file = %+v", second)
	}
}

// TestKeepFilesPrunesWithoutBreakingVerification keeps two generations and
// checks the retained chain still verifies and says why it starts above seq 1.
func TestKeepFilesPrunesWithoutBreakingVerification(t *testing.T) {
	logger, path := openRotating(t, 600, 2)
	writeEntries(t, logger, 40)
	if err := logger.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	report, err := Verify(path)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if !report.Valid {
		t.Fatalf("report = %+v", report)
	}
	if len(report.Files) != 3 {
		t.Fatalf("files = %v, want two rotated files plus the active one", report.Files)
	}
	if !report.Pruned || report.FirstSeq <= 1 {
		t.Fatalf("report = %+v, want a pruned chain starting after entry 1", report)
	}

	// The log can still be reopened and appended after pruning.
	beforeTail, err := Tail(path, 1)
	if err != nil || len(beforeTail) != 1 {
		t.Fatalf("tail = %+v err = %v", beforeTail, err)
	}
	reopened, err := OpenWithOptions(path, Options{MaxFileBytes: 600, KeepFiles: 2})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	reopened.SetClock(rotationClock)
	entry, err := reopened.Log(KindTool, "after-reopen", "ok", "rotation test detail")
	if err != nil {
		t.Fatalf("log after reopen: %v", err)
	}
	after, err := Verify(path)
	if err != nil || !after.Valid {
		t.Fatalf("report after reopen = %+v err = %v", after, err)
	}
	// Rotation can record a prune before this entry, so its sequence number
	// is not simply the previous tail plus one; what must hold is that the
	// tail is exactly the entry just written.
	if entry.Seq <= beforeTail[0].Seq {
		t.Fatalf("seq = %d, want more than the previous tail %d", entry.Seq, beforeTail[0].Seq)
	}
	afterTail, err := Tail(path, 1)
	if err != nil || len(afterTail) != 1 {
		t.Fatalf("tail = %+v err = %v", afterTail, err)
	}
	if afterTail[0].Seq != entry.Seq || afterTail[0].Hash != entry.Hash {
		t.Fatalf("tail = %+v, want the entry just written %+v", afterTail[0], entry)
	}
	if !after.Pruned || len(after.Files) != 3 {
		t.Fatalf("report after reopen = %+v", after)
	}
}
