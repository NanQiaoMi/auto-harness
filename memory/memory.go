package memory

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Defaults for a Manager.
const (
	defaultMaxRecords = 2000
	defaultHalfLife   = 30 * 24 * time.Hour
	// DefaultRecallLimit is how many notes one prompt recalls.
	DefaultRecallLimit = 5
	// DefaultRecallTokens bounds the recalled block.
	DefaultRecallTokens = 800
)

// Options configures a Manager.
type Options struct {
	// Dir is the directory holding the JSONL files. It is created with
	// 0700 permissions when missing.
	Dir string
	// ProjectRoot identifies the project scope. It is usually the git
	// top-level directory; a plain project directory also works.
	ProjectRoot string
	// SessionID identifies the session scope.
	SessionID string
	// MaxRecords caps each scope. The oldest note is evicted first.
	MaxRecords int
	// HalfLife is how quickly a note's recency weight halves.
	HalfLife time.Duration
	// Now is injectable for tests.
	Now func() time.Time
}

// Manager is the whole memory surface: the store, its index, and the
// scope identities of the current run.
type Manager struct {
	store    *Store
	index    *Index
	maxRecs  int
	halfLife time.Duration
	now      func() time.Time

	userKey    string
	projectKey string
	sessionKey string

	// mu serializes writes and forgets so a dedupe check and the
	// append cannot interleave. Reads use the index's own lock.
	mu sync.Mutex
}

// New opens the store and rebuilds the index. Missing files are simply
// empty scopes.
func New(opts Options) (*Manager, error) {
	if strings.TrimSpace(opts.Dir) == "" {
		return nil, fmt.Errorf("memory: directory is required")
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	halfLife := opts.HalfLife
	if halfLife <= 0 {
		halfLife = defaultHalfLife
	}
	maxRecs := opts.MaxRecords
	if maxRecs <= 0 {
		maxRecs = defaultMaxRecords
	}
	store, err := openStore(opts.Dir, now)
	if err != nil {
		return nil, err
	}
	m := &Manager{
		store:      store,
		index:      newIndex(),
		maxRecs:    maxRecs,
		halfLife:   halfLife,
		now:        now,
		userKey:    "user",
		projectKey: projectFileKey(opts.ProjectRoot),
		sessionKey: sessionFileKey(opts.SessionID),
	}
	nowTime := now()
	for _, key := range m.keys() {
		for _, rec := range store.records(key) {
			if rec.Expired(nowTime) {
				continue
			}
			m.index.Add(rec)
		}
	}
	return m, nil
}

// SetSession switches the session scope, e.g. after /resume. Notes from
// the previous session stay on disk but leave the index; the new
// session's notes join it.
func (m *Manager) SetSession(id string) error {
	if m == nil {
		return nil
	}
	key := sessionFileKey(id)
	m.mu.Lock()
	defer m.mu.Unlock()
	if key == m.sessionKey {
		return nil
	}
	for _, rec := range m.store.records(m.sessionKey) {
		m.index.Remove(rec.ID)
	}
	m.sessionKey = key
	now := m.now()
	for _, rec := range m.store.records(key) {
		if !rec.Expired(now) {
			m.index.Add(rec)
		}
	}
	return nil
}

// Dir returns the memory directory.
func (m *Manager) Dir() string {
	if m == nil || m.store == nil {
		return ""
	}
	return m.store.Dir()
}

func (m *Manager) keys() []string {
	return []string{m.userKey, m.projectKey, m.sessionKey}
}

func (m *Manager) keyFor(scope Scope) string {
	switch scope {
	case ScopeUser:
		return m.userKey
	case ScopeSession:
		return m.sessionKey
	default:
		return m.projectKey
	}
}

// Write validates, dedupes and stores one note. The second result says
// whether a new note was created; a duplicate returns the existing one
// and false.
func (m *Manager) Write(rec Record) (Record, bool, error) {
	prepared, err := prepare(rec, m.now())
	if err != nil {
		return Record{}, false, err
	}
	key := m.keyFor(prepared.Scope)
	hash := textHash(prepared.Text)

	m.mu.Lock()
	defer m.mu.Unlock()
	if existing, ok := m.store.find(key, hash); ok {
		return existing, false, nil
	}
	if err := m.store.append(key, prepared); err != nil {
		return Record{}, false, err
	}
	m.index.Add(prepared)
	m.evictLocked(key)
	return prepared, true, nil
}

// evictLocked enforces the per-scope cap by dropping the oldest notes.
func (m *Manager) evictLocked(key string) {
	for m.store.count(key) > m.maxRecs {
		oldest, ok := m.store.oldest(key)
		if !ok {
			return
		}
		if _, _, err := m.store.remove(key, oldest.ID); err != nil {
			return
		}
		m.index.Remove(oldest.ID)
	}
}

// Forget deletes one note by id, wherever it lives.
func (m *Manager) Forget(id string) (Record, bool, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return Record{}, false, fmt.Errorf("memory: id is required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, key := range m.keys() {
		removed, ok, err := m.store.remove(key, id)
		if err != nil {
			return Record{}, false, err
		}
		if ok {
			m.index.Remove(id)
			return removed, true, nil
		}
	}
	return Record{}, false, nil
}

// Search ranks notes for a query. An empty scope means every scope.
func (m *Manager) Search(query string, scope Scope, limit int) []Hit {
	if m == nil || m.index == nil || strings.TrimSpace(query) == "" {
		return nil
	}
	allowed := allScopes()
	if scope.Valid() {
		allowed = map[Scope]bool{scope: true}
	}
	return m.index.Search(query, m.now(), m.halfLife, allowed, limit)
}

// Recall returns the notes worth putting in front of the model for one
// prompt, trimmed to a token budget. It returns nothing for an empty
// prompt so an image-only or blank turn costs no recall.
func (m *Manager) Recall(query string, limit, maxTokens int) []Hit {
	if limit <= 0 {
		limit = DefaultRecallLimit
	}
	if maxTokens <= 0 {
		maxTokens = DefaultRecallTokens
	}
	hits := m.Search(query, "", limit)
	if len(hits) == 0 {
		return nil
	}
	out := make([]Hit, 0, len(hits))
	used := 0
	for _, hit := range hits {
		cost := EstimateTokens(hit.Record.Text)
		if len(out) > 0 && used+cost > maxTokens {
			break
		}
		out = append(out, hit)
		used += cost
	}
	return out
}

// List returns notes newest first. An empty scope means every scope.
func (m *Manager) List(scope Scope, limit int) []Record {
	if m == nil || m.store == nil {
		return nil
	}
	if limit <= 0 {
		limit = 50
	}
	now := m.now()
	var out []Record
	for _, key := range m.keys() {
		for _, rec := range m.store.records(key) {
			if rec.Expired(now) {
				continue
			}
			if scope.Valid() && rec.Scope != scope {
				continue
			}
			out = append(out, rec)
		}
	}
	sort.Slice(out, func(a, b int) bool {
		if !out[a].CreatedAt.Equal(out[b].CreatedAt) {
			return out[a].CreatedAt.After(out[b].CreatedAt)
		}
		return out[a].ID < out[b].ID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// Close releases the store. Nothing is buffered, so it only drops the
// loaded scopes; it exists so the runtime can treat lifetime uniformly.
func (m *Manager) Close() error {
	return nil
}

func projectFileKey(root string) string {
	root = strings.TrimSpace(root)
	if root == "" {
		return "project-default"
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	sum := sha256.Sum256([]byte(filepath.Clean(root)))
	return "project-" + hex.EncodeToString(sum[:])[:12]
}

func sessionFileKey(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return "session-default"
	}
	var b strings.Builder
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	key := strings.Trim(b.String(), "-.")
	if key == "" {
		return "session-default"
	}
	if len(key) > 80 {
		key = key[:80]
	}
	return "session-" + key
}
