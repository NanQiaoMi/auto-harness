// Package session provides durable conversation state, modeled after
// pi-durable: JSONL transcripts whose entries form a tree, so a
// conversation can branch inside one file or be forked into a new one.
package session

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/todo"
)

// ErrNotFound reports that a session id names no file on disk.
//
// A caller that turns a failed load into an answer for someone else (the HTTP
// service does: "you named a session that does not exist" is a 404, a broken
// transcript is not) tells the two apart with errors.Is. The message stays
// short because it is wrapped as `session <id>: no such session`.
var ErrNotFound = errors.New("no such session")

// DefaultDir is the per-user session store location.
func DefaultDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ".harness/sessions"
	}
	return filepath.Join(home, ".harness", "sessions")
}

// Meta describes a session file.
type Meta struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	Model     string    `json:"model,omitempty"`
	// ParentSession is the path of the session this one was forked from.
	ParentSession string `json:"parent_session,omitempty"`
	// Name is the user-assigned display name.
	Name string `json:"name,omitempty"`
}

// Session is a persisted conversation transcript.
//
// Messages are appended to the current branch of the tree. Moving the
// leaf (Tree.SetLeaf) and appending again starts a new branch; the
// abandoned branch stays in the file.
type Session struct {
	mu   sync.Mutex
	Meta Meta
	// Messages is the in-memory transcript of the current branch.
	Messages []llm.Message
	// Path is the JSONL file backing this session.
	Path string

	// tree holds the entry tree. A v1 file is migrated into a tree while
	// it is read, so the tree is nil only if the file holds no records
	// this reader understands.
	tree *Tree
	// legacy marks a session that was loaded from the v1 linear format.
	// Its file still holds kind-keyed records and has no handle yet: the
	// rewrite to the tree format runs just before the first write (see
	// ensureWritable), so Load never rewrites a file it is only reading.
	legacy bool
	// legacySize is the size of the v1 file when Load read it. The
	// rewrite refuses to run when the size changed since, so a record
	// another writer appended is not silently dropped.
	legacySize int64
	// migrateErr is set once the v1 rewrite failed. The session stays
	// readable but read-only: every write returns this error instead of
	// appending to a file that still holds the old format.
	migrateErr error

	file *os.File
}

// packageClock is the time source for session creation. Production reads
// time.Now; tests replace it with a fixed function so a session can be created
// in a clock tick the host would never reproduce on demand.
//
// The clock is behind a lock rather than a plain variable because the package
// has no rule against concurrent session creation: a test that swaps the clock
// while a concurrent goroutine creates a session must not race.
var (
	packageClockMu sync.RWMutex
	packageClock   = time.Now
)

// now returns the current time from the package clock.
func now() time.Time {
	packageClockMu.RLock()
	defer packageClockMu.RUnlock()
	return packageClock()
}

const (
	// idTimeLayout is the timestamp prefix of a session ID. Its width is
	// fixed, so plain string order stays time order.
	idTimeLayout = "20060102-150405.000000000"
	// idRandomBytes is the width of the random suffix. Eight bytes give 64
	// bits: even a directory with a million sessions will not collide in
	// practice, and the ID stays short enough to paste into -session.
	idRandomBytes = 8
)

// newSessionID builds a sortable, collision-resistant session ID.
//
// The prefix is the timestamp earlier releases used on its own. Windows' system
// clock can return the same value for two sessions started within one tick,
// which made the bare timestamp collide and the exclusive create fail with
// "file exists"; concurrent child sessions could hit the same race on any
// platform. The random suffix removes the shared key instead of retrying on
// it. It is fixed-width lowercase hex, so comparing two IDs still compares
// timestamps first; old timestamp-only IDs remain valid names and sort
// alongside the new ones.
func newSessionID(at time.Time) (string, error) {
	var suffix [idRandomBytes]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", fmt.Errorf("session: generate session id: %w", err)
	}
	return at.UTC().Format(idTimeLayout) + "-" + hex.EncodeToString(suffix[:]), nil
}

// New creates a session with a fresh ID (timestamp-based, sortable).
func New(dir, model string) (*Session, error) {
	return newSession(dir, model, "", "")
}

// NewChild creates a fresh session whose header records the session
// that delegated the work. The child starts with an empty transcript:
// delegation is a fresh context, not a copy of the parent's history.
func NewChild(dir, model, parentSession, name string) (*Session, error) {
	return newSession(dir, model, parentSession, name)
}

func newSession(dir, model, parentSession, name string) (*Session, error) {
	if dir == "" {
		dir = DefaultDir()
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	// One clock read names the session and stamps its header: two reads could
	// straddle a tick and record a creation time that does not match the ID.
	at := now().UTC()
	id, err := newSessionID(at)
	if err != nil {
		return nil, err
	}
	s := &Session{
		Meta: Meta{
			ID:            id,
			CreatedAt:     at,
			Model:         model,
			ParentSession: parentSession,
			Name:          name,
		},
		Path: filepath.Join(dir, id+".jsonl"),
	}
	s.tree = NewTree(Header{
		Type:          "session",
		Version:       VersionTree,
		ID:            id,
		Timestamp:     s.Meta.CreatedAt,
		ParentSession: parentSession,
	})
	if err := s.open(true); err != nil {
		return nil, err
	}
	// Record the starting model as an entry so a resumed session
	// knows which model it was using.
	if model != "" {
		if err := s.appendEntry(&Entry{Type: EntryModelChange, Model: model}); err != nil {
			s.Close()
			return nil, err
		}
	}
	if name != "" {
		if err := s.appendEntry(&Entry{Type: EntrySessionInfo, Name: name}); err != nil {
			s.Close()
			return nil, err
		}
	}
	return s, nil
}

// Load opens an existing session by ID.
//
// The first line decides the format. A header that declares a version
// is read with the rules of that version; a header without the key is
// the current format, and a file that opens with a kind-keyed record is
// the legacy linear format (v1). In every case the in-memory session is
// the current format, and the file itself is never rewritten by Load: a
// v1 file is rewritten once, just before the first append.
func Load(dir, id string) (*Session, error) {
	if dir == "" {
		dir = DefaultDir()
	}
	path := filepath.Join(dir, id+".jsonl")
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("session %s: %w", id, ErrNotFound)
		}
		return nil, fmt.Errorf("session %s: %w", id, err)
	}
	defer f.Close()

	s := &Session{Path: path}
	if info, statErr := f.Stat(); statErr == nil {
		s.legacySize = info.Size()
	}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)

	var legacy []llm.Message
	legacyHeader := Header{}
	legacyFirst := true
	first := true
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		// Peek at the type to tell the formats apart.
		var probe struct {
			Type  string `json:"type"`
			Kind  string `json:"kind"`
			Entry *Entry `json:"-"`
		}
		if err := json.Unmarshal([]byte(line), &probe); err != nil {
			return nil, fmt.Errorf("session %s: line %d: bad record: %w", id, lineNo, err)
		}
		switch {
		case probe.Type == "session":
			// The header is the first record of a tree-format file. A
			// second one would silently reset the tree, so it is an error
			// rather than a fresh start.
			if !first {
				return nil, fmt.Errorf("session %s: line %d: header after the first record", id, lineNo)
			}
			var h Header
			if err := json.Unmarshal([]byte(line), &h); err != nil {
				return nil, fmt.Errorf("session %s: line %d: bad header: %w", id, lineNo, err)
			}
			if err := checkHeaderVersion(id, lineNo, h); err != nil {
				return nil, err
			}
			legacyHeader = h
			s.Meta.ID = h.ID
			s.Meta.CreatedAt = h.Timestamp
			s.Meta.ParentSession = h.ParentSession
			// A version 1 header announces the linear format: its records
			// are kind-keyed, so the tree is built from them after the
			// scan, not from this header.
			if h.Version != VersionLinear {
				// The file may be older, the in-memory tree is current.
				h.Version = VersionTree
				s.tree = NewTree(h)
			}
		case probe.Type != "":
			// A tree entry.
			if s.tree == nil {
				return nil, fmt.Errorf("session %s: line %d: entry before header", id, lineNo)
			}
			var e Entry
			if err := json.Unmarshal([]byte(line), &e); err != nil {
				return nil, fmt.Errorf("session %s: line %d: bad entry: %w", id, lineNo, err)
			}
			s.tree.Append(&e)
			if e.Type == EntrySessionInfo && e.Name != "" {
				s.Meta.Name = e.Name
			}
		case probe.Kind == "meta":
			if s.tree != nil {
				return nil, fmt.Errorf("session %s: line %d: legacy record in a tree-format session", id, lineNo)
			}
			// Legacy v1 meta record.
			var rec struct {
				Meta *Meta `json:"meta"`
			}
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				return nil, fmt.Errorf("session %s: line %d: bad meta: %w", id, lineNo, err)
			}
			if rec.Meta != nil {
				s.Meta = *rec.Meta
			}
			legacyFirst = false
		case probe.Kind == "message":
			if s.tree != nil {
				return nil, fmt.Errorf("session %s: line %d: legacy record in a tree-format session", id, lineNo)
			}
			var rec struct {
				Message *llm.Message `json:"message"`
			}
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				return nil, fmt.Errorf("session %s: line %d: bad message: %w", id, lineNo, err)
			}
			if rec.Message != nil {
				legacy = append(legacy, *rec.Message)
			}
			legacyFirst = false
		default:
			return nil, fmt.Errorf("session %s: line %d: unknown record", id, lineNo)
		}
		first = false
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("session %s: %w", id, err)
	}

	if s.tree == nil {
		// A legacy linear session: migrate it into a tree.
		if legacyFirst && len(legacy) == 0 && legacyHeader.Type == "" {
			return nil, fmt.Errorf("session %s: empty transcript", id)
		}
		h := Header{
			Type:          "session",
			Version:       VersionTree,
			ID:            s.Meta.ID,
			Timestamp:     s.Meta.CreatedAt,
			ParentSession: s.Meta.ParentSession,
		}
		if legacyHeader.ID != "" {
			h.ID = legacyHeader.ID
			h.Timestamp = legacyHeader.Timestamp
		}
		if h.ParentSession == "" {
			h.ParentSession = legacyHeader.ParentSession
		}
		s.tree = NewTree(h)
		for _, m := range legacy {
			s.tree.AppendMessage(m)
		}
		s.legacy = true
	}

	// The model comes from the session info entry when present.
	s.Messages = s.tree.Messages()
	if s.Meta.Model == "" {
		s.Meta.Model = s.currentModel()
	}
	if s.legacy {
		// The file still holds the v1 records; it is rewritten by the
		// migration on the first write, which is also when the file is
		// opened for appending.
		return s, nil
	}
	if err := s.open(false); err != nil {
		return nil, err
	}
	return s, nil
}

// checkHeaderVersion validates the format version a session header
// declares.
//
// Only versions this build knows are accepted. A newer file read with
// older rules loses entries or invents them, so it is refused rather
// than guessed at.
func checkHeaderVersion(id string, lineNo int, h Header) error {
	switch {
	case h.Version == 0 || h.Version == VersionTree:
		// No key, or the current format. A headerless file is the
		// legacy format and is handled before reaching here.
		return nil
	case h.Version == VersionLinear:
		// A version 1 header: its records are kind-keyed and are
		// migrated into the tree below, exactly like a headerless v1
		// file.
		return nil
	case h.Version > VersionTree:
		return fmt.Errorf("session %s: line %d: this session is from a newer harness: file format version %d, this build reads up to %d",
			id, lineNo, h.Version, VersionTree)
	default:
		return fmt.Errorf("session %s: line %d: format version %d is not valid", id, lineNo, h.Version)
	}
}

// open opens the backing file for appending. When create is set, the
// file is created exclusively and the header written.
func (s *Session) open(create bool) error {
	flags := os.O_APPEND | os.O_WRONLY
	if create {
		flags |= os.O_CREATE | os.O_EXCL
	}
	f, err := os.OpenFile(s.Path, flags, 0o644)
	if err != nil {
		return err
	}
	s.file = f
	if create {
		h := s.tree.Header()
		data, err := json.Marshal(h)
		if err != nil {
			f.Close()
			return err
		}
		if _, err := f.Write(append(data, '\n')); err != nil {
			f.Close()
			return err
		}
	}
	return nil
}

// writeRecord writes one JSONL line.
//
// The file has to be open already: a session loaded from v1 has no handle
// until ensureWritable migrates it. Every ordinary writer goes through
// appendEntry, which runs ensureWritable first; the one bare call is Fork's
// copy loop, which writes entries into the file it has just created.
func (s *Session) writeRecord(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.file.Write(append(data, '\n'))
	return err
}

// appendEntry is the one write path of the session file.
//
// The order it fixes is the invariant every writer relies on: make the file
// writable (a v1 transcript is migrated here), change the in-memory tree,
// and only then append the record. A migration that fails therefore leaves
// the tree and the leaf exactly as they were, rather than an in-memory entry
// the file does not have — which is what a writer that reached for
// writeRecord directly produced.
//
// Callers hold s.mu.
func (s *Session) appendEntry(e *Entry) error {
	if s.tree == nil {
		return fmt.Errorf("session: no tree")
	}
	if err := s.ensureWritable(); err != nil {
		return err
	}
	return s.appendWritableEntry(e)
}

// appendWritableEntry adds an entry to the tree and writes it.
//
// It exists for the one writer that has to change the tree between the two
// steps — SetLeaf moves the leaf before the pointer entry is written — so
// that writer calls ensureWritable itself and then this. Every other writer
// uses appendEntry.
//
// Callers hold s.mu and have already run ensureWritable.
func (s *Session) appendWritableEntry(e *Entry) error {
	s.tree.Append(e)
	return s.writeRecord(e)
}

// Append adds messages to the current branch and persists them.
//
// A session loaded from the v1 linear format is rewritten as a tree
// first: appending a tree entry to a v1 file would produce a transcript
// that the next Load rejects.
func (s *Session) Append(msgs ...llm.Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Fail before the first side effect: persistImages writes blobs into the
	// session directory, which a session that cannot be written should not
	// start doing. Every entry is still written through appendEntry, which
	// repeats the check for the entries after the first.
	if err := s.ensureWritable(); err != nil {
		return err
	}
	for _, m := range msgs {
		var err error
		m, err = s.persistImages(m)
		if err != nil {
			return err
		}
		e := &Entry{Type: EntryMessage, Message: &m}
		if err := s.appendEntry(e); err != nil {
			return err
		}
		s.Messages = append(s.Messages, m)
	}
	return nil
}

// Tree returns the session's entry tree.
func (s *Session) Tree() *Tree {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tree
}

// SetModel records the model in the session going forward. The change
// is persisted as a model-change entry, so a resumed session knows
// which model it was using (pi's ModelChangeEntry).
func (s *Session) SetModel(model string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Meta.Model == model {
		return
	}
	e := &Entry{Type: EntryModelChange, Model: model}
	// The write comes first so a session whose file cannot be written keeps
	// reporting the model the file actually holds. SetModel has no error to
	// return, so a failure stays silent here; the next successful write
	// records the change.
	if err := s.appendEntry(e); err != nil {
		return
	}
	s.Meta.Model = model
}

// SetName assigns a display name to the session, recorded as an entry
// so it survives reloads.
func (s *Session) SetName(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := &Entry{Type: EntrySessionInfo, Name: name}
	if err := s.appendEntry(e); err != nil {
		return err
	}
	s.Meta.Name = name
	return nil
}

// SetTodos replaces the session's task plan.
//
// The change is persisted as a full snapshot, so a reload restores
// exactly what the model last saw. The list is normalized and validated
// first: the tool validates too, but the session is the last line of
// defence for its own file format.
func (s *Session) SetTodos(items []todo.Item) error {
	normalized := todo.Normalize(items)
	if err := todo.Validate(normalized); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e := &Entry{Type: EntryTodo, Todos: append([]todo.Item(nil), normalized...)}
	return s.appendEntry(e)
}

// Todos returns the task plan snapshot for the current branch.
func (s *Session) Todos() []todo.Item {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tree == nil {
		return nil
	}
	return s.tree.CurrentTodos()
}

// TodoContext returns the compact tail block for the current plan, or
// an empty string when there is no plan.
func (s *Session) TodoContext() string {
	return todo.ContextBlock(s.Todos())
}

// currentModel returns the model named by the latest model-change entry.
func (s *Session) currentModel() string {
	var model string
	for _, e := range s.tree.Entries() {
		if e.Type == EntryModelChange && e.Model != "" {
			model = e.Model
		}
	}
	return model
}

// Close flushes and closes the underlying file.
func (s *Session) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file == nil {
		return nil
	}
	err := s.file.Close()
	s.file = nil
	return err
}

// Info summarizes a session file for listings.
type Info struct {
	ID        string
	CreatedAt time.Time
	Model     string
	Path      string
	Messages  int
	// Branches is the number of branch tips in the session.
	Branches int
	// Name is the user-assigned display name.
	Name string
	// ParentSession is the source of a forked session.
	ParentSession string
}

// List returns all sessions in dir, newest first.
func List(dir string) ([]Info, error) {
	if dir == "" {
		dir = DefaultDir()
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Info
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".jsonl") {
			continue
		}
		info := inspectFile(filepath.Join(dir, ent.Name()))
		if info.ID != "" {
			out = append(out, info)
		}
	}
	// Two sessions can share a creation time (Windows' clock ticks coarsely),
	// so the ID breaks the tie: the order is then the same on every call
	// instead of whatever the directory listing happened to return.
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	return out, nil
}

// inspectFile reads a session file's summary without loading it fully.
func inspectFile(path string) Info {
	id := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	info := Info{ID: id, Path: path}
	f, err := os.Open(path)
	if err != nil {
		return Info{}
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	var parents []string
	childCount := map[string]int{}
	for scanner.Scan() {
		var probe struct {
			Type      string `json:"type"`
			Kind      string `json:"kind"`
			Version   int    `json:"version"`
			ID        string `json:"id"`
			Timestamp string `json:"timestamp"`
			At        string `json:"at"`
			ParentID  string `json:"parentId"`
			Entry     *Entry `json:"-"`
		}
		if json.Unmarshal(scanner.Bytes(), &probe) != nil {
			continue
		}
		if probe.Type == "session" {
			if probe.ID != "" {
				info.ID = probe.ID
			}
			ts := probe.Timestamp
			if ts == "" {
				ts = probe.At
			}
			if t, err := time.Parse(time.RFC3339, ts); err == nil {
				info.CreatedAt = t
			}
			continue
		}
		if probe.Kind == "meta" {
			var rec struct {
				Meta *Meta `json:"meta"`
			}
			if json.Unmarshal(scanner.Bytes(), &rec) == nil && rec.Meta != nil {
				info.CreatedAt = rec.Meta.CreatedAt
				info.Model = rec.Meta.Model
				info.Name = rec.Meta.Name
				info.ParentSession = rec.Meta.ParentSession
			}
			continue
		}
		if probe.Kind == "message" {
			info.Messages++
			continue
		}
		// A tree entry: track parents to count branch tips.
		var e Entry
		if json.Unmarshal(scanner.Bytes(), &e) != nil || e.ID == "" {
			continue
		}
		if e.Type == EntryMessage {
			info.Messages++
		}
		if e.Type == EntryModelChange && e.Model != "" {
			info.Model = e.Model
		}
		if e.Type == EntrySessionInfo && e.Name != "" {
			info.Name = e.Name
		}
		if e.ParentID != "" {
			childCount[e.ParentID]++
		}
		parents = append(parents, e.ID)
	}
	// The branch tips are the entries that are nobody's parent.
	info.Branches = 0
	for _, id := range parents {
		if childCount[id] == 0 {
			info.Branches++
		}
	}
	if info.Branches == 0 && len(parents) > 0 {
		info.Branches = 1
	}
	return info
}
