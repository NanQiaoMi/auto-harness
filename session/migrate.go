package session

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// renameFile replaces one path with another. It is a variable so a test
// can make the last step of a migration fail on purpose.
var renameFile = os.Rename

// ensureWritable makes sure the session file can be appended to.
//
// A session loaded from the v1 linear format has no file handle: its file
// still holds kind-keyed records, and appending a tree entry to it would
// produce a file that no longer loads ("entry before header" on the next
// read). The rewrite therefore runs here, once, right before the first
// write, which keeps Load a pure reader.
//
// Once the rewrite fails the session becomes read-only: every later call
// returns the same error instead of retrying against a file that a
// half-written transcript could break.
//
// Callers hold s.mu.
func (s *Session) ensureWritable() error {
	if s.migrateErr != nil {
		return s.migrateErr
	}
	if s.legacy {
		if err := s.migrateLegacy(); err != nil {
			s.migrateErr = err
			return err
		}
	}
	if s.file != nil {
		return nil
	}
	return s.open(false)
}

// migrateLegacy rewrites a v1 transcript as a tree-format file.
//
// The order is the one `harness config migrate` uses: copy the original
// bytes to a sibling backup, build the new content, write it to a
// temporary file in the same directory, sync it, and rename it over the
// original. The rename is the only step that changes the session file, so
// a failure anywhere before it leaves the v1 file byte-for-byte intact.
//
// Callers hold s.mu.
func (s *Session) migrateLegacy() error {
	id := strings.TrimSuffix(filepath.Base(s.Path), ".jsonl")
	original, err := os.ReadFile(s.Path)
	if err != nil {
		return notMigrated(id, "", err)
	}
	// A file that changed size since Load is not the file this tree was
	// built from; rewriting it would drop whatever another writer added.
	// Zero means Load could not stat it, so there is nothing to compare.
	if s.legacySize > 0 && int64(len(original)) != s.legacySize {
		return fmt.Errorf("session %s: not writable: the v1 file changed on disk after it was loaded (%d bytes now, %d when it was read), the file is unchanged",
			id, len(original), s.legacySize)
	}
	perm := os.FileMode(0o644)
	if info, statErr := os.Stat(s.Path); statErr == nil {
		perm = info.Mode().Perm()
	}
	// The rewrite is built on a copy of the tree. The model and the display
	// name live in the v1 meta record only, so they have to be added as
	// entries; building on a copy keeps a rewrite that fails from leaving
	// those entries (or anything else) in the live tree, which has to match
	// the file the caller can still read. The copy joins the session only
	// after the rename.
	tree := s.tree.clone()
	tree.preserveMeta(s.Meta)
	data, err := tree.fileBytes()
	if err != nil {
		return notMigrated(id, "", err)
	}
	backup, err := writeBackupFile(s.Path+".v1.bak", original, perm)
	if err != nil {
		return notMigrated(id, "", err)
	}
	if err := replaceFileAtomic(s.Path, data, perm); err != nil {
		return notMigrated(id, ", the v1 copy is at "+filepath.Base(backup), err)
	}
	s.tree = tree
	s.legacy = false
	return nil
}

// notMigrated builds the error a failed rewrite reports. It says the file
// was left alone because that is the promise callers rely on: a failed
// migration must never turn a readable session into a mixed-format file.
func notMigrated(id, detail string, cause error) error {
	return fmt.Errorf("session %s: not writable: the v1 transcript was not migrated, the file is unchanged%s: %w",
		id, detail, cause)
}

// preserveMeta records the metadata that only the v1 meta record holds as
// tree entries, so a migrated session keeps its model and its name. The v1
// meta record is gone after the rewrite; without these entries a reload
// would report no model and the session list would show no name.
//
// It runs on the migration's copy of the tree, never on the live one.
func (t *Tree) preserveMeta(meta Meta) {
	hasModel, hasName := false, false
	for _, e := range t.Entries() {
		switch e.Type {
		case EntryModelChange:
			hasModel = hasModel || e.Model != ""
		case EntrySessionInfo:
			hasName = hasName || e.Name != ""
		}
	}
	if meta.Model != "" && !hasModel {
		t.Append(&Entry{Type: EntryModelChange, Model: meta.Model})
	}
	if meta.Name != "" && !hasName {
		t.Append(&Entry{Type: EntrySessionInfo, Name: meta.Name})
	}
}

// clone returns a copy of the tree that shares its entries but can be
// extended without touching the original. The migration builds the new file
// content from a clone, so a rewrite that fails leaves the live tree exactly
// as the unchanged file describes it.
func (t *Tree) clone() *Tree {
	c := &Tree{
		header:   t.header,
		entries:  make(map[string]*Entry, len(t.entries)),
		order:    append([]string(nil), t.order...),
		leafID:   t.leafID,
		children: make(map[string][]string, len(t.children)),
	}
	for id, e := range t.entries {
		c.entries[id] = e
	}
	for id, kids := range t.children {
		c.children[id] = append([]string(nil), kids...)
	}
	return c
}

// fileBytes encodes the tree in the file format: the header line followed
// by every entry in append order.
func (t *Tree) fileBytes() ([]byte, error) {
	h := t.header
	h.Version = VersionTree
	var buf bytes.Buffer
	header, err := json.Marshal(h)
	if err != nil {
		return nil, err
	}
	buf.Write(header)
	buf.WriteByte('\n')
	for _, e := range t.Entries() {
		data, err := marshalEntry(e)
		if err != nil {
			return nil, err
		}
		buf.Write(data)
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}

// writeBackupFile copies data next to the session file and returns the
// name it used.
//
// The copy is created exclusively and synced, and an existing backup is
// never overwritten: the only copy of the format the user actually wrote
// has to survive a second migration, so a repeated attempt falls back to
// a timestamped name.
func writeBackupFile(name string, data []byte, perm os.FileMode) (string, error) {
	stamp := time.Now().UTC().Format("20060102T150405.000000000")
	for attempt := 0; attempt < 100; attempt++ {
		candidate := name
		if attempt > 0 {
			candidate = fmt.Sprintf("%s.%s-%d", name, stamp, attempt)
		}
		file, err := os.OpenFile(candidate, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("backup %s: %w", candidate, err)
		}
		_, writeErr := file.Write(data)
		if writeErr == nil {
			writeErr = file.Sync()
		}
		closeErr := file.Close()
		if writeErr != nil {
			os.Remove(candidate)
			return "", fmt.Errorf("backup %s: %w", candidate, writeErr)
		}
		if closeErr != nil {
			os.Remove(candidate)
			return "", fmt.Errorf("backup %s: %w", candidate, closeErr)
		}
		return candidate, nil
	}
	return "", fmt.Errorf("cannot create a unique backup for %s", name)
}

// replaceFileAtomic replaces path through a temporary sibling, so a crash
// or a full disk cannot leave a half-written session behind. The caller
// is responsible for having written the content elsewhere first.
func replaceFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	temp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".migrate-*")
	if err != nil {
		return err
	}
	name := temp.Name()
	remove := func() { os.Remove(name) }
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		remove()
		return err
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		remove()
		return err
	}
	if err := temp.Close(); err != nil {
		remove()
		return err
	}
	if err := os.Chmod(name, perm); err != nil {
		remove()
		return err
	}
	if err := renameFile(name, path); err != nil {
		remove()
		return err
	}
	syncDir(dir)
	return nil
}

// syncDir flushes the directory entry a rename produced so the new name
// survives a crash. Best effort: some platforms refuse to sync a
// directory, and by then the replacement has already happened.
func syncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = d.Sync()
	_ = d.Close()
}
