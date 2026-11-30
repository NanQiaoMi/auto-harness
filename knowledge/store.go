package knowledge

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// manifestVersion is the on-disk format. It changes only when a reader
// cannot understand an older file.
const manifestVersion = 1

// SourceMeta describes one ingested document.
type SourceMeta struct {
	DocID string `json:"doc_id"`
	// Kind is "file" or "url".
	Kind string `json:"kind"`
	Path string `json:"path,omitempty"`
	URL  string `json:"url,omitempty"`
	// Title is the document's own first heading, the page title, or the
	// file name.
	Title string `json:"title,omitempty"`
	// Hash is the content hash used for incremental ingest.
	Hash string `json:"hash"`
	// Size and ModTime are the local file's stat at ingest; they let a
	// repeat ingest skip reading an unchanged file.
	Size    int64     `json:"size,omitempty"`
	ModTime time.Time `json:"mod_time,omitempty"`
	// IngestedAt is when this version was written.
	IngestedAt time.Time `json:"ingested_at"`
	Chunks     int       `json:"chunks"`
}

// Location is the path or URL, whichever the source has.
func (m SourceMeta) Location() string {
	if m.URL != "" {
		return m.URL
	}
	return m.Path
}

type manifestFile struct {
	Version int                   `json:"version"`
	Sources map[string]SourceMeta `json:"sources"`
}

// Store owns the on-disk layout: one manifest and one JSONL file per
// document. The manifest is flushed once at the end of an ingest, so a
// directory of files costs one atomic write instead of one per file.
type Store struct {
	dir string

	mu    sync.RWMutex
	src   map[string]SourceMeta
	dirty bool
}

func openStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("knowledge: create %s: %w", dir, err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "docs"), 0o700); err != nil {
		return nil, fmt.Errorf("knowledge: create docs directory: %w", err)
	}
	s := &Store{dir: dir, src: map[string]SourceMeta{}}
	path := s.manifestPath()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, fmt.Errorf("knowledge: read manifest: %w", err)
	}
	if len(data) == 0 {
		return s, nil
	}
	var mf manifestFile
	if err := json.Unmarshal(data, &mf); err != nil {
		return nil, fmt.Errorf("knowledge: manifest %s is corrupt: %w", path, err)
	}
	if mf.Version > manifestVersion {
		return nil, fmt.Errorf("knowledge: manifest version %d is newer than this build (%d)", mf.Version, manifestVersion)
	}
	for id, meta := range mf.Sources {
		if meta.DocID == "" {
			meta.DocID = id
		}
		s.src[id] = meta
	}
	return s, nil
}

func (s *Store) Dir() string { return s.dir }

func (s *Store) manifestPath() string { return filepath.Join(s.dir, "manifest.json") }

func (s *Store) chunkPath(docID string) string {
	return filepath.Join(s.dir, "docs", docID+".jsonl")
}

func (s *Store) metaByID(id string) (SourceMeta, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	meta, ok := s.src[id]
	return meta, ok
}

func (s *Store) metaByPath(path string) (SourceMeta, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, meta := range s.src {
		if meta.Kind == "file" && meta.Path == path {
			return meta, true
		}
	}
	return SourceMeta{}, false
}

func (s *Store) metaByURL(u string) (SourceMeta, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, meta := range s.src {
		if meta.Kind == "url" && meta.URL == u {
			return meta, true
		}
	}
	return SourceMeta{}, false
}

// list returns every document sorted by location.
func (s *Store) list() []SourceMeta {
	s.mu.RLock()
	out := make([]SourceMeta, 0, len(s.src))
	for _, meta := range s.src {
		out = append(out, meta)
	}
	s.mu.RUnlock()
	sort.Slice(out, func(a, b int) bool {
		if out[a].Location() != out[b].Location() {
			return out[a].Location() < out[b].Location()
		}
		return out[a].DocID < out[b].DocID
	})
	return out
}

func (s *Store) count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.src)
}

// readChunks loads one document. Malformed lines are skipped: a partial
// line from an interrupted write must not hide the rest.
func (s *Store) readChunks(docID string) ([]Chunk, error) {
	f, err := os.Open(s.chunkPath(docID))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var chunks []Chunk
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var c Chunk
		if err := json.Unmarshal(line, &c); err != nil {
			continue
		}
		if c.DocID == "" {
			c.DocID = docID
		}
		chunks = append(chunks, c)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return chunks, nil
}

// writeSource replaces one document's chunk file and records its meta.
// The manifest is rewritten by flush, not here.
func (s *Store) writeSource(meta SourceMeta, chunks []Chunk) error {
	path := s.chunkPath(meta.DocID)
	var buf []byte
	for _, c := range chunks {
		line, err := json.Marshal(c)
		if err != nil {
			return fmt.Errorf("knowledge: encode chunk: %w", err)
		}
		buf = append(buf, line...)
		buf = append(buf, '\n')
	}
	if err := writeFileAtomic(path, buf, 0o600); err != nil {
		return err
	}
	s.mu.Lock()
	s.src[meta.DocID] = meta
	s.dirty = true
	s.mu.Unlock()
	return nil
}

// touch records a new stat for an unchanged document.
func (s *Store) touch(meta SourceMeta) {
	s.mu.Lock()
	s.src[meta.DocID] = meta
	s.dirty = true
	s.mu.Unlock()
}

// remove deletes one document and flushes the manifest, so a deletion
// is visible to the next run even if the process stops right after.
func (s *Store) remove(docID string) (SourceMeta, bool, error) {
	s.mu.Lock()
	meta, ok := s.src[docID]
	if !ok {
		s.mu.Unlock()
		return SourceMeta{}, false, nil
	}
	delete(s.src, docID)
	s.dirty = true
	s.mu.Unlock()
	if err := os.Remove(s.chunkPath(docID)); err != nil && !os.IsNotExist(err) {
		return SourceMeta{}, false, err
	}
	if err := s.flush(); err != nil {
		return SourceMeta{}, false, err
	}
	return meta, true, nil
}

// flush writes the manifest atomically when it changed.
func (s *Store) flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.flushLocked()
}

func (s *Store) flushLocked() error {
	if !s.dirty {
		return nil
	}
	mf := manifestFile{Version: manifestVersion, Sources: s.src}
	data, err := json.MarshalIndent(mf, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(s.manifestPath(), append(data, '\n'), 0o600); err != nil {
		return err
	}
	s.dirty = false
	return nil
}

// writeFileAtomic replaces path with data through a temporary file in
// the same directory.
func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".knowledge-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		// Windows cannot replace an existing file with a rename.
		os.Remove(path)
		return os.Rename(tmpName, path)
	}
	return nil
}
