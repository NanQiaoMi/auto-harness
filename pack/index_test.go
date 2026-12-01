package pack

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBuildIndexFromTheRepositoryPacks(t *testing.T) {
	index, err := BuildIndex([]string{filepath.Join("..", "packs")}, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if index.SchemaVersion != IndexSchemaVersion || index.GeneratedAt == "" {
		t.Fatalf("index = %+v", index)
	}
	if len(index.Packs) != 5 {
		t.Fatalf("packs = %d: %+v", len(index.Packs), index.Packs)
	}
	names := make([]string, 0, len(index.Packs))
	for _, entry := range index.Packs {
		names = append(names, entry.Name)
		if entry.Domain == "" || entry.Version == "" {
			t.Fatalf("entry = %+v", entry)
		}
		if entry.Profile == "" {
			t.Fatalf("%s has no profile", entry.Name)
		}
	}
	if strings.Join(names, ",") != "coding,data,docs,ops,research" {
		t.Fatalf("names = %v", names)
	}
}

func TestBuildIndexSkipsBrokenAndDuplicatePacks(t *testing.T) {
	root := t.TempDir()
	// A valid pack.
	good := filepath.Join(root, "good")
	if err := os.MkdirAll(good, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"schema_version":1,"name":"good","version":"0.1.0","domain":"coding","profiles":["coding"]}`
	if err := os.WriteFile(filepath.Join(good, ManifestFile), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	// A pack is only valid when its named profile exists.
	if err := os.MkdirAll(filepath.Join(good, "profiles"), 0o755); err != nil {
		t.Fatal(err)
	}
	profile := `{"schema_version":1,"name":"coding","model":"claude-sonnet-5-5"}`
	if err := os.WriteFile(filepath.Join(good, "profiles", "coding.json"), []byte(profile), 0o644); err != nil {
		t.Fatal(err)
	}
	// A broken one.
	broken := filepath.Join(root, "broken")
	if err := os.MkdirAll(broken, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(broken, ManifestFile), []byte(`{"schema_version":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	index, err := BuildIndex([]string{root}, time.Now())
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if len(index.Packs) != 1 || index.Packs[0].Name != "good" {
		t.Fatalf("packs = %+v", index.Packs)
	}
	if _, err := BuildIndex([]string{filepath.Join(root, "missing")}, time.Now()); err == nil {
		t.Fatal("a missing root must fail")
	}
}

// testIndex builds a small index for ranking tests.
func testIndex() *Index {
	return &Index{SchemaVersion: IndexSchemaVersion, Packs: []IndexEntry{
		{Name: "coding", Domain: "coding", Description: "Repository work: code, tests, configuration.", Tags: []string{"go"}},
		{Name: "data", Domain: "data", Description: "CSV and JSONL analysis.", Tags: []string{"csv"}},
		{Name: "coding-frontend", Domain: "coding", Description: "UI work in the coding family.", Tags: []string{"ts"}},
		{Name: "ops", Domain: "ops", Description: "Logs, configs and incidents.", Tags: []string{"logs"}},
	}}
}

func TestSearchRanking(t *testing.T) {
	index := testIndex()
	cases := []struct {
		query  string
		domain string
		tags   []string
		want   []string
	}{
		{"coding", "", nil, []string{"coding", "coding-frontend"}}, // exact, then prefix
		{"cod", "", nil, []string{"coding", "coding-frontend"}},    // prefix
		{"ing", "", nil, []string{"coding", "coding-frontend"}},    // substring
		{"data", "", nil, []string{"data"}},                        // exact name
		{"logs", "", nil, []string{"ops"}},                         // tag
		{"incidents", "", nil, []string{"ops"}},                    // description
		{"", "coding", nil, []string{"coding", "coding-frontend"}}, // domain filter
		{"", "", []string{"csv"}, []string{"data"}},                // tag filter
		{"", "", []string{"csv", "go"}, nil},                       // no entry has both
		{"nothing-matches", "", nil, nil},
		{"", "", nil, []string{"coding", "coding-frontend", "data", "ops"}}, // all, name order
	}
	for _, testCase := range cases {
		scores := index.Search(testCase.query, testCase.domain, testCase.tags)
		got := make([]string, 0, len(scores))
		for _, score := range scores {
			got = append(got, score.Entry.Name)
		}
		if strings.Join(got, ",") != strings.Join(testCase.want, ",") {
			t.Fatalf("Search(%q, %q, %v) = %v, want %v",
				testCase.query, testCase.domain, testCase.tags, got, testCase.want)
		}
	}
	// The exact name match scores higher than the prefix match.
	scores := index.Search("coding", "", nil)
	if len(scores) != 2 || scores[0].Points <= scores[1].Points {
		t.Fatalf("scores = %+v", scores)
	}
}

func TestLoadIndex(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "index.json")
	if err := WriteIndex(path, *testIndex()); err != nil {
		t.Fatalf("write: %v", err)
	}
	index, err := LoadIndex(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(index.Packs) != 4 || index.SchemaVersion != IndexSchemaVersion {
		t.Fatalf("index = %+v", index)
	}

	if _, err := LoadIndex(""); err == nil {
		t.Fatal("an empty source must fail")
	}
	if _, err := LoadIndex(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("a missing file must fail")
	}
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte(`{"schema_version":9}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadIndex(bad); err == nil {
		t.Fatal("an unsupported schema must fail")
	}
	if err := os.WriteFile(bad, []byte(`not json`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadIndex(bad); err == nil {
		t.Fatal("invalid JSON must fail")
	}
	// Plain HTTP outside loopback is refused before any request is made.
	if _, err := LoadIndex("http://example.test/index.json"); err == nil {
		t.Fatal("plain HTTP to a remote host must be refused")
	}
}

func TestIndexJSONShape(t *testing.T) {
	data, err := json.Marshal(testIndex())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"schema_version":1`, `"name":"coding"`, `"domain":"coding"`, `"tags":["go"]`} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("json lacks %q: %s", want, data)
		}
	}
}
