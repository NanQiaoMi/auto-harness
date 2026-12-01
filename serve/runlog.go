package serve

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// Run statuses, as they appear in the journal and in the JSON API.
const (
	// StatusRunning means the process that owns the run has not written its
	// ending yet. A status of running that survives a restart is a lie: the
	// run is rewritten as interrupted on load.
	StatusRunning = "running"
	// StatusFinished is a run that ended without an error.
	StatusFinished = "finished"
	// StatusFailed is a run that ended with an error.
	StatusFailed = "failed"
	// StatusInterrupted is a run whose process died before it could end.
	StatusInterrupted = "interrupted"
)

// ErrRunHistory is what a restored run answers to anything that would drive
// it. The HTTP handlers translate it to 410 Gone.
var ErrRunHistory = errors.New("run history is read-only: the process that owned this run is gone; start a new run")

const (
	// RunLogFile is the journal's file name inside Options.RunsDir.
	RunLogFile = "runs.jsonl"
	// runLogVersion is the entry schema version. A reader skips entries
	// written by a newer server instead of guessing what they mean.
	runLogVersion = 1
	// promptSummaryLimit bounds the prompt text kept in the journal. The
	// journal records what a run was about; the full prompt is already in the
	// session transcript.
	promptSummaryLimit = 200
	// maxRunLogLine bounds one line while loading, so a corrupt file cannot
	// make the reader allocate without limit.
	maxRunLogLine = 1 << 20
)

// DefaultRunsDir is where the run journal lives.
//
// The serve package has no data directory of its own, so the journal sits
// beside the session store it describes: ~/.harness/runs next to
// ~/.harness/sessions. The file inside it is RunLogFile.
func DefaultRunsDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".harness", "runs")
	}
	return filepath.Join(home, ".harness", "runs")
}

// runEntry is one line of the run journal: a complete snapshot of one run's
// metadata.
//
// The journal is append-only, so a run appears more than once — once when it
// starts and once when it ends — and the reader folds the lines in order, the
// last one winning. Nothing here is the event stream: those records stay in
// the session file, which is already the durable copy and does not need a
// second one.
type runEntry struct {
	Version    int        `json:"v"`
	RunID      string     `json:"run_id"`
	SessionID  string     `json:"session_id,omitempty"`
	Kind       string     `json:"kind,omitempty"`
	Prompt     string     `json:"prompt,omitempty"`
	Status     string     `json:"status"`
	StartedAt  time.Time  `json:"started_at"`
	EndedAt    *time.Time `json:"ended_at,omitempty"`
	StopReason string     `json:"stop_reason,omitempty"`
	Error      string     `json:"error,omitempty"`
	// Records is how many event records the run produced. It is a count, not
	// the records themselves.
	Records int `json:"records"`
}

// valid reports whether a parsed line is an entry this server can use.
func (e runEntry) valid() bool {
	if e.RunID == "" || e.Version > runLogVersion {
		return false
	}
	switch e.Status {
	case StatusRunning, StatusFinished, StatusFailed, StatusInterrupted:
		return true
	default:
		return false
	}
}

// runLog is the append-only journal of run metadata.
//
// Every append is a single write on a file opened with O_APPEND, so a process
// killed mid-write can leave at most one torn line at the end and never a
// partially rewritten file. Each append is synced: a run produces two lines
// (start and end), not one per event, so the cost is bounded.
type runLog struct {
	path     string
	skipped  atomic.Int64
	failures atomic.Int64

	mu   sync.Mutex
	file *os.File
}

// openRunLog opens the journal in dir, creating the directory and file when
// they are missing, and returns the folded entries in first-appearance order.
func openRunLog(dir string) (*runLog, []runEntry, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, nil, fmt.Errorf("serve: create run directory %q: %w", dir, err)
	}
	path := filepath.Join(dir, RunLogFile)
	entries, skipped, err := readRunLog(path)
	if err != nil {
		return nil, nil, err
	}
	// O_RDWR so a hand-written or torn final line can be inspected before the
	// first append; O_APPEND so writes never rewrite earlier lines.
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		return nil, nil, fmt.Errorf("serve: open run journal %q: %w", path, err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, nil, fmt.Errorf("serve: stat run journal %q: %w", path, err)
	}
	if err := ensureTrailingNewline(file, info.Size()); err != nil {
		_ = file.Close()
		return nil, nil, fmt.Errorf("serve: repair run journal %q: %w", path, err)
	}
	journal := &runLog{path: path, file: file}
	journal.skipped.Store(int64(skipped))
	return journal, entries, nil
}

// ensureTrailingNewline separates a hand-written or torn final line from the
// lines this process appends. Without it the next append would glue itself to
// the last line and corrupt both.
func ensureTrailingNewline(file *os.File, size int64) error {
	if size == 0 {
		return nil
	}
	last := make([]byte, 1)
	if _, err := file.ReadAt(last, size-1); err != nil {
		return err
	}
	if last[0] == '\n' {
		return nil
	}
	_, err := file.Write([]byte("\n"))
	return err
}

// readRunLog parses the journal one line at a time.
//
// A truncated or otherwise unusable line is skipped and counted: a process
// killed mid-append must cost its last line, not the whole history. Later
// lines for one run replace earlier ones, and a run keeps the position of its
// first appearance so the list stays in creation order.
func readRunLog(path string) ([]runEntry, int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, 0, nil
		}
		return nil, 0, fmt.Errorf("serve: read run journal %q: %w", path, err)
	}
	entries := make([]runEntry, 0, 16)
	positions := make(map[string]int)
	skipped := 0
	for _, line := range bytes.Split(data, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		if len(line) > maxRunLogLine {
			skipped++
			continue
		}
		var entry runEntry
		if err := json.Unmarshal(line, &entry); err != nil {
			skipped++
			continue
		}
		if !entry.valid() {
			skipped++
			continue
		}
		if position, seen := positions[entry.RunID]; seen {
			entries[position] = entry
			continue
		}
		positions[entry.RunID] = len(entries)
		entries = append(entries, entry)
	}
	return entries, skipped, nil
}

// append writes one snapshot.
//
// The whole line goes out in one Write: a regular file opened with O_APPEND
// takes a short single write atomically, so a reader never sees half of one
// line glued to another. Sync then makes the line survive the process, not
// only the page cache.
func (l *runLog) append(entry runEntry) error {
	if l == nil {
		return nil
	}
	entry.Version = runLogVersion
	data, err := json.Marshal(entry)
	if err != nil {
		l.failures.Add(1)
		return fmt.Errorf("serve: encode run entry: %w", err)
	}
	data = append(data, '\n')
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return errors.New("serve: run journal is closed")
	}
	if _, err := l.file.Write(data); err != nil {
		l.failures.Add(1)
		return fmt.Errorf("serve: write run journal %q: %w", l.path, err)
	}
	if err := l.file.Sync(); err != nil {
		l.failures.Add(1)
		return fmt.Errorf("serve: sync run journal %q: %w", l.path, err)
	}
	return nil
}

// close releases the file. Appends after it fail without touching the disk.
func (l *runLog) close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}

// skippedCount is how many lines the last load could not use.
func (l *runLog) skippedCount() int {
	if l == nil {
		return 0
	}
	return int(l.skipped.Load())
}

// failureCount is how many appends or syncs failed.
func (l *runLog) failureCount() int {
	if l == nil {
		return 0
	}
	return int(l.failures.Load())
}

// summarizePrompt trims a prompt to what a list needs: one line, at most
// promptSummaryLimit runes. The journal records what a run was about; the full
// text is already in the session transcript.
func summarizePrompt(prompt string) string {
	text := strings.Join(strings.Fields(prompt), " ")
	if utf8.RuneCountInString(text) <= promptSummaryLimit {
		return text
	}
	runes := []rune(text)
	return string(runes[:promptSummaryLimit]) + "..."
}

// statusForResult maps an outcome to the journal's status vocabulary.
func statusForResult(result Result) string {
	if result.Error != "" {
		return StatusFailed
	}
	return StatusFinished
}
