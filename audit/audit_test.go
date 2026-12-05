package audit

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func newLogger(t *testing.T) (*Logger, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	logger, err := Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { logger.Close() })
	return logger, path
}

func TestLogChainsEntries(t *testing.T) {
	logger, path := newLogger(t)
	logger.SetClock(func() time.Time { return time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC) })

	first, err := logger.Log(KindPermission, "bash", "deny", "rm -rf")
	if err != nil {
		t.Fatalf("log: %v", err)
	}
	second, err := logger.Log(KindTool, "read", "ok", "")
	if err != nil {
		t.Fatalf("log: %v", err)
	}
	if first.Seq != 1 || first.Prev != "" {
		t.Fatalf("first = %+v", first)
	}
	if second.Seq != 2 || second.Prev != first.Hash {
		t.Fatalf("second = %+v", second)
	}
	if first.Hash == second.Hash {
		t.Fatal("two entries with different content share a hash")
	}

	report, err := Verify(path)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if !report.Valid || report.Entries != 2 {
		t.Fatalf("report = %+v", report)
	}

	// The file is private.
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Windows has no POSIX mode: Go reports 0666 whatever was asked for, so the
	// bits are checked only where they exist (docs/security.md §7).
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o", info.Mode().Perm())
	}
}

func TestReopenContinuesTheChain(t *testing.T) {
	logger, path := newLogger(t)
	if _, err := logger.Log(KindSession, "s1", "start", ""); err != nil {
		t.Fatalf("log: %v", err)
	}
	if err := logger.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	entry, err := reopened.Log(KindSession, "s1", "end", "")
	if err != nil {
		t.Fatalf("log: %v", err)
	}
	if entry.Seq != 2 {
		t.Fatalf("seq = %d", entry.Seq)
	}
	report, _ := Verify(path)
	if !report.Valid || report.Entries != 2 {
		t.Fatalf("report = %+v", report)
	}
}

func TestVerifyDetectsEdits(t *testing.T) {
	logger, path := newLogger(t)
	_, _ = logger.Log(KindPermission, "bash", "allow", "")
	_, _ = logger.Log(KindPermission, "write", "deny", "outside the workspace")
	if err := logger.Close(); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	tampered := strings.Replace(string(data), `"action":"allow"`, `"action":"deny"`, 1)
	if err := os.WriteFile(path, []byte(tampered), 0o600); err != nil {
		t.Fatal(err)
	}
	report, err := Verify(path)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if report.Valid {
		t.Fatal("an edited entry must break the chain")
	}
	if report.BrokenAt != 1 || !strings.Contains(report.Problem, "hash") {
		t.Fatalf("report = %+v", report)
	}
}

func TestVerifyDetectsDeletedEntries(t *testing.T) {
	logger, path := newLogger(t)
	_, _ = logger.Log(KindPermission, "bash", "allow", "")
	_, _ = logger.Log(KindPermission, "read", "allow", "")
	_, _ = logger.Log(KindPermission, "write", "deny", "")
	_ = logger.Close()

	data, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	// Drop the middle entry: the third entry's prev no longer matches.
	if err := os.WriteFile(path, []byte(lines[0]+"\n"+lines[2]+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	report, _ := Verify(path)
	if report.Valid {
		t.Fatal("a removed entry must break the chain")
	}
	// The surviving third entry carries sequence 3, so the gap is visible.
	if report.BrokenAt != 3 || !strings.Contains(report.Problem, "sequence") {
		t.Fatalf("report = %+v", report)
	}
}

func TestOpenRefusesABrokenChain(t *testing.T) {
	logger, path := newLogger(t)
	_, _ = logger.Log(KindPermission, "bash", "allow", "")
	_ = logger.Close()
	data, _ := os.ReadFile(path)
	tampered := strings.Replace(string(data), `"subject":"bash"`, `"subject":"evil"`, 1)
	_ = os.WriteFile(path, []byte(tampered), 0o600)

	if _, err := Open(path); err == nil {
		t.Fatal("opening a broken log must fail instead of appending to it")
	}
}

func TestTailAndMissingFile(t *testing.T) {
	logger, path := newLogger(t)
	for index := 0; index < 5; index++ {
		if _, err := logger.Log(KindTool, "read", "ok", ""); err != nil {
			t.Fatalf("log: %v", err)
		}
	}
	entries, err := Tail(path, 2)
	if err != nil {
		t.Fatalf("tail: %v", err)
	}
	if len(entries) != 2 || entries[1].Seq != 5 {
		t.Fatalf("entries = %+v", entries)
	}
	all, _ := Tail(path, 0)
	if len(all) != 5 {
		t.Fatalf("all = %d", len(all))
	}

	missing := filepath.Join(t.TempDir(), "none.jsonl")
	report, err := Verify(missing)
	if err != nil {
		t.Fatalf("verifying a missing log is an empty log, not an error: %v", err)
	}
	if !report.Valid || report.Entries != 0 {
		t.Fatalf("report = %+v", report)
	}
}

func TestClosedLoggerRefusesWrites(t *testing.T) {
	logger, _ := newLogger(t)
	if err := logger.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := logger.Log(KindTool, "read", "ok", ""); err == nil {
		t.Fatal("a closed logger must refuse writes")
	}
	if err := logger.Close(); err != nil {
		t.Fatalf("closing twice must be safe: %v", err)
	}
}
