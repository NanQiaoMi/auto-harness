package knowledge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

// Outcome summarizes one Ingest call. A directory ingest fills the
// counters from every file it walked.
type Outcome struct {
	Source  string
	Kind    string
	Added   int
	Updated int
	Skipped int
	Failed  int
	Chunks  int
	// Notes explains skips and failures, bounded so one bad directory
	// cannot flood the tool result.
	Notes []string
}

const maxOutcomeNotes = 10

func (o *Outcome) note(format string, args ...any) {
	if len(o.Notes) >= maxOutcomeNotes {
		return
	}
	o.Notes = append(o.Notes, fmt.Sprintf(format, args...))
}

// ignoredDirs are directories a directory ingest never descends into.
var ignoredDirs = map[string]bool{
	".git": true, ".hg": true, ".svn": true,
	"node_modules": true, "vendor": true, "dist": true, "build": true,
	"bin": true, "obj": true, "target": true, "coverage": true,
	".venv": true, "venv": true, "__pycache__": true, ".tox": true,
	".mypy_cache": true, ".pytest_cache": true, ".next": true, ".nuxt": true,
	".harness": true,
}

// ignoredExts are obvious binaries: reading them cannot produce text and
// would only waste time.
var ignoredExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".bmp": true,
	".ico": true, ".webp": true, ".tiff": true, ".heic": true, ".avif": true,
	".mp3": true, ".wav": true, ".flac": true, ".ogg": true, ".m4a": true,
	".mp4": true, ".mov": true, ".avi": true, ".mkv": true, ".webm": true,
	".zip": true, ".tar": true, ".gz": true, ".tgz": true, ".bz2": true,
	".xz": true, ".7z": true, ".rar": true, ".zst": true, ".dmg": true,
	".pkg": true, ".deb": true, ".rpm": true, ".jar": true, ".war": true,
	".exe": true, ".dll": true, ".so": true, ".dylib": true, ".a": true,
	".o": true, ".class": true, ".pyc": true, ".wasm": true, ".bin": true,
	".ttf": true, ".otf": true, ".woff": true, ".woff2": true, ".eot": true,
	".db": true, ".sqlite": true, ".sqlite3": true, ".pdf": true,
}

// Ingest adds a file, a directory tree or a URL. Re-ingesting an
// unchanged source is cheap: a file is compared by size and mtime, then
// by content hash, and only a changed source is re-chunked.
func (m *Manager) Ingest(ctx context.Context, source string, force bool) (Outcome, error) {
	out := Outcome{Source: strings.TrimSpace(source)}
	if out.Source == "" {
		return out, fmt.Errorf("knowledge: source is required")
	}
	if m == nil || m.store == nil {
		return out, fmt.Errorf("knowledge: not available")
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	var err error
	switch {
	case looksLikeURL(out.Source):
		out.Kind = "url"
		err = m.ingestURL(ctx, out.Source, force, &out)
	default:
		path, perr := expandPath(out.Source)
		if perr != nil {
			return out, perr
		}
		info, serr := os.Stat(path)
		if serr != nil {
			return out, fmt.Errorf("knowledge: %s: %w", out.Source, serr)
		}
		if info.IsDir() {
			out.Kind = "dir"
			err = m.ingestDir(ctx, path, force, &out)
		} else {
			out.Kind = "file"
			err = m.ingestFile(path, force, &out)
		}
	}
	if flushErr := m.store.flush(); flushErr != nil && err == nil {
		err = flushErr
	}
	return out, err
}

func (m *Manager) ingestDir(ctx context.Context, root string, force bool, out *Outcome) error {
	entries := make([]string, 0, 64)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			out.Failed++
			out.note("%s: %v", path, err)
			return nil
		}
		if d.IsDir() {
			if path != root && ignoredDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if ignoredExts[strings.ToLower(filepath.Ext(d.Name()))] {
			out.Skipped++
			out.note("%s: binary file type", path)
			return nil
		}
		entries = append(entries, path)
		return nil
	})
	if err != nil {
		return err
	}
	sort.Strings(entries)
	for _, path := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := m.ingestFile(path, force, out); err != nil {
			return err
		}
	}
	return nil
}

// ingestFile stores one file. A per-file problem (too large, binary,
// unreadable) counts as a skip or failure and does not stop a directory
// walk; only a store write error is returned.
func (m *Manager) ingestFile(path string, force bool, out *Outcome) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		out.Failed++
		out.note("%s: %v", path, err)
		return nil
	}
	info, err := os.Stat(abs)
	if err != nil {
		out.Failed++
		out.note("%s: %v", abs, err)
		return nil
	}
	if info.Size() > m.opts.MaxFileBytes {
		out.Skipped++
		out.note("%s: larger than %d bytes", abs, m.opts.MaxFileBytes)
		return nil
	}
	docID := docIDFor("file", abs)
	existing, exists := m.store.metaByPath(abs)
	modTime := info.ModTime().UTC()
	if exists && !force && existing.Size == info.Size() && existing.ModTime.Equal(modTime) {
		out.Skipped++
		return nil
	}
	if !exists && m.store.count() >= m.opts.MaxDocs {
		out.Failed++
		out.note("%s: knowledge base is full (%d documents); remove a document first", abs, m.opts.MaxDocs)
		return nil
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		out.Failed++
		out.note("%s: %v", abs, err)
		return nil
	}
	hash := shortHash(string(data))
	if exists && !force && existing.Hash == hash {
		existing.Size = info.Size()
		existing.ModTime = modTime
		m.store.touch(existing)
		out.Skipped++
		return nil
	}
	text, ok := decodeText(data)
	if !ok {
		out.Skipped++
		out.note("%s: binary content", abs)
		return nil
	}
	title := documentTitle(text, filepath.Base(abs))
	chunks := ChunkDocument(docID, abs, "", title, text, m.opts.Chunk)
	if len(chunks) == 0 {
		out.Skipped++
		out.note("%s: no text to index", abs)
		return nil
	}
	if len(chunks) > maxChunksPerDoc {
		out.Skipped++
		out.note("%s: %d chunks, more than the %d limit; split the document", abs, len(chunks), maxChunksPerDoc)
		return nil
	}
	meta := SourceMeta{
		DocID:      docID,
		Kind:       "file",
		Path:       abs,
		Title:      title,
		Hash:       hash,
		Size:       info.Size(),
		ModTime:    modTime,
		IngestedAt: m.now().UTC(),
		Chunks:     len(chunks),
	}
	if err := m.store.writeSource(meta, chunks); err != nil {
		return err
	}
	m.reindex(docID, chunks)
	if exists {
		out.Updated++
	} else {
		out.Added++
	}
	out.Chunks += len(chunks)
	return nil
}

func (m *Manager) ingestURL(ctx context.Context, raw string, force bool, out *Outcome) error {
	if m.opts.Fetcher == nil {
		return fmt.Errorf("knowledge: URL ingest is unavailable because webfetch is disabled")
	}
	existing, exists := m.store.metaByURL(raw)
	if !exists && m.store.count() >= m.opts.MaxDocs {
		out.Failed++
		out.note("%s: knowledge base is full (%d documents); remove a document first", raw, m.opts.MaxDocs)
		return nil
	}
	page, err := m.opts.Fetcher.Fetch(ctx, raw)
	if err != nil {
		out.Failed++
		out.note("%s: %v", raw, err)
		return nil
	}
	hash := shortHash(page.Text)
	if exists && !force && existing.Hash == hash {
		out.Skipped++
		return nil
	}
	if page.Truncated {
		out.note("%s: body was truncated at the fetch limit", raw)
	}
	docID := docIDFor("url", raw)
	title := strings.TrimSpace(page.Title)
	if title == "" {
		title = raw
	}
	chunks := ChunkDocument(docID, "", page.URL, title, page.Text, m.opts.Chunk)
	if len(chunks) == 0 {
		out.Skipped++
		out.note("%s: no text to index", raw)
		return nil
	}
	if len(chunks) > maxChunksPerDoc {
		out.Skipped++
		out.note("%s: %d chunks, more than the %d limit; ingest a file instead", raw, len(chunks), maxChunksPerDoc)
		return nil
	}
	meta := SourceMeta{
		DocID:      docID,
		Kind:       "url",
		URL:        raw,
		Title:      title,
		Hash:       hash,
		IngestedAt: m.now().UTC(),
		Chunks:     len(chunks),
	}
	if err := m.store.writeSource(meta, chunks); err != nil {
		return err
	}
	m.reindex(docID, chunks)
	if exists {
		out.Updated++
	} else {
		out.Added++
	}
	out.Chunks += len(chunks)
	return nil
}

func (m *Manager) reindex(docID string, chunks []Chunk) {
	m.index.removeDoc(docID)
	for _, c := range chunks {
		m.index.add(c)
	}
}

func looksLikeURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func expandPath(raw string) (string, error) {
	path := strings.TrimSpace(raw)
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("knowledge: %w", err)
		}
		path = filepath.Join(home, strings.TrimPrefix(path, "~"))
	}
	return filepath.Abs(path)
}

// decodeText reports whether data is text. A NUL byte in the first
// block is the cheapest reliable binary signal; invalid UTF-8 is
// replaced rather than rejected.
func decodeText(data []byte) (string, bool) {
	sample := data
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return "", false
	}
	if !utf8.Valid(data) {
		data = []byte(strings.ToValidUTF8(string(data), "\uFFFD"))
	}
	return string(data), true
}

// documentTitle prefers the document's own first level-1 heading, then
// its file name.
func documentTitle(text, fallback string) string {
	for i, line := range strings.Split(text, "\n") {
		if i >= 50 {
			break
		}
		if m := headingRE.FindStringSubmatch(strings.TrimSpace(line)); m != nil && len(m[1]) == 1 {
			return strings.TrimSpace(m[2])
		}
	}
	return fallback
}

func shortHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:8])
}
