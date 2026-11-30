package knowledge

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/NanQiaoMi/auto-harness/textutil"
	"github.com/NanQiaoMi/auto-harness/web"
)

// Limits and defaults.
const (
	// DefaultMaxDocs bounds how many documents one project keeps.
	DefaultMaxDocs = 500
	// MaxDocsLimit is the largest configured document cap.
	MaxDocsLimit = 10000
	// DefaultMaxFileBytes skips a single file larger than this.
	DefaultMaxFileBytes int64 = 4 << 20
	// MinMaxFileBytes is the smallest configured file cap.
	MinMaxFileBytes int64 = 1 << 10
	// MaxFileBytesLimit is the largest configured file cap.
	MaxFileBytesLimit int64 = 64 << 20
	// DefaultSearchLimit is how many chunks a search returns.
	DefaultSearchLimit = 5
	// MaxSearchLimit bounds one search.
	MaxSearchLimit = 20
	// DefaultSearchTokens bounds the text returned by one search.
	DefaultSearchTokens = 2000
	// maxChunksPerDoc refuses a document that would produce more.
	maxChunksPerDoc = 2000
)

// Options configures a Manager.
type Options struct {
	// Dir is the final store directory for this project. It is created
	// with 0700 permissions when missing.
	Dir string
	// MaxDocs bounds the number of documents.
	MaxDocs int
	// MaxFileBytes bounds one ingested file.
	MaxFileBytes int64
	// Chunk controls the split.
	Chunk ChunkOptions
	// SearchTokens bounds the text one search returns.
	SearchTokens int
	// Fetcher downloads URLs. Nil disables URL ingest.
	Fetcher *web.Fetcher
	// Now is injectable for tests.
	Now func() time.Time
}

// Manager is the knowledge surface: the store, its index and ingest.
type Manager struct {
	store *Store
	index *index
	opts  Options
	now   func() time.Time

	// mu serializes ingest and removal so a stat check, the chunk
	// write and the manifest update cannot interleave. Reads use the
	// index's own lock and stay available during an ingest.
	mu sync.Mutex
}

// New opens the store and rebuilds the index. A manifest entry whose
// chunk file is missing is dropped: the store is a cache of ingested
// sources, not the sources themselves.
func New(opts Options) (*Manager, error) {
	if strings.TrimSpace(opts.Dir) == "" {
		return nil, fmt.Errorf("knowledge: directory is required")
	}
	if opts.MaxDocs <= 0 {
		opts.MaxDocs = DefaultMaxDocs
	}
	if opts.MaxDocs > MaxDocsLimit {
		opts.MaxDocs = MaxDocsLimit
	}
	if opts.MaxFileBytes <= 0 {
		opts.MaxFileBytes = DefaultMaxFileBytes
	}
	if opts.MaxFileBytes < MinMaxFileBytes {
		opts.MaxFileBytes = MinMaxFileBytes
	}
	if opts.MaxFileBytes > MaxFileBytesLimit {
		opts.MaxFileBytes = MaxFileBytesLimit
	}
	if opts.SearchTokens <= 0 {
		opts.SearchTokens = DefaultSearchTokens
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	store, err := openStore(opts.Dir)
	if err != nil {
		return nil, err
	}
	m := &Manager{store: store, index: newIndex(), opts: opts, now: now}
	for _, meta := range store.list() {
		chunks, err := store.readChunks(meta.DocID)
		if err != nil {
			_, _, _ = store.remove(meta.DocID)
			continue
		}
		for _, c := range chunks {
			m.index.add(c)
		}
	}
	if err := store.flush(); err != nil {
		return nil, err
	}
	return m, nil
}

// Dir returns the store directory.
func (m *Manager) Dir() string {
	if m == nil || m.store == nil {
		return ""
	}
	return m.store.Dir()
}

// Count returns how many documents are stored.
func (m *Manager) Count() int {
	if m == nil || m.store == nil {
		return 0
	}
	return m.store.count()
}

// List returns documents whose location starts with prefix, sorted by
// location. An empty prefix returns every document.
func (m *Manager) List(prefix string) []SourceMeta {
	if m == nil || m.store == nil {
		return nil
	}
	docs := m.store.list()
	if prefix == "" {
		return docs
	}
	out := docs[:0]
	for _, doc := range docs {
		if strings.HasPrefix(doc.Location(), prefix) {
			out = append(out, doc)
		}
	}
	return out
}

// Get returns one document's metadata.
func (m *Manager) Get(docID string) (SourceMeta, bool) {
	if m == nil || m.store == nil {
		return SourceMeta{}, false
	}
	return m.store.metaByID(docID)
}

// Remove deletes a document by id, path or URL.
func (m *Manager) Remove(idOrLocation string) (SourceMeta, bool, error) {
	key := strings.TrimSpace(idOrLocation)
	if key == "" {
		return SourceMeta{}, false, fmt.Errorf("knowledge: document id or path is required")
	}
	if m == nil || m.store == nil {
		return SourceMeta{}, false, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	meta, ok := m.store.metaByID(key)
	if !ok {
		abs := ""
		if filepath.IsAbs(key) || !looksLikeURL(key) {
			if resolved, err := filepath.Abs(key); err == nil {
				abs = resolved
			}
		}
		for _, doc := range m.store.list() {
			if doc.Location() == key || (abs != "" && doc.Path == abs) {
				meta, ok = doc, true
				break
			}
		}
	}
	if !ok {
		return SourceMeta{}, false, nil
	}
	removed, found, err := m.store.remove(meta.DocID)
	if err != nil {
		return SourceMeta{}, false, err
	}
	if !found {
		return SourceMeta{}, false, nil
	}
	m.index.removeDoc(removed.DocID)
	return removed, true, nil
}

// Search ranks excerpts for a query. prefix keeps results whose path or
// URL starts with it. The returned text is trimmed to need, so an empty
// result and a budget of zero behave differently from limit zero.
func (m *Manager) Search(query, prefix string, limit, maxTokens int) []Hit {
	if m == nil || m.index == nil || strings.TrimSpace(query) == "" {
		return nil
	}
	if limit <= 0 {
		limit = DefaultSearchLimit
	}
	if limit > MaxSearchLimit {
		limit = MaxSearchLimit
	}
	if maxTokens <= 0 {
		maxTokens = m.opts.SearchTokens
	}
	hits := m.index.search(query, prefix, limit)
	if len(hits) == 0 {
		return nil
	}
	out := make([]Hit, 0, len(hits))
	used := 0
	for _, hit := range hits {
		cost := textutil.EstimateTokens(hit.Chunk.Text)
		if len(out) > 0 && used+cost > maxTokens {
			break
		}
		out = append(out, hit)
		used += cost
	}
	return out
}

// docIDFor derives a stable id from a source identity.
func docIDFor(kind, identity string) string {
	return "d_" + shortHash(kind+":"+identity)
}

// ProjectKey turns a project root into the per-project directory name.
func ProjectKey(root string) string {
	root = strings.TrimSpace(root)
	if root == "" {
		return "project-default"
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	return "project-" + shortHash(filepath.Clean(root))
}
