package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestKnowledgeDefaults(t *testing.T) {
	var cfg *KnowledgeConfig
	if !cfg.IsEnabled() {
		t.Error("knowledge is off by default")
	}
	if dir := cfg.Directory(); !strings.HasSuffix(filepath.ToSlash(dir), ".harness/knowledge") {
		t.Errorf("default dir = %q", dir)
	}
	if cfg.ChunkTokenizer() != DefaultKnowledgeChunkTokens {
		t.Errorf("chunk tokens = %d", cfg.ChunkTokenizer())
	}
	if cfg.ChunkOverlapFraction() != DefaultKnowledgeOverlap {
		t.Errorf("overlap = %v", cfg.ChunkOverlapFraction())
	}
	if cfg.FileByteLimit() != DefaultKnowledgeFileBytes {
		t.Errorf("file limit = %d", cfg.FileByteLimit())
	}
	if cfg.DocsCap() != DefaultKnowledgeMaxDocs {
		t.Errorf("docs cap = %d", cfg.DocsCap())
	}
	if cfg.SearchTokenLimit() != DefaultKnowledgeSearchToken {
		t.Errorf("search tokens = %d", cfg.SearchTokenLimit())
	}

	if (&KnowledgeConfig{ChunkTokens: 5}).ChunkTokenizer() != MinKnowledgeChunkTokens {
		t.Error("chunk tokens were not clamped up")
	}
	if (&KnowledgeConfig{ChunkTokens: 99999}).ChunkTokenizer() != MaxKnowledgeChunkTokens {
		t.Error("chunk tokens were not clamped down")
	}
	if (&KnowledgeConfig{MaxFileBytes: 1}).FileByteLimit() != MinKnowledgeFileBytes {
		t.Error("file limit was not clamped up")
	}
	if (&KnowledgeConfig{MaxDocs: 999999}).DocsCap() != MaxKnowledgeMaxDocs {
		t.Error("docs cap was not clamped")
	}
	if (&KnowledgeConfig{SearchTokens: 1}).SearchTokenLimit() != MinKnowledgeSearchToken {
		t.Error("search tokens were not clamped up")
	}
	off := false
	if (&KnowledgeConfig{Enabled: &off}).IsEnabled() {
		t.Error("enabled=false was ignored")
	}
}

func TestKnowledgeExplicitZeroOverlap(t *testing.T) {
	overlap := 0.0
	cfg := &KnowledgeConfig{ChunkOverlap: &overlap}
	if got := cfg.ChunkOverlapFraction(); got != 0 {
		t.Fatalf("explicit zero overlap = %v, want 0", got)
	}
	high := 0.75
	if got := (&KnowledgeConfig{ChunkOverlap: &high}).ChunkOverlapFraction(); got != MaxKnowledgeOverlap {
		t.Fatalf("clamped overlap = %v", got)
	}
}

func TestKnowledgeMerge(t *testing.T) {
	enabled := true
	base := &KnowledgeConfig{Dir: "/global", ChunkTokens: 400, MaxDocs: 100}
	overlap := 0.2
	overlay := &KnowledgeConfig{Enabled: &enabled, ChunkTokens: 600, ChunkOverlap: &overlap}
	merged := base.Merge(overlay)
	if merged.Dir != "/global" || merged.MaxDocs != 100 {
		t.Fatalf("merged = %+v", merged)
	}
	if merged.ChunkTokens != 600 || merged.ChunkOverlapFraction() != 0.2 || merged.Enabled == nil {
		t.Fatalf("overlay fields = %+v", merged)
	}
	if got := (*KnowledgeConfig)(nil).Merge(nil); got != nil {
		t.Fatalf("nil merge = %+v", got)
	}
	only := &KnowledgeConfig{Dir: "/x"}
	next := only.Merge(&KnowledgeConfig{SearchTokens: 300})
	if next.Dir != "/x" || next.SearchTokens != 300 {
		t.Fatalf("merge = %+v", next)
	}
}

func TestKnowledgeValidate(t *testing.T) {
	if err := (&KnowledgeConfig{}).Validate(); err != nil {
		t.Fatalf("empty config rejected: %v", err)
	}
	overlap := 0.6
	cases := []*KnowledgeConfig{
		{ChunkTokens: 50},
		{ChunkTokens: MaxKnowledgeChunkTokens + 1},
		{ChunkOverlap: &overlap},
		{MaxFileBytes: 500},
		{MaxFileBytes: MaxKnowledgeFileBytes + 1},
		{MaxDocs: MaxKnowledgeMaxDocs + 1},
		{SearchTokens: 100},
		{SearchTokens: MaxKnowledgeSearchToken + 1},
	}
	zeroOverlap := 0.0
	if err := (&KnowledgeConfig{ChunkOverlap: &zeroOverlap}).Validate(); err != nil {
		t.Errorf("an explicit zero overlap was rejected: %v", err)
	}
	negativeOverlap := -0.1
	cases = append(cases, &KnowledgeConfig{ChunkOverlap: &negativeOverlap})
	for i, cfg := range cases {
		if err := cfg.Validate(); err == nil {
			t.Errorf("case %d (%+v) was accepted", i, cfg)
		}
	}
	file := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (&KnowledgeConfig{Dir: file}).Validate(); err == nil {
		t.Error("a file used as the knowledge dir was accepted")
	}
}

func TestKnowledgeConfigJSONAndMerge(t *testing.T) {
	document := `{
	  "knowledge": {
	    "enabled": true,
	    "dir": "/tmp/kb",
	    "chunk_tokens": 400,
	    "chunk_overlap": 0,
	    "max_file_bytes": 1048576,
	    "max_docs": 20,
	    "search_tokens": 500
	  }
	}`
	var cfg Config
	if err := json.Unmarshal([]byte(document), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Knowledge == nil || !cfg.Knowledge.IsEnabled() {
		t.Fatalf("knowledge = %+v", cfg.Knowledge)
	}
	if cfg.Knowledge.Directory() != "/tmp/kb" || cfg.Knowledge.ChunkTokenizer() != 400 {
		t.Fatalf("knowledge = %+v", cfg.Knowledge)
	}
	if cfg.Knowledge.ChunkOverlapFraction() != 0 {
		t.Fatalf("explicit overlap zero was lost: %+v", cfg.Knowledge)
	}
	if cfg.Knowledge.FileByteLimit() != 1048576 || cfg.Knowledge.DocsCap() != 20 ||
		cfg.Knowledge.SearchTokenLimit() != 500 {
		t.Fatalf("knowledge = %+v", cfg.Knowledge)
	}
	merge(&cfg, Config{Knowledge: &KnowledgeConfig{ChunkTokens: 600}})
	if cfg.Knowledge.ChunkTokenizer() != 600 || cfg.Knowledge.Directory() != "/tmp/kb" {
		t.Fatalf("merged = %+v", cfg.Knowledge)
	}
}

func TestKnowledgeDirExpandsHome(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	got := (&KnowledgeConfig{Dir: "~/kb"}).Directory()
	if got != filepath.Join(home, "kb") {
		t.Fatalf("dir = %q", got)
	}
}
