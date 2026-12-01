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
//
// A log may span several files. The active file is rotated to a numbered
// generation (audit.000001.jsonl, audit.000002.jsonl, ...) when it reaches
// MaxFileBytes, and the first entry written to the new active file keeps the
// previous file's last hash in Prev. Reading a log means reading every
// generation in order; the chain is still one sequence from the oldest file
// to the newest.
package audit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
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
	// Prev is the previous entry's hash; empty for the first entry of the
	// log. The first entry of a rotated file carries the hash of the last
	// entry in the preceding file, so the chain crosses file boundaries.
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

// Options tune how a log is stored. The zero value keeps one growable file,
// which is the pre-rotation behaviour.
type Options struct {
	// MaxFileBytes is the size at which the active file is rotated
	// before the next entry is written. Zero disables rotation. A single
	// entry may exceed the limit when it is written to an empty file.
	MaxFileBytes int64
	// KeepFiles is how many rotated generations to retain. Zero keeps
	// all of them; pruning removes the oldest generation first.
	KeepFiles int
}

// Logger appends entries.
type Logger struct {
	mu   sync.Mutex
	path string
	file *os.File
	seq  int64
	prev string
	now  func() time.Time
	// size is the number of bytes in the active file. It is checked and
	// updated under mu, so two concurrent writes cannot both rotate.
	size      int64
	maxBytes  int64
	keepFiles int
}

// Open opens (or creates) an audit log and continues its chain. It does not
// rotate; use OpenWithOptions to enable rotation.
//
// An unreadable or broken log is an error: appending to a chain that is
// already broken would hide the break instead of reporting it.
func Open(path string) (*Logger, error) {
	return OpenWithOptions(path, Options{})
}

// OpenWithOptions opens an audit log with rotation settings.
//
// Every generation is read and verified as one chain before the active file is
// opened for append. Rotated files are named <stem>.000001<suffix>,
// <stem>.000002<suffix>, ... in the same directory as path; a generation with
// a smaller number is older.
func OpenWithOptions(path string, opts Options) (*Logger, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("audit: a path is required")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("audit: %w", err)
	}
	if opts.MaxFileBytes < 0 {
		opts.MaxFileBytes = 0
	}
	if opts.KeepFiles < 0 {
		opts.KeepFiles = 0
	}
	files, err := logFiles(path)
	if err != nil {
		return nil, err
	}
	report, entries, err := inspectLog(path, files)
	if err != nil {
		return nil, err
	}
	if !report.Valid {
		where := report.BrokenFile
		if where == "" {
			where = path
		}
		return nil, fmt.Errorf("audit: %s: the chain is broken at entry %d: %s", where, report.BrokenAt, report.Problem)
	}
	logger := &Logger{
		path:      path,
		now:       time.Now,
		maxBytes:  opts.MaxFileBytes,
		keepFiles: opts.KeepFiles,
	}
	if len(entries) > 0 {
		last := entries[len(entries)-1]
		logger.seq = last.Seq
		logger.prev = last.Hash
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("audit: %w", err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("audit: %w", err)
	}
	logger.file = file
	logger.size = info.Size()
	return logger, nil
}

// SetClock is for tests.
func (l *Logger) SetClock(now func() time.Time) { l.now = now }

// Path is the active log file's location.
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
	line := append(encoded, '\n')
	// Rotate before writing, inside the same lock that computed the entry
	// and the sequence number. One entry can therefore trigger at most one
	// rotation, and the entry that starts the new file still carries the
	// previous file's last hash.
	if l.maxBytes > 0 && l.size > 0 && l.size+int64(len(line)) > l.maxBytes {
		if err := l.rotateLocked(); err != nil {
			return Entry{}, err
		}
	}
	if _, err := l.file.Write(line); err != nil {
		return Entry{}, fmt.Errorf("audit: %w", err)
	}
	// The entry counts as written only after it is durable enough to
	// survive the process; a sync failure is reported, not hidden.
	if err := l.file.Sync(); err != nil {
		return Entry{}, fmt.Errorf("audit: %w", err)
	}
	l.size += int64(len(line))
	l.seq = entry.Seq
	l.prev = entry.Hash
	return entry, nil
}

// rotateLocked moves the active file to the next generation and opens a
// fresh active file. The caller holds l.mu.
func (l *Logger) rotateLocked() error {
	if l.file == nil {
		return fmt.Errorf("audit: the log is closed")
	}
	if err := l.file.Sync(); err != nil {
		return fmt.Errorf("audit: %w", err)
	}
	if err := l.file.Close(); err != nil {
		return fmt.Errorf("audit: %w", err)
	}
	l.file = nil
	files, err := logFiles(l.path)
	if err != nil {
		return l.rotationError(err)
	}
	next := 1
	if len(files) > 1 {
		// files includes the active file last; the one before it is the
		// newest rotated generation.
		next = files[len(files)-2].index + 1
	}
	target := rotatedPath(l.path, next)
	if err := os.Rename(l.path, target); err != nil {
		return l.rotationError(fmt.Errorf("audit: rotate to %s: %w", target, err))
	}
	file, err := os.OpenFile(l.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return l.rotationError(fmt.Errorf("audit: %w", err))
	}
	l.file = file
	l.size = 0
	if err := pruneFiles(l.path, l.keepFiles); err != nil {
		return fmt.Errorf("audit: %w", err)
	}
	return nil
}

// rotationError reopens the active file after a failed rotation. Losing the
// logger for the rest of the run would hide every later decision, which is
// worse than the rotation failure itself.
func (l *Logger) rotationError(cause error) error {
	file, err := os.OpenFile(l.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("%w (reopen: %v)", cause, err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return fmt.Errorf("%w (reopen: %v)", cause, err)
	}
	l.file = file
	l.size = info.Size()
	return cause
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
//
// Path is the active log file it was asked about; Files lists every
// generation that makes up the log, oldest first, and BrokenFile names the
// file that holds the first break (empty when the chain is valid).
type Report struct {
	Path       string   `json:"path"`
	Files      []string `json:"files,omitempty"`
	Entries    int      `json:"entries"`
	Valid      bool     `json:"valid"`
	BrokenAt   int64    `json:"broken_at,omitempty"`
	BrokenFile string   `json:"broken_file,omitempty"`
	Problem    string   `json:"problem,omitempty"`
	// FirstSeq is the sequence number of the oldest retained entry. It is
	// above 1 only when older generations were pruned.
	FirstSeq int64 `json:"first_seq,omitempty"`
	// Pruned says the retained chain starts after entry 1 because
	// KeepFiles removed older generations.
	Pruned bool `json:"pruned,omitempty"`
}

// Verify checks a log's chain across its active file and every rotated
// generation next to it.
func Verify(path string) (Report, error) {
	files, err := logFiles(path)
	if err != nil {
		return Report{Path: path, Problem: err.Error()}, err
	}
	report, _, err := inspectLog(path, files)
	if err != nil {
		return Report{Path: path, Problem: err.Error()}, err
	}
	return report, nil
}

// inspectLog reads every generation in order and verifies the combined
// chain. It returns the entries so Open does not read the log twice.
func inspectLog(base string, files []logFile) (Report, []Entry, error) {
	report := Report{Path: base, Valid: true, Files: make([]string, 0, len(files))}
	// List every generation that makes up the log, even when verification
	// stops at the first break: the report should describe the whole log,
	// not just the part read before the break.
	for _, file := range files {
		report.Files = append(report.Files, file.path)
	}
	var all []Entry
	var prev string
	want := int64(1)
	first := true
	for _, file := range files {
		entries, err := readEntries(file.path)
		if err != nil {
			return Report{Path: base}, nil, err
		}
		all = append(all, entries...)
		for _, entry := range entries {
			report.Entries++
			if first {
				first = false
				report.FirstSeq = entry.Seq
				if entry.Seq == 1 {
					if entry.Prev != "" {
						return brokenReport(report, file, entry, "the first entry carries a previous hash"), all, nil
					}
				} else if file.index <= 1 {
					// The active file is never pruned, and generation 1
					// is the start of the log. A sequence above 1 there
					// means entries disappeared rather than aged out.
					return brokenReport(report, file, entry, fmt.Sprintf("sequence jumps to %d, want 1", entry.Seq)), all, nil
				} else {
					// Older generations were pruned: the first retained
					// entry is the anchor and its Prev points at history
					// that no longer exists.
					report.Pruned = true
				}
				want = entry.Seq
			}
			if entry.Seq != want {
				return brokenReport(report, file, entry, fmt.Sprintf("sequence jumps to %d, want %d", entry.Seq, want)), all, nil
			}
			if report.Entries > 1 && entry.Prev != prev {
				return brokenReport(report, file, entry, "the previous hash does not match the entry before it"), all, nil
			}
			if hashEntry(entry) != entry.Hash {
				return brokenReport(report, file, entry, "the entry's content does not match its hash"), all, nil
			}
			prev = entry.Hash
			want = entry.Seq + 1
		}
	}
	return report, all, nil
}

// brokenReport marks the report invalid at one entry.
func brokenReport(report Report, file logFile, entry Entry, problem string) Report {
	report.Valid = false
	report.BrokenAt = entry.Seq
	report.BrokenFile = file.path
	report.Problem = problem
	return report
}

// readEntries reads one log file. A missing file is an empty log, not an
// error.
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

// Tail returns the last n entries across the active file and its rotated
// generations.
func Tail(path string, n int) ([]Entry, error) {
	files, err := logFiles(path)
	if err != nil {
		return nil, err
	}
	var entries []Entry
	for _, file := range files {
		part, err := readEntries(file.path)
		if err != nil {
			return nil, err
		}
		entries = append(entries, part...)
	}
	if n <= 0 || n > len(entries) {
		return entries, nil
	}
	return entries[len(entries)-n:], nil
}

// logFile is one file of a log: a rotated generation (index > 0) or the
// active file (index 0).
type logFile struct {
	path  string
	index int
}

// logFiles returns every file of a log, oldest first. The active file is
// always last, even when it does not exist yet.
func logFiles(base string) ([]logFile, error) {
	dir := filepath.Dir(base)
	prefix, ext := rotatedParts(filepath.Base(base))
	items, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []logFile{{path: base}}, nil
		}
		return nil, fmt.Errorf("audit: %w", err)
	}
	rotated := make([]logFile, 0, len(items))
	for _, item := range items {
		if item.IsDir() {
			continue
		}
		index, ok := parseRotatedIndex(item.Name(), prefix, ext)
		if !ok {
			continue
		}
		rotated = append(rotated, logFile{path: filepath.Join(dir, item.Name()), index: index})
	}
	sort.Slice(rotated, func(i, j int) bool { return rotated[i].index < rotated[j].index })
	return append(rotated, logFile{path: base}), nil
}

// rotatedParts splits a base name into the prefix and suffix used by rotated
// generations: audit.jsonl becomes ("audit.", ".jsonl").
func rotatedParts(base string) (prefix, ext string) {
	ext = filepath.Ext(base)
	return strings.TrimSuffix(base, ext) + ".", ext
}

// rotatedPath names generation index for a base path.
func rotatedPath(base string, index int) string {
	dir, name := filepath.Split(base)
	prefix, ext := rotatedParts(name)
	return filepath.Join(dir, fmt.Sprintf("%s%06d%s", prefix, index, ext))
}

// parseRotatedIndex reports whether name is a rotated generation of the base
// file identified by prefix and ext. The digits are parsed rather than
// compared, so 000009 and 9 name the same generation.
func parseRotatedIndex(name, prefix, ext string) (int, bool) {
	if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ext) {
		return 0, false
	}
	digits := strings.TrimSuffix(strings.TrimPrefix(name, prefix), ext)
	if digits == "" {
		return 0, false
	}
	for _, char := range digits {
		if char < '0' || char > '9' {
			return 0, false
		}
	}
	index, err := strconv.Atoi(digits)
	if err != nil || index < 1 {
		return 0, false
	}
	return index, true
}

// pruneFiles deletes the oldest rotated generations beyond keep. keep <= 0
// keeps everything.
func pruneFiles(base string, keep int) error {
	if keep <= 0 {
		return nil
	}
	files, err := logFiles(base)
	if err != nil {
		return err
	}
	rotated := files[:len(files)-1]
	if len(rotated) <= keep {
		return nil
	}
	for _, file := range rotated[:len(rotated)-keep] {
		if err := os.Remove(file.path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("%s: %w", file.path, err)
		}
	}
	return nil
}
