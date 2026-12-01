// Package audit records what the harness decided and did.
//
// Telemetry answers "how fast, how often"; the audit log answers "who allowed
// this". They are different questions with different requirements: telemetry
// is sampled, aggregated and can be dropped, while an audit entry is the
// evidence a permission decision happened at all.
//
// The log is an append-only JSONL file with a hash chain: each entry carries
// the previous entry's hash, so removing, reordering or editing a line breaks
// every entry after it. That is tamper *evidence*, not tamper *proof* — an
// attacker with write access can rewrite the whole file — but it makes a
// quiet edit visible to anyone running `harness audit verify`.
package audit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Entry kinds.
const (
	// KindPermission is a permission decision: allow, deny or ask.
	KindPermission = "permission"
	// KindTool is a tool execution outcome.
	KindTool = "tool"
	// KindPlugin is a plugin or extension load.
	KindPlugin = "plugin"
	// KindTrust is a project trust decision.
	KindTrust = "trust"
	// KindSession is a session start or end.
	KindSession = "session"
)

// Entry is one audit record.
type Entry struct {
	Seq     int64  `json:"seq"`
	At      string `json:"at"`
	Kind    string `json:"kind"`
	Subject string `json:"subject"`
	Action  string `json:"action"`
	Detail  string `json:"detail,omitempty"`
	// Prev is the previous entry's hash; empty for the first entry.
	Prev string `json:"prev,omitempty"`
	// Hash covers every field above, including Prev.
	Hash string `json:"hash"`
}

// hashEntry computes an entry's hash. The separator is a byte that cannot
// appear in the JSON encoding of the fields, so two different entries cannot
// produce the same input.
func hashEntry(e Entry) string {
	payload := strings.Join([]string{
		fmt.Sprint(e.Seq), e.At, e.Kind, e.Subject, e.Action, e.Detail, e.Prev,
	}, "\x1f")
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

// Logger appends entries.
type Logger struct {
	mu   sync.Mutex
	path string
	file *os.File
	seq  int64
	prev string
	now  func() time.Time
}

// Open opens (or creates) an audit log and continues its chain.
//
// An unreadable or broken log is an error: appending to a chain that is
// already broken would hide the break instead of reporting it.
func Open(path string) (*Logger, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("audit: a path is required")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("audit: %w", err)
	}
	entries, err := readEntries(path)
	if err != nil {
		return nil, err
	}
	if report := verifyEntries(entries); !report.Valid {
		return nil, fmt.Errorf("audit: %s: the chain is broken at entry %d: %s", path, report.BrokenAt, report.Problem)
	}
	logger := &Logger{path: path, now: time.Now}
	if len(entries) > 0 {
		last := entries[len(entries)-1]
		logger.seq = last.Seq
		logger.prev = last.Hash
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("audit: %w", err)
	}
	logger.file = file
	return logger, nil
}

// SetClock is for tests.
func (l *Logger) SetClock(now func() time.Time) { l.now = now }

// Path is the log's location.
func (l *Logger) Path() string { return l.path }

// Seq is the last written sequence number.
func (l *Logger) Seq() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.seq
}

// Log appends one entry.
func (l *Logger) Log(kind, subject, action, detail string) (Entry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return Entry{}, fmt.Errorf("audit: the log is closed")
	}
	entry := Entry{
		Seq:     l.seq + 1,
		At:      l.now().UTC().Format(time.RFC3339Nano),
		Kind:    kind,
		Subject: subject,
		Action:  action,
		Detail:  detail,
		Prev:    l.prev,
	}
	entry.Hash = hashEntry(entry)
	encoded, err := json.Marshal(entry)
	if err != nil {
		return Entry{}, fmt.Errorf("audit: %w", err)
	}
	if _, err := l.file.Write(append(encoded, '\n')); err != nil {
		return Entry{}, fmt.Errorf("audit: %w", err)
	}
	// The entry counts as written only after it is durable enough to
	// survive the process; a sync failure is reported, not hidden.
	if err := l.file.Sync(); err != nil {
		return Entry{}, fmt.Errorf("audit: %w", err)
	}
	l.seq = entry.Seq
	l.prev = entry.Hash
	return entry, nil
}

// Close releases the file.
func (l *Logger) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}

// Report is a verification result.
type Report struct {
	Path     string `json:"path"`
	Entries  int    `json:"entries"`
	Valid    bool   `json:"valid"`
	BrokenAt int64  `json:"broken_at,omitempty"`
	Problem  string `json:"problem,omitempty"`
}

// Verify checks one log's chain.
func Verify(path string) (Report, error) {
	entries, err := readEntries(path)
	if err != nil {
		return Report{Path: path, Problem: err.Error()}, err
	}
	report := verifyEntries(entries)
	report.Path = path
	return report, nil
}

// verifyEntries checks sequence numbers, links and hashes.
func verifyEntries(entries []Entry) Report {
	report := Report{Valid: true, Entries: len(entries)}
	prev := ""
	for index, entry := range entries {
		want := int64(index + 1)
		if entry.Seq != want {
			report.Valid = false
			report.BrokenAt = entry.Seq
			report.Problem = fmt.Sprintf("sequence jumps to %d, want %d", entry.Seq, want)
			return report
		}
		if entry.Prev != prev {
			report.Valid = false
			report.BrokenAt = entry.Seq
			report.Problem = "the previous hash does not match the entry before it"
			return report
		}
		if hashEntry(entry) != entry.Hash {
			report.Valid = false
			report.BrokenAt = entry.Seq
			report.Problem = "the entry's content does not match its hash"
			return report
		}
		prev = entry.Hash
	}
	return report
}

// readEntries reads a log. A missing file is an empty log, not an error.
func readEntries(path string) ([]Entry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("audit: %w", err)
	}
	var entries []Entry
	for lineNumber, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var entry Entry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			return nil, fmt.Errorf("audit: %s line %d: %w", path, lineNumber+1, err)
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// Tail returns the last n entries.
func Tail(path string, n int) ([]Entry, error) {
	entries, err := readEntries(path)
	if err != nil {
		return nil, err
	}
	if n <= 0 || n > len(entries) {
		return entries, nil
	}
	return entries[len(entries)-n:], nil
}
