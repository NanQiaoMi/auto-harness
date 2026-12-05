package knowledge

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/web"
)

func testManager(t *testing.T) *Manager {
	t.Helper()
	mgr, err := New(Options{
		Dir:          filepath.Join(t.TempDir(), "kb"),
		Chunk:        ChunkOptions{Tokens: 100, Overlap: 0.1},
		MaxFileBytes: 1 << 20,
		SearchTokens: 2000,
	})
	if err != nil {
		t.Fatal(err)
	}
	return mgr
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestIngestFileIncrementalAndRemove(t *testing.T) {
	mgr := testManager(t)
	path := filepath.Join(t.TempDir(), "guide.md")
	writeTestFile(t, path, "# Guide\n\nIntro paragraph.\n\n## Install\n\nRun the installer now.\n")

	out, err := mgr.Ingest(context.Background(), path, false)
	if err != nil {
		t.Fatal(err)
	}
	if out.Added != 1 || out.Chunks == 0 || out.Kind != "file" {
		t.Fatalf("first ingest = %+v", out)
	}
	docs := mgr.List("")
	if len(docs) != 1 || docs[0].Path != path || docs[0].Chunks != out.Chunks {
		t.Fatalf("list = %+v", docs)
	}
	info, err := os.Stat(filepath.Join(mgr.Dir(), "docs", docs[0].DocID+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	// Windows has no POSIX mode: Go reports 0666 whatever was asked for, so the
	// bits are checked only where they exist (docs/security.md §7).
	if perm := info.Mode().Perm(); runtime.GOOS != "windows" && perm != 0o600 {
		t.Fatalf("chunk file mode = %o, want 600", perm)
	}
	dirInfo, err := os.Stat(mgr.Dir())
	if err != nil {
		t.Fatal(err)
	}
	if perm := dirInfo.Mode().Perm(); runtime.GOOS != "windows" && perm != 0o700 {
		t.Fatalf("store dir mode = %o, want 700", perm)
	}

	hits := mgr.Search("installer", "", 5, 0)
	if len(hits) != 1 {
		t.Fatalf("hits = %+v", hits)
	}
	hit := hits[0]
	if hit.Chunk.Path != path || hit.Chunk.StartLine < 1 || hit.Chunk.EndLine < hit.Chunk.StartLine {
		t.Fatalf("citation = %+v", hit.Chunk)
	}
	// The cited line range must really contain the words it matched.
	lines := strings.Split(readTestFile(t, path), "\n")
	excerpt := strings.Join(lines[hit.Chunk.StartLine-1:hit.Chunk.EndLine], "\n")
	if !strings.Contains(excerpt, "installer") {
		t.Fatalf("citation %s does not contain the matched word: %q", hit.Chunk.Citation(), excerpt)
	}

	again, err := mgr.Ingest(context.Background(), path, false)
	if err != nil {
		t.Fatal(err)
	}
	if again.Skipped != 1 || again.Added != 0 || again.Updated != 0 {
		t.Fatalf("second ingest = %+v", again)
	}

	writeTestFile(t, path, "# Guide\n\nIntro paragraph.\n\n## Install\n\nRun the setup program instead.\n")
	updated, err := mgr.Ingest(context.Background(), path, false)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Updated != 1 || updated.Added != 0 || updated.Skipped != 0 {
		t.Fatalf("changed ingest = %+v", updated)
	}
	if hits := mgr.Search("installer", "", 5, 0); len(hits) != 0 {
		t.Fatalf("stale excerpt still found: %+v", hits)
	}
	if hits := mgr.Search("setup", "", 5, 0); len(hits) != 1 {
		t.Fatalf("new text not found: %+v", hits)
	}

	doc, found, err := mgr.Remove(path)
	if err != nil || !found {
		t.Fatalf("remove = %+v, %v, %v", doc, found, err)
	}
	if mgr.Count() != 0 || len(mgr.Search("setup", "", 5, 0)) != 0 {
		t.Fatalf("document survived removal")
	}
	if _, err := os.Stat(filepath.Join(mgr.Dir(), "docs", doc.DocID+".jsonl")); !os.IsNotExist(err) {
		t.Fatalf("chunk file still exists: %v", err)
	}
	if _, found, _ := mgr.Remove("missing"); found {
		t.Fatal("a missing document was reported as removed")
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestIngestDirSkipsNoise(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "a.md"), "# A\n\nThe alpha document talks about caching.\n")
	writeTestFile(t, filepath.Join(root, "sub", "b.md"), "# B\n\nThe beta document talks about queues.\n")
	writeTestFile(t, filepath.Join(root, "node_modules", "c.md"), "# C\n\nDependency noise.\n")
	writeTestFile(t, filepath.Join(root, "image.png"), "not really a png")
	writeTestFile(t, filepath.Join(root, "binary.md"), "text\x00more text")

	mgr := testManager(t)
	out, err := mgr.Ingest(context.Background(), root, false)
	if err != nil {
		t.Fatal(err)
	}
	if out.Added != 2 || out.Skipped != 2 || out.Failed != 0 || out.Kind != "dir" {
		t.Fatalf("dir ingest = %+v", out)
	}
	if len(mgr.Search("caching", "", 5, 0)) != 1 || len(mgr.Search("queues", "", 5, 0)) != 1 {
		t.Fatalf("documents were not indexed")
	}
	if len(mgr.Search("noise", "", 5, 0)) != 0 {
		t.Fatalf("an ignored directory was ingested")
	}
}

func TestIngestFileSizeCap(t *testing.T) {
	mgr, err := New(Options{
		Dir:          filepath.Join(t.TempDir(), "kb"),
		Chunk:        ChunkOptions{Tokens: 100},
		MaxFileBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "big.md")
	writeTestFile(t, path, strings.Repeat("x", 2048))
	out, err := mgr.Ingest(context.Background(), path, false)
	if err != nil {
		t.Fatal(err)
	}
	if out.Skipped != 1 || out.Added != 0 || len(out.Notes) == 0 {
		t.Fatalf("oversized file = %+v", out)
	}
}

func TestIngestMaxDocs(t *testing.T) {
	mgr, err := New(Options{Dir: filepath.Join(t.TempDir(), "kb"), MaxDocs: 1, Chunk: ChunkOptions{Tokens: 100}})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	first := filepath.Join(dir, "first.md")
	second := filepath.Join(dir, "second.md")
	writeTestFile(t, first, "# First\n\nOne document.\n")
	writeTestFile(t, second, "# Second\n\nAnother document.\n")
	if out, err := mgr.Ingest(context.Background(), first, false); err != nil || out.Added != 1 {
		t.Fatalf("first = %+v, %v", out, err)
	}
	out, err := mgr.Ingest(context.Background(), second, false)
	if err != nil {
		t.Fatal(err)
	}
	if out.Failed != 1 || out.Added != 0 || mgr.Count() != 1 {
		t.Fatalf("second = %+v, count = %d", out, mgr.Count())
	}
}

func TestIngestURL(t *testing.T) {
	body := `<html><head><title>Guide</title></head><body><h1>Install</h1><p>Run the installer.</p></body></html>`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, body)
	}))
	defer server.Close()

	mgr, err := New(Options{
		Dir:          filepath.Join(t.TempDir(), "kb"),
		Chunk:        ChunkOptions{Tokens: 100},
		Fetcher:      web.NewFetcher(web.FetchOptions{AllowPrivate: true}),
		MaxFileBytes: 1 << 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	src := server.URL + "/doc"
	out, err := mgr.Ingest(context.Background(), src, false)
	if err != nil {
		t.Fatal(err)
	}
	if out.Added != 1 || out.Kind != "url" {
		t.Fatalf("url ingest = %+v", out)
	}
	hits := mgr.Search("installer", "", 5, 0)
	if len(hits) != 1 || hits[0].Chunk.URL != src {
		t.Fatalf("url hits = %+v", hits)
	}
	if again, err := mgr.Ingest(context.Background(), src, false); err != nil || again.Skipped != 1 {
		t.Fatalf("repeat url ingest = %+v, %v", again, err)
	}
	body = `<html><head><title>Guide</title></head><body><h1>Install</h1><p>Run the setup program.</p></body></html>`
	// The fetcher caches a page for a few minutes, so a later session is
	// what notices the change.
	mgr2, err := New(Options{
		Dir:          mgr.Dir(),
		Chunk:        ChunkOptions{Tokens: 100},
		Fetcher:      web.NewFetcher(web.FetchOptions{AllowPrivate: true}),
		MaxFileBytes: 1 << 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	changed, err := mgr2.Ingest(context.Background(), src, false)
	if err != nil {
		t.Fatal(err)
	}
	if changed.Updated != 1 {
		t.Fatalf("changed url ingest = %+v", changed)
	}
	if len(mgr2.Search("setup", "", 5, 0)) != 1 {
		t.Fatalf("changed page was not re-indexed")
	}

	noFetch, err := New(Options{Dir: filepath.Join(t.TempDir(), "kb2")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := noFetch.Ingest(context.Background(), "https://example.com", false); err == nil {
		t.Fatal("URL ingest without a fetcher did not fail")
	}
}

func TestMissingChunkFileIsDropped(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "kb")
	mgr, err := New(Options{Dir: dir, Chunk: ChunkOptions{Tokens: 100}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "note.md")
	writeTestFile(t, path, "# Note\n\nA durable paragraph about indexing.\n")
	if _, err := mgr.Ingest(context.Background(), path, false); err != nil {
		t.Fatal(err)
	}
	docs := mgr.List("")
	if err := os.Remove(filepath.Join(dir, "docs", docs[0].DocID+".jsonl")); err != nil {
		t.Fatal(err)
	}
	reopened, err := New(Options{Dir: dir, Chunk: ChunkOptions{Tokens: 100}})
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Count() != 0 {
		t.Fatalf("a document with no chunk file survived: %+v", reopened.List(""))
	}
}

func TestCorruptManifestFails(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "kb")
	if _, err := New(Options{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(Options{Dir: dir}); err == nil {
		t.Fatal("a corrupt manifest was accepted")
	}
}

func TestSearchPrefixAndBudget(t *testing.T) {
	root := t.TempDir()
	a := filepath.Join(root, "a", "doc.md")
	b := filepath.Join(root, "b", "doc.md")
	writeTestFile(t, a, "# A\n\nThe installer lives in the alpha package.\n")
	writeTestFile(t, b, "# B\n\nThe installer lives in the beta package.\n")
	mgr := testManager(t)
	if _, err := mgr.Ingest(context.Background(), root, false); err != nil {
		t.Fatal(err)
	}

	hits := mgr.Search("installer", filepath.Join(root, "a"), 5, 0)
	if len(hits) != 1 || hits[0].Chunk.Path != a {
		t.Fatalf("prefix hits = %+v", hits)
	}

	var paras []string
	for i := 0; i < 15; i++ {
		paras = append(paras, fmt.Sprintf("Paragraph %d also mentions the installer near the end.", i))
	}
	long := filepath.Join(root, "long", "long.md")
	writeTestFile(t, long, "# Long\n\n"+strings.Join(paras, "\n\n"))
	if _, err := mgr.Ingest(context.Background(), long, false); err != nil {
		t.Fatal(err)
	}
	all := mgr.Search("installer", "", 20, 0)
	if len(all) < 3 {
		t.Fatalf("expected several excerpts, got %d", len(all))
	}
	trimmed := mgr.Search("installer", "", 20, 1)
	if len(trimmed) >= len(all) {
		t.Fatalf("token budget did not trim: %d vs %d", len(trimmed), len(all))
	}
	if len(trimmed) != 1 {
		t.Fatalf("budget returned %d excerpts, want the first only", len(trimmed))
	}
}

func TestSearchCJK(t *testing.T) {
	mgr := testManager(t)
	path := filepath.Join(t.TempDir(), "cn.md")
	writeTestFile(t, path, "# 依赖管理\n\n项目使用 pnpm 管理依赖，不要使用 npm。\n")
	if _, err := mgr.Ingest(context.Background(), path, false); err != nil {
		t.Fatal(err)
	}
	if hits := mgr.Search("依赖管理", "", 5, 0); len(hits) != 1 {
		t.Fatalf("CJK query hits = %+v", hits)
	}
	if hits := mgr.Search("npm", "", 5, 0); len(hits) != 1 {
		t.Fatalf("English word in CJK text hits = %+v", hits)
	}
}
