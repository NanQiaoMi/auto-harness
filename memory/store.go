package memory

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Store is the on-disk half: one append-only JSONL file per scope.
//
// Writes append a line. Forgetting a note and dropping expired notes
// rewrite the file through a temporary file, so a crash never leaves a
// half-written scope. Files are 0600 and the directory 0700: notes are
// the user's data.
type Store struct {
	dir string
	now func() time.Time

	mu     sync.Mutex
	scopes map[string]*scopeFile
}

type scopeFile struct {
	path    string
	records []Record
	byHash  map[string]string // normalized text hash -> id
}

func openStore(dir string, now func() time.Time) (*Store, error) {
	if dir == "" {
		return nil, fmt.Errorf("memory: directory is required")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("memory: create %s: %w", dir, err)
	}
	return &Store{dir: dir, now: now, scopes: map[string]*scopeFile{}}, nil
}

// Dir returns the directory backing the store.
func (s *Store) Dir() string { return s.dir }

func (s *Store) filePath(key string) string {
	return filepath.Join(s.dir, key+".jsonl")
}

// scope returns the loaded file for key, reading it on first use.
func (s *Store) scope(key string) (*scopeFile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scopeLocked(key)
}

func (s *Store) scopeLocked(key string) (*scopeFile, error) {
	if file, ok := s.scopes[key]; ok {
		return file, nil
	}
	file := &scopeFile{path: s.filePath(key), byHash: map[string]string{}}
	if err := s.loadLocked(file); err != nil {
		return nil, err
	}
	s.scopes[key] = file
	return file, nil
}

// loadLocked reads a scope file, skipping malformed and expired lines.
// A line that will never be read again is dropped from the file on the
// next rewrite; loading alone does not touch the disk.
func (s *Store) loadLocked(file *scopeFile) error {
	f, err := os.Open(file.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("memory: open %s: %w", file.path, err)
	}
	defer f.Close()

	now := s.now()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var rec Record
		if err := json.Unmarshal(line, &rec); err != nil {
			continue
		}
		if rec.ID == "" || rec.Text == "" || !rec.Scope.Valid() {
			continue
		}
		if rec.Expired(now) {
			continue
		}
		hash := textHash(rec.Text)
		if _, ok := file.byHash[hash]; ok {
			continue
		}
		file.byHash[hash] = rec.ID
		file.records = append(file.records, rec)
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("memory: read %s: %w", file.path, err)
	}
	return nil
}

func (s *Store) append(key string, rec Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	file, err := s.scopeLocked(key)
	if err != nil {
		return err
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("memory: encode note: %w", err)
	}
	f, err := os.OpenFile(file.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("memory: open %s: %w", file.path, err)
	}
	// A file created before the permissions were tightened should not
	// keep them.
	_ = f.Chmod(0o600)
	_, writeErr := f.Write(append(line, '\n'))
	closeErr := f.Close()
	if writeErr != nil {
		return fmt.Errorf("memory: write %s: %w", file.path, writeErr)
	}
	if closeErr != nil {
		return fmt.Errorf("memory: close %s: %w", file.path, closeErr)
	}
	file.records = append(file.records, rec)
	file.byHash[textHash(rec.Text)] = rec.ID
	return nil
}

// find returns the note with the same normalized text, if any.
func (s *Store) find(key, hash string) (Record, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	file, err := s.scopeLocked(key)
	if err != nil {
		return Record{}, false
	}
	id, ok := file.byHash[hash]
	if !ok {
		return Record{}, false
	}
	for _, rec := range file.records {
		if rec.ID == id {
			return rec, true
		}
	}
	return Record{}, false
}

// remove deletes one note and rewrites the file.
func (s *Store) remove(key, id string) (Record, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	file, err := s.scopeLocked(key)
	if err != nil {
		return Record{}, false, err
	}
	kept := make([]Record, 0, len(file.records))
	var removed Record
	found := false
	for _, rec := range file.records {
		if rec.ID == id {
			removed, found = rec, true
			continue
		}
		kept = append(kept, rec)
	}
	if !found {
		return Record{}, false, nil
	}
	file.records = kept
	delete(file.byHash, textHash(removed.Text))
	if err := rewrite(file.path, kept); err != nil {
		return Record{}, false, err
	}
	return removed, true, nil
}

// oldest returns the least recently created note in a scope.
func (s *Store) oldest(key string) (Record, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	file, err := s.scopeLocked(key)
	if err != nil || len(file.records) == 0 {
		return Record{}, false
	}
	oldest := file.records[0]
	for _, rec := range file.records[1:] {
		if rec.CreatedAt.Before(oldest.CreatedAt) {
			oldest = rec
		}
	}
	return oldest, true
}

// records returns a copy of the notes in one scope.
func (s *Store) records(key string) []Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	file, err := s.scopeLocked(key)
	if err != nil {
		return nil
	}
	out := make([]Record, len(file.records))
	copy(out, file.records)
	return out
}

// count returns how many notes a scope holds.
func (s *Store) count(key string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	file, err := s.scopeLocked(key)
	if err != nil {
		return 0
	}
	return len(file.records)
}

func rewrite(path string, records []Record) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("memory: open %s: %w", tmp, err)
	}
	writer := bufio.NewWriter(f)
	for _, rec := range records {
		line, err := json.Marshal(rec)
		if err != nil {
			f.Close()
			os.Remove(tmp)
			return fmt.Errorf("memory: encode note: %w", err)
		}
		if _, err := writer.Write(append(line, '\n')); err != nil {
			f.Close()
			os.Remove(tmp)
			return fmt.Errorf("memory: write %s: %w", tmp, err)
		}
	}
	if err := writer.Flush(); err != nil {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("memory: write %s: %w", tmp, err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("memory: close %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		// Windows does not replace an existing file with Rename.
		if removeErr := os.Remove(path); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			os.Remove(tmp)
			return fmt.Errorf("memory: replace %s: %w", path, err)
		}
		if err := os.Rename(tmp, path); err != nil {
			os.Remove(tmp)
			return fmt.Errorf("memory: rename %s: %w", tmp, err)
		}
	}
	return nil
}
