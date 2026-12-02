package audit

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"
)

// requireFileLock skips a test on platforms where appends are not serialized
// across processes; the logger is still correct within one process there, but
// the property under test does not exist.
func requireFileLock(t *testing.T) {
	t.Helper()
	if !lockSupported {
		t.Skip("this platform has no cross-process append lock")
	}
}

// appendConcurrently has every logger write perLogger entries at the same
// time, starting from a shared barrier so the writes actually interleave.
func appendConcurrently(t *testing.T, perLogger int, loggers ...*Logger) {
	t.Helper()
	var wait sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, perLogger*len(loggers))
	for index, logger := range loggers {
		wait.Add(1)
		go func(logger *Logger, index int) {
			defer wait.Done()
			<-start
			for count := 0; count < perLogger; count++ {
				subject := fmt.Sprintf("w%d-%02d", index, count)
				if _, err := logger.Log(KindTool, subject, "ok", "concurrent writers"); err != nil {
					errs <- err
					return
				}
			}
		}(logger, index)
	}
	close(start)
	wait.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("log: %v", err)
	}
}

// checkContiguousChain asserts the log verifies and its sequence numbers run
// from 1 to want without a gap or a duplicate.
func checkContiguousChain(t *testing.T, path string, want int) Report {
	t.Helper()
	report, err := Verify(path)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if !report.Valid {
		t.Fatalf("the chain is broken: %+v", report)
	}
	if report.Entries != want {
		t.Fatalf("entries = %d, want %d (%+v)", report.Entries, want, report)
	}
	entries, err := Tail(path, 0)
	if err != nil {
		t.Fatalf("tail: %v", err)
	}
	if len(entries) != want {
		t.Fatalf("tail returned %d entries, want %d", len(entries), want)
	}
	for index, entry := range entries {
		if entry.Seq != int64(index+1) {
			t.Fatalf("entry %d has seq %d, want %d", index, entry.Seq, index+1)
		}
		if index > 0 && entry.Prev != entries[index-1].Hash {
			t.Fatalf("entry %d does not link to the entry before it", index)
		}
	}
	return report
}

// TestTwoLoggersOnOneFileKeepTheChain is the regression test for parallel
// writers: two loggers opened on the same path each write half the log and the
// result must still be one unbroken chain.
func TestTwoLoggersOnOneFileKeepTheChain(t *testing.T) {
	requireFileLock(t)
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	first, err := Open(path)
	if err != nil {
		t.Fatalf("open first: %v", err)
	}
	defer first.Close()
	second, err := Open(path)
	if err != nil {
		t.Fatalf("open second: %v", err)
	}
	defer second.Close()

	const perLogger = 20
	appendConcurrently(t, perLogger, first, second)
	checkContiguousChain(t, path, perLogger*2)
}

// TestLoggerOpenedBeforeTheOtherWritesCatchesUp opens a logger, lets another
// logger append, and checks the first one continues the chain instead of
// reusing the sequence number it cached at open time.
func TestLoggerOpenedBeforeTheOtherWritesCatchesUp(t *testing.T) {
	requireFileLock(t)
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	stale, err := Open(path)
	if err != nil {
		t.Fatalf("open stale: %v", err)
	}
	defer stale.Close()
	fresh, err := Open(path)
	if err != nil {
		t.Fatalf("open fresh: %v", err)
	}
	defer fresh.Close()

	for index := 0; index < 5; index++ {
		if _, err := fresh.Log(KindTool, "fresh", "ok", ""); err != nil {
			t.Fatalf("log fresh: %v", err)
		}
	}
	entry, err := stale.Log(KindTool, "stale", "ok", "")
	if err != nil {
		t.Fatalf("log stale: %v", err)
	}
	if entry.Seq != 6 {
		t.Fatalf("seq = %d, want 6", entry.Seq)
	}
	checkContiguousChain(t, path, 6)
}

// TestRotationWithConcurrentLoggersKeepsTheChain rotates while two loggers
// append, and checks the cross-file anchor survives: every file starts with
// the previous file's last hash.
func TestRotationWithConcurrentLoggersKeepsTheChain(t *testing.T) {
	requireFileLock(t)
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	options := Options{MaxFileBytes: 900}
	first, err := OpenWithOptions(path, options)
	if err != nil {
		t.Fatalf("open first: %v", err)
	}
	defer first.Close()
	second, err := OpenWithOptions(path, options)
	if err != nil {
		t.Fatalf("open second: %v", err)
	}
	defer second.Close()

	const perLogger = 30
	appendConcurrently(t, perLogger, first, second)
	if err := first.Close(); err != nil {
		t.Fatalf("close first: %v", err)
	}
	if err := second.Close(); err != nil {
		t.Fatalf("close second: %v", err)
	}

	report := checkContiguousChain(t, path, perLogger*2)
	if len(report.Files) < 2 {
		t.Fatalf("expected rotation under concurrent writers, files = %v", report.Files)
	}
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
}

// TestLockFileStaysOutOfTheLog checks the lock file is not mistaken for a
// rotated generation: it must not be read, verified or rotated.
func TestLockFileStaysOutOfTheLog(t *testing.T) {
	requireFileLock(t)
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	logger, err := Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer logger.Close()
	if _, err := logger.Log(KindTool, "read", "ok", ""); err != nil {
		t.Fatalf("log: %v", err)
	}

	report, err := Verify(path)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if len(report.Files) != 1 || report.Files[0] != path {
		t.Fatalf("files = %v, want only the active log", report.Files)
	}
}
