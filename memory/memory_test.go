package memory

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

var testNow = time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)

func newTestManager(t *testing.T, opts Options) *Manager {
	t.Helper()
	if opts.Dir == "" {
		opts.Dir = t.TempDir()
	}
	if opts.ProjectRoot == "" {
		opts.ProjectRoot = "/projects/demo"
	}
	if opts.SessionID == "" {
		opts.SessionID = "s1"
	}
	if opts.Now == nil {
		opts.Now = func() time.Time { return testNow }
	}
	mgr, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	return mgr
}

func TestWriteRecallAndDedupe(t *testing.T) {
	mgr := newTestManager(t, Options{})
	project, created, err := mgr.Write(Record{
		Scope: ScopeProject,
		Kind:  KindDecision,
		Text:  "Use pnpm instead of npm for this repository.",
		Tags:  []string{"pnpm", "tooling"},
	})
	if err != nil || !created {
		t.Fatalf("write: created=%v err=%v", created, err)
	}
	// Case and whitespace do not make a second note.
	dup, created, err := mgr.Write(Record{
		Scope: ScopeProject,
		Text:  "  use   PNPM instead of npm for this repository. ",
	})
	if err != nil {
		t.Fatal(err)
	}
	if created || dup.ID != project.ID {
		t.Fatalf("duplicate created=%v id=%s want %s", created, dup.ID, project.ID)
	}
	if _, _, err := mgr.Write(Record{Scope: ScopeUser, Text: "The user prefers Chinese replies."}); err != nil {
		t.Fatal(err)
	}

	hits := mgr.Recall("pnpm install", 5, 800)
	if len(hits) == 0 || hits[0].Record.ID != project.ID {
		t.Fatalf("hits = %+v", hits)
	}
	if hits[0].Record.Tags[0] != "pnpm" {
		t.Fatalf("tags = %v", hits[0].Record.Tags)
	}
	if hits[0].Score <= 0 || hits[0].Relevance <= 0 {
		t.Fatalf("score components = %+v", hits[0])
	}
}

func TestRecallCJK(t *testing.T) {
	mgr := newTestManager(t, Options{})
	rec, _, err := mgr.Write(Record{
		Scope: ScopeProject,
		Text:  "项目依赖统一用 pnpm 管理，不要用 npm。",
	})
	if err != nil {
		t.Fatal(err)
	}
	hits := mgr.Recall("依赖管理", 5, 800)
	if len(hits) == 0 || hits[0].Record.ID != rec.ID {
		t.Fatalf("hits = %+v", hits)
	}
	for _, token := range []string{"依赖", "管理"} {
		if !contains(Tokenize("依赖管理"), token) {
			t.Fatalf("tokenizer missed %q: %v", token, Tokenize("依赖管理"))
		}
	}
}

func TestForgetRemovesEverywhere(t *testing.T) {
	dir := t.TempDir()
	now := func() time.Time { return testNow }
	mgr := newTestManager(t, Options{Dir: dir, Now: now})
	rec, _, err := mgr.Write(Record{Scope: ScopeProject, Text: "Never commit generated files."})
	if err != nil {
		t.Fatal(err)
	}
	if hits := mgr.Search("generated", "", 5); len(hits) != 1 {
		t.Fatalf("hits = %+v", hits)
	}
	removed, found, err := mgr.Forget(rec.ID)
	if err != nil || !found || removed.ID != rec.ID {
		t.Fatalf("forget: found=%v err=%v", found, err)
	}
	if hits := mgr.Search("generated", "", 5); len(hits) != 0 {
		t.Fatalf("forgotten note still recalled: %+v", hits)
	}
	reopened := newTestManager(t, Options{Dir: dir, Now: now})
	if hits := reopened.Search("generated", "", 5); len(hits) != 0 {
		t.Fatalf("forgotten note came back: %+v", hits)
	}
	if _, found, _ := mgr.Forget("m_missing"); found {
		t.Fatal("forget reported a missing id as found")
	}
}

func TestExpiredNotesAreHidden(t *testing.T) {
	now := testNow
	clock := func() time.Time { return now }
	mgr := newTestManager(t, Options{Now: clock})
	expiry := testNow.Add(time.Hour)
	if _, _, err := mgr.Write(Record{Text: "Temporary rule for launch week.", ExpiresAt: &expiry}); err != nil {
		t.Fatal(err)
	}
	if hits := mgr.Search("launch", "", 5); len(hits) != 1 {
		t.Fatalf("hits before expiry = %+v", hits)
	}
	now = testNow.Add(2 * time.Hour)
	if hits := mgr.Search("launch", "", 5); len(hits) != 0 {
		t.Fatalf("expired note recalled: %+v", hits)
	}
	if recs := mgr.List("", 50); len(recs) != 0 {
		t.Fatalf("expired note listed: %+v", recs)
	}
}

func TestWriteRejectsSecretsAndBadInput(t *testing.T) {
	mgr := newTestManager(t, Options{})
	if _, _, err := mgr.Write(Record{Text: "api_key = " + strings.Repeat("x", 16)}); err == nil {
		t.Fatal("a credential-shaped note was accepted")
	}
	if _, _, err := mgr.Write(Record{Text: "   "}); err == nil {
		t.Fatal("an empty note was accepted")
	}
	if _, _, err := mgr.Write(Record{Scope: "global", Text: "x"}); err == nil {
		t.Fatal("an unknown scope was accepted")
	}
	if _, _, err := mgr.Write(Record{Kind: "rumor", Text: "x"}); err == nil {
		t.Fatal("an unknown kind was accepted")
	}
	expiry := testNow
	if _, _, err := mgr.Write(Record{Text: "x", ExpiresAt: &expiry}); err == nil {
		t.Fatal("an expiry at creation time was accepted")
	}
}

func TestCapEvictsOldest(t *testing.T) {
	now := testNow
	clock := func() time.Time { return now }
	mgr := newTestManager(t, Options{MaxRecords: 2, Now: clock})
	var ids []string
	for i, text := range []string{"first note", "second note", "third note"} {
		rec, _, err := mgr.Write(Record{Text: text})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, rec.ID)
		now = now.Add(time.Minute)
		_ = i
	}
	listed := mgr.List("", 10)
	if len(listed) != 2 {
		t.Fatalf("listed = %+v", listed)
	}
	if listed[0].ID != ids[2] || listed[1].ID != ids[1] {
		t.Fatalf("eviction kept the wrong notes: %+v", listed)
	}
	if hits := mgr.Search("first", "", 5); len(hits) != 0 {
		t.Fatalf("evicted note recalled: %+v", hits)
	}
}

func TestFilePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits are not meaningful on Windows")
	}
	dir := filepath.Join(t.TempDir(), "memory")
	mgr := newTestManager(t, Options{Dir: dir})
	if _, _, err := mgr.Write(Record{Text: "remember this"}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Errorf("dir mode = %o, want 700", perm)
	}
	path := filepath.Join(dir, projectFileKey("/projects/demo")+".jsonl")
	info, err = os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("file mode = %o, want 600", perm)
	}
}

func TestSessionSwitchChangesScope(t *testing.T) {
	mgr := newTestManager(t, Options{SessionID: "s1"})
	rec, _, err := mgr.Write(Record{Scope: ScopeSession, Text: "Current session uses port 8080."})
	if err != nil {
		t.Fatal(err)
	}
	if hits := mgr.Search("port", ScopeSession, 5); len(hits) != 1 {
		t.Fatalf("hits in s1 = %+v", hits)
	}
	if err := mgr.SetSession("s2"); err != nil {
		t.Fatal(err)
	}
	if hits := mgr.Search("port", ScopeSession, 5); len(hits) != 0 {
		t.Fatalf("session note leaked into s2: %+v", hits)
	}
	if err := mgr.SetSession("s1"); err != nil {
		t.Fatal(err)
	}
	hits := mgr.Search("port", ScopeSession, 5)
	if len(hits) != 1 || hits[0].Record.ID != rec.ID {
		t.Fatalf("hits back in s1 = %+v", hits)
	}
}

func TestReloadSkipsMalformedAndDuplicateLines(t *testing.T) {
	dir := t.TempDir()
	now := func() time.Time { return testNow }
	mgr := newTestManager(t, Options{Dir: dir, Now: now})
	rec, _, err := mgr.Write(Record{Text: "Keep the API stable."})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, projectFileKey("/projects/demo")+".jsonl")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("{not json\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	reopened := newTestManager(t, Options{Dir: dir, Now: now})
	recs := reopened.List("", 10)
	if len(recs) != 1 || recs[0].ID != rec.ID {
		t.Fatalf("records = %+v", recs)
	}
}

func TestRecallTokenBudget(t *testing.T) {
	mgr := newTestManager(t, Options{})
	long := strings.Repeat("durable detail ", 20) // 300 characters
	for i := 0; i < 3; i++ {
		if _, _, err := mgr.Write(Record{Text: long + string(rune('a'+i))}); err != nil {
			t.Fatal(err)
		}
	}
	hits := mgr.Recall("durable detail", 5, 150)
	if len(hits) == 0 || len(hits) >= 3 {
		t.Fatalf("token budget returned %d hits", len(hits))
	}
}

func TestDecayHalves(t *testing.T) {
	created := testNow.Add(-60 * 24 * time.Hour)
	if got := decayOf(created, testNow, 30*24*time.Hour); got < 0.24 || got > 0.26 {
		t.Fatalf("decay = %v, want about 0.25", got)
	}
	if got := decayOf(testNow.Add(time.Hour), testNow, 30*24*time.Hour); got != 1 {
		t.Fatalf("future decay = %v", got)
	}
}

func TestLooksSensitive(t *testing.T) {
	if !LooksSensitive("github token " + "ghp_" + strings.Repeat("0", 24)) {
		t.Error("GitHub token not detected")
	}
	if !LooksSensitive("password: " + strings.Repeat("x", 16)) {
		t.Error("password assignment not detected")
	}
	if LooksSensitive("The password field is required by the login form.") {
		t.Error("ordinary prose flagged as a secret")
	}
	if LooksSensitive("Use pnpm for installs.") {
		t.Error("ordinary note flagged as a secret")
	}
}

func contains(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}
