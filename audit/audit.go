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
//
// Old generations are deleted only with a record of the deletion: before
// removing files, the logger appends an entry with kind "audit" and action
// "prune" that names the removed sequence range and the hash of its last
// entry. A chain that starts above entry 1 is a normal prune only when such a
// record accounts for exactly that range; otherwise the history is missing and
// Verify reports it. Logs pruned before these records existed are accepted
// only by explicit opt-in (VerifyOptions.AllowLegacyPrune).
package audit

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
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
	// KindAudit is the log talking about itself: the removal of old
	// generations. It carries no user, tool or model activity.
	KindAudit = "audit"
)

// ActionPrune is the action of a KindAudit entry that removed the oldest
// generations. Its detail names the removed range; see pruneDetail.
const ActionPrune = "prune"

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
//
// Appends are serialized across processes with a lock on a file beside the
// log, so several harness processes (a parallel eval run, a daemon and a CLI
// command) can share one log. The lock is advisory: a writer that does not
// take it can still corrupt the chain, and Verify reports that.
type Logger struct {
	mu   sync.Mutex
	path string
	file *os.File
	// info identifies the file behind file; os.SameFile compares it with the
	// path to notice that another process rotated the log. size is the file's
	// length, used to decide both refresh and rotation.
	info os.FileInfo
	// lock is the cross-process append lock. It is nil only before Open
	// returns (Open itself takes the lock through this field).
	lock *fileLock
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
//
// Reading and opening happen under the same cross-process lock an append
// takes, so another process cannot append in the middle of the read: a
// half-written line would look like a corrupt entry, and resuming from a tail
// that is about to be replaced is what duplicated sequence numbers.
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
	lock, err := openFileLock(lockPath(path))
	if err != nil {
		return nil, fmt.Errorf("audit: %w", err)
	}
	logger := &Logger{
		path:      path,
		now:       time.Now,
		maxBytes:  opts.MaxFileBytes,
		keepFiles: opts.KeepFiles,
		lock:      lock,
	}
	release, err := logger.acquireLock()
	if err == nil {
		logger.seq, logger.prev, err = resumeLocked(path)
		if err == nil {
			err = logger.adoptLocked()
		}
		release()
	}
	if err != nil {
		_ = logger.Close()
		return nil, err
	}
	return logger, nil
}

// lockPath names the file that serializes appends to an audit log. It sits
// next to the log, and the rotated-generation reader ignores it because its
// name does not end in the log suffix.
func lockPath(path string) string { return path + ".lock" }

// resumeLocked reads every generation in order and returns the tail the chain
// continues from. The caller holds the append lock.
//
// A log pruned by a release that predates prune entries is accepted here: the
// gap is already there, and refusing to append would turn "history before the
// upgrade is gone" into "no audit logging from now on", which is the worse
// failure. Verify still reports such a log unless the operator passes
// VerifyOptions.AllowLegacyPrune, and the first prune of the new release
// writes an entry that accounts for the whole missing prefix.
func resumeLocked(path string) (int64, string, error) {
	files, err := logFiles(path)
	if err != nil {
		return 0, "", err
	}
	report, entries, err := inspectLog(path, files, VerifyOptions{AllowLegacyPrune: true})
	if err != nil {
		return 0, "", err
	}
	if !report.Valid {
		where := report.BrokenFile
		if where == "" {
			where = path
		}
		return 0, "", fmt.Errorf("audit: %s: the chain is broken at entry %d: %s", where, report.BrokenAt, report.Problem)
	}
	if len(entries) == 0 {
		return 0, "", nil
	}
	last := entries[len(entries)-1]
	return last.Seq, last.Hash, nil
}

// acquireLock takes the cross-process append lock and returns the matching
// release. The release is never nil, and releasing twice is safe.
func (l *Logger) acquireLock() (func(), error) {
	lock := l.lock
	if lock == nil {
		return func() {}, nil
	}
	if err := lock.lock(); err != nil {
		return nil, fmt.Errorf("audit: %w", err)
	}
	released := false
	return func() {
		if released {
			return
		}
		released = true
		// A failed unlock is not actionable: closing the descriptor drops
		// the lock as well, and the append it guarded has finished.
		_ = lock.unlock()
	}, nil
}

// adoptLocked opens the active file for append and records the identity and
// length of the file behind the descriptor. It replaces a descriptor that
// another process's rotation turned into a generation. The caller holds the
// append lock.
func (l *Logger) adoptLocked() error {
	file, err := openAppend(l.path)
	if err != nil {
		return fmt.Errorf("audit: %w", err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return fmt.Errorf("audit: %w", err)
	}
	if l.file != nil {
		_ = l.file.Close()
	}
	l.file, l.info, l.size = file, info, info.Size()
	return nil
}

// refreshLocked brings the cached tail up to date with what other processes
// wrote. The active file's length and identity are impossible to know without
// a stat, so it pays one stat per append and re-reads the last entry only when
// something changed; the common case (nobody else appended) costs nothing.
//
// The caller holds l.mu and the append lock.
func (l *Logger) refreshLocked() error {
	info, statErr := os.Stat(l.path)
	if statErr != nil && !os.IsNotExist(statErr) {
		return fmt.Errorf("audit: %w", statErr)
	}
	if statErr == nil && l.info != nil && os.SameFile(l.info, info) && info.Size() == l.size {
		// The path still names the file we hold, at the length we left it:
		// our cached seq and prev are its tail.
		return nil
	}
	if statErr != nil || l.info == nil || !os.SameFile(l.info, info) {
		// Another process rotated the log: the path names a new file while
		// our descriptor points at the generation it renamed. Appending
		// through the old descriptor would write into the middle of the
		// chain, so reopen before reading the tail.
		if err := l.adoptLocked(); err != nil {
			return err
		}
	} else {
		l.size = info.Size()
	}
	seq, prev, ok, err := lastEntryLocked(l.path)
	if err != nil {
		return err
	}
	if ok {
		l.seq, l.prev = seq, prev
	}
	return nil
}

// lastEntryLocked returns the final entry of the log at path: the tail of the
// active file, or of the newest non-empty generation when another process just
// rotated and the active file is still empty. The caller holds the append
// lock, so no line can be half written while it reads.
func lastEntryLocked(path string) (int64, string, bool, error) {
	seq, hash, ok, err := lastEntry(path)
	if err != nil || ok {
		return seq, hash, ok, err
	}
	files, err := logFiles(path)
	if err != nil {
		return 0, "", false, err
	}
	// logFiles always ends with the active file, which was just found empty.
	for index := len(files) - 2; index >= 0; index-- {
		seq, hash, ok, err := lastEntry(files[index].path)
		if err != nil || ok {
			return seq, hash, ok, err
		}
	}
	return 0, "", false, nil
}

// tailWindow is how far back lastEntry reads to find the last line. An entry
// is a few hundred bytes, so one window holds the tail unless a single entry
// is larger than this.
const tailWindow = 64 << 10

// lastEntry reads only the end of one file and decodes the last complete
// line, so a refresh costs a window rather than the whole active file.
func lastEntry(path string) (int64, string, bool, error) {
	file, err := openRead(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, "", false, nil
		}
		return 0, "", false, fmt.Errorf("audit: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return 0, "", false, fmt.Errorf("audit: %w", err)
	}
	size := info.Size()
	if size == 0 {
		return 0, "", false, nil
	}
	window := int64(tailWindow)
	if size < window {
		window = size
	}
	buffer := make([]byte, window)
	if _, err := file.ReadAt(buffer, size-window); err != nil && err != io.EOF {
		return 0, "", false, fmt.Errorf("audit: %w", err)
	}
	text := string(buffer)
	if !strings.Contains(text, "\n") && window < size {
		// A single entry larger than the window: fall back to the full
		// reader instead of decoding half a record.
		entries, err := readEntries(path)
		if err != nil {
			return 0, "", false, err
		}
		if len(entries) == 0 {
			return 0, "", false, nil
		}
		last := entries[len(entries)-1]
		return last.Seq, last.Hash, true, nil
	}
	text = strings.TrimSpace(text)
	if index := strings.LastIndexByte(text, '\n'); index >= 0 {
		text = strings.TrimSpace(text[index+1:])
	}
	if text == "" {
		// The file ends with a blank line; the entry before it is the tail.
		entries, err := readEntries(path)
		if err != nil {
			return 0, "", false, err
		}
		if len(entries) == 0 {
			return 0, "", false, nil
		}
		last := entries[len(entries)-1]
		return last.Seq, last.Hash, true, nil
	}
	var entry Entry
	if err := json.Unmarshal([]byte(text), &entry); err != nil {
		return 0, "", false, fmt.Errorf("audit: %s: %w", path, err)
	}
	return entry.Seq, entry.Hash, true, nil
}

// firstEntry reads only the beginning of one file and decodes the first
// complete line, so recording what a prune removed costs a line rather than a
// generation. A missing or empty file reports ok = false.
func firstEntry(path string) (Entry, bool, error) {
	file, err := openRead(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Entry{}, false, nil
		}
		return Entry{}, false, fmt.Errorf("audit: %w", err)
	}
	defer file.Close()
	reader := bufio.NewReader(file)
	for {
		line, readErr := reader.ReadString('\n')
		if text := strings.TrimSpace(line); text != "" {
			var entry Entry
			if err := json.Unmarshal([]byte(text), &entry); err != nil {
				return Entry{}, false, fmt.Errorf("audit: %s: %w", path, err)
			}
			return entry, true, nil
		}
		if readErr != nil {
			if readErr == io.EOF {
				return Entry{}, false, nil
			}
			return Entry{}, false, fmt.Errorf("audit: %w", readErr)
		}
	}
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
//
// The whole append — reading whatever another process wrote, deriving seq and
// prev, deciding whether to rotate, writing and syncing — runs under the
// cross-process lock. That is what keeps several processes on one chain: seq
// and prev are read from the file, not guessed from memory.
func (l *Logger) Log(kind, subject, action, detail string) (Entry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return Entry{}, fmt.Errorf("audit: the log is closed")
	}
	release, err := l.acquireLock()
	if err != nil {
		return Entry{}, err
	}
	defer release()
	if err := l.refreshLocked(); err != nil {
		return Entry{}, err
	}
	entry := l.newEntryLocked(kind, subject, action, detail)
	// Rotate before writing, inside the same lock that computed the entry
	// and the sequence number. One entry can therefore trigger at most one
	// rotation, and the entry that starts the new file still carries the
	// previous file's last hash.
	if l.maxBytes > 0 && l.size > 0 && l.wouldOverflow(entry) {
		if err := l.rotateLocked(); err != nil {
			return Entry{}, err
		}
		// Rotation may have recorded a prune, which advances the chain, so
		// the entry is built again from the tail that is current now.
		entry = l.newEntryLocked(kind, subject, action, detail)
	}
	if err := l.writeLocked(entry); err != nil {
		return Entry{}, err
	}
	return entry, nil
}

// newEntryLocked builds the next entry of the chain without writing it. The
// caller holds l.mu and the append lock.
func (l *Logger) newEntryLocked(kind, subject, action, detail string) Entry {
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
	return entry
}

// encodeEntry renders one entry as the line written to the log.
func encodeEntry(entry Entry) ([]byte, error) {
	encoded, err := json.Marshal(entry)
	if err != nil {
		return nil, fmt.Errorf("audit: %w", err)
	}
	return append(encoded, '\n'), nil
}

// wouldOverflow reports whether writing entry would push the active file past
// its limit. The caller holds l.mu and the append lock.
func (l *Logger) wouldOverflow(entry Entry) bool {
	line, err := encodeEntry(entry)
	if err != nil {
		// The caller's write reports the same error; rotating for an entry
		// that cannot be encoded would only lose the rotation.
		return false
	}
	return l.size+int64(len(line)) > l.maxBytes
}

// writeLocked appends entry to the active file, syncs it, and moves the
// cached tail. The caller holds l.mu and the append lock.
func (l *Logger) writeLocked(entry Entry) error {
	line, err := encodeEntry(entry)
	if err != nil {
		return err
	}
	if _, err := l.file.Write(line); err != nil {
		return fmt.Errorf("audit: %w", err)
	}
	// The entry counts as written only after it is durable enough to
	// survive the process; a sync failure is reported, not hidden.
	if err := l.file.Sync(); err != nil {
		return fmt.Errorf("audit: %w", err)
	}
	l.size += int64(len(line))
	l.seq = entry.Seq
	l.prev = entry.Hash
	return nil
}

// rotateLocked moves the active file to the next generation and opens a
// fresh active file. The caller holds l.mu and the cross-process lock, so no
// other process is rotating or appending at the same time: the generation
// number and the cross-file anchor cannot be computed twice.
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
	if err := l.adoptLocked(); err != nil {
		return l.rotationError(err)
	}
	if err := l.pruneLocked(); err != nil {
		return fmt.Errorf("audit: %w", err)
	}
	return nil
}

// rotationError reopens the active file after a failed rotation. Losing the
// logger for the rest of the run would hide every later decision, which is
// worse than the rotation failure itself.
func (l *Logger) rotationError(cause error) error {
	if err := l.adoptLocked(); err != nil {
		return fmt.Errorf("%w (reopen: %v)", cause, err)
	}
	return cause
}

// Close releases the file and the append lock.
func (l *Logger) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	var err error
	if l.file != nil {
		err = l.file.Close()
		l.file = nil
	}
	if l.lock != nil {
		// Closing the descriptor releases the flock as well, so nothing can
		// be left locked behind a closed logger.
		if lockErr := l.lock.close(); err == nil {
			err = lockErr
		}
		l.lock = nil
	}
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
	// Pruned says the retained chain starts after entry 1 and that the gap
	// is accounted for: a prune entry in the chain names exactly the
	// missing range, or AllowLegacyPrune accepted a log with no entry.
	Pruned bool `json:"pruned,omitempty"`
	// PruneSeq is the sequence number of the prune entry that explains the
	// gap. It is zero when no entry exists (the legacy case).
	PruneSeq int64 `json:"prune_seq,omitempty"`
	// LegacyPrune says the gap was accepted by VerifyOptions.AllowLegacyPrune
	// instead of by a prune entry, so the removal is asserted, not recorded.
	LegacyPrune bool `json:"legacy_prune,omitempty"`
}

// VerifyOptions tune how a log is checked.
type VerifyOptions struct {
	// AllowLegacyPrune accepts a retained chain that starts above entry 1
	// with no prune entry at all. A log pruned by a release that predates
	// prune entries looks exactly like a log with deleted history, so
	// accepting it is an explicit opt-in. The switch is narrow on purpose:
	// it never accepts a log whose prune entries disagree with where the
	// chain starts, because that log carries a record and was removed from
	// somewhere else.
	AllowLegacyPrune bool
}

// Verify checks a log's chain across its active file and every rotated
// generation next to it.
func Verify(path string) (Report, error) {
	return VerifyWithOptions(path, VerifyOptions{})
}

// VerifyWithOptions checks a log's chain with explicit policy choices.
func VerifyWithOptions(path string, opts VerifyOptions) (Report, error) {
	files, err := logFiles(path)
	if err != nil {
		return Report{Path: path, Problem: err.Error()}, err
	}
	report, _, err := inspectLog(path, files, opts)
	if err != nil {
		return Report{Path: path, Problem: err.Error()}, err
	}
	return report, nil
}

// inspectLog reads every generation in order and verifies the combined
// chain. It returns the entries so Open does not read the log twice.
//
// A chain that starts above entry 1 is a prune only when a prune entry names
// exactly the missing range: LastSeq == FirstSeq-1 and LastHash == the first
// entry's Prev. That check runs after the whole chain is read, because the
// entry is written to the file rotation created, i.e. further along the chain
// than the gap it describes.
func inspectLog(base string, files []logFile, opts VerifyOptions) (Report, []Entry, error) {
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
	var headFile logFile
	var head Entry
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
				headFile, head = file, entry
				report.FirstSeq = entry.Seq
				switch {
				case entry.Seq == 1:
					if entry.Prev != "" {
						return brokenReport(report, file, entry, "the first entry carries a previous hash"), all, nil
					}
				case file.index <= 1:
					// The active file is never pruned, and generation 1
					// is the start of the log. A sequence above 1 there
					// means entries disappeared rather than aged out.
					return brokenReport(report, file, entry, fmt.Sprintf("sequence jumps to %d, want 1", entry.Seq)), all, nil
				case entry.Prev == "":
					// A rotated generation always starts from the hash of
					// the entry before it; an empty Prev at sequence > 1
					// is a rewritten file, not a prune, because a pruned
					// file still carries the hash of what it replaced.
					return brokenReport(report, file, entry, "the first retained entry carries no previous hash"), all, nil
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
	if report.FirstSeq <= 1 {
		return report, all, nil
	}
	record, matched, claimed := pruneRecordFor(all, report.FirstSeq-1, head.Prev)
	switch {
	case matched:
		report.Pruned = true
		report.PruneSeq = record.Seq
		return report, all, nil
	case claimed:
		// The log carries prune entries, but not for this range: a
		// generation was removed on top of a recorded prune. Accepting it
		// would be exactly the confusion prune entries exist to prevent.
		return brokenReport(report, headFile, head, fmt.Sprintf("the prune records do not cover the missing history: the log starts at entry %d", report.FirstSeq)), all, nil
	case opts.AllowLegacyPrune:
		report.Pruned = true
		report.LegacyPrune = true
		return report, all, nil
	default:
		return brokenReport(report, headFile, head, fmt.Sprintf("history is missing and no prune record explains it: the log starts at entry %d", report.FirstSeq)), all, nil
	}
}

// pruneRecordFor looks for the prune entry that explains a chain starting at
// wantSeq with prev hash headPrev. matched reports that the entry was found;
// claimed reports that the chain carries a prune entry at all, parseable or
// not, which is what separates an old prune (no entry) from a removed
// generation (an entry that does not fit).
func pruneRecordFor(entries []Entry, wantSeq int64, headPrev string) (record Entry, matched, claimed bool) {
	for _, entry := range entries {
		if entry.Kind != KindAudit || entry.Action != ActionPrune {
			continue
		}
		claimed = true
		detail, ok := parsePruneDetail(entry.Detail)
		if !ok {
			continue
		}
		if detail.LastSeq == wantSeq && detail.LastHash == headPrev {
			return entry, true, true
		}
	}
	return Entry{}, false, claimed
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
	data, err := readShared(path)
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

// readShared reads a whole log file through openRead, so a reader never
// holds a handle that would block another process's rotation on Windows.
func readShared(path string) ([]byte, error) {
	file, err := openRead(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(file)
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

// pruneDetail is the detail of a prune entry, as JSON.
//
// It exists so a later verify can tell a deliberate prune from deleted
// history: LastSeq/LastHash must be the sequence number and hash of the last
// entry that was removed, which is exactly the Seq-1/Prev pair the first
// retained entry carries. The file names are for the operator; they are not
// what verification checks.
type pruneDetail struct {
	Files     int    `json:"files"`
	FirstFile string `json:"first_file"`
	LastFile  string `json:"last_file"`
	FirstSeq  int64  `json:"first_seq"`
	LastSeq   int64  `json:"last_seq"`
	LastHash  string `json:"last_hash"`
}

// parsePruneDetail decodes a prune entry's detail. A detail that does not
// parse cannot explain a gap, but the entry still counts as a prune claim: a
// damaged claim must not look like "no claim at all".
func parsePruneDetail(text string) (pruneDetail, bool) {
	var detail pruneDetail
	if err := json.Unmarshal([]byte(text), &detail); err != nil {
		return pruneDetail{}, false
	}
	if detail.LastSeq < 1 || detail.LastHash == "" {
		return pruneDetail{}, false
	}
	return detail, true
}

// pruneLocked deletes the oldest rotated generations beyond keepFiles and
// records the deletion in the chain before removing anything.
//
// The record is appended to the active file the caller just created, so it
// lives inside the retained chain and the next rotation carries it along. It
// is written first on purpose: deleting without a record would make the
// removal indistinguishable from an attacker dropping a generation, and a
// failed write must not delete. The caller holds l.mu and the cross-process
// lock, so no other process can rotate, append or prune in between.
func (l *Logger) pruneLocked() error {
	keep := l.keepFiles
	if keep <= 0 {
		return nil
	}
	files, err := logFiles(l.path)
	if err != nil {
		return err
	}
	rotated := files[:len(files)-1]
	if len(rotated) <= keep {
		return nil
	}
	doomed := rotated[:len(rotated)-keep]
	first, ok, err := firstEntry(doomed[0].path)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("prune: %s has no entries to account for", doomed[0].path)
	}
	// lastEntry is the tail of the entry the retained chain links back to.
	lastSeq, lastHash, ok, err := lastEntry(doomed[len(doomed)-1].path)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("prune: %s has no entries to account for", doomed[len(doomed)-1].path)
	}
	detail, err := json.Marshal(pruneDetail{
		Files:     len(doomed),
		FirstFile: filepath.Base(doomed[0].path),
		LastFile:  filepath.Base(doomed[len(doomed)-1].path),
		FirstSeq:  first.Seq,
		LastSeq:   lastSeq,
		LastHash:  lastHash,
	})
	if err != nil {
		return fmt.Errorf("prune: %w", err)
	}
	record := l.newEntryLocked(KindAudit, filepath.Base(l.path), ActionPrune, string(detail))
	if err := l.writeLocked(record); err != nil {
		return fmt.Errorf("prune: recording the removal: %w", err)
	}
	for _, file := range doomed {
		if err := os.Remove(file.path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("%s: %w", file.path, err)
		}
	}
	return nil
}
