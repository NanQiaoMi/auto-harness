package runtime

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/ext"
)

func TestBuildKnowledgeTools(t *testing.T) {
	cfg := &config.Config{Knowledge: &config.KnowledgeConfig{Dir: t.TempDir()}}
	workdir := t.TempDir()
	mgr, list, err := buildKnowledge(context.Background(), cfg, workdir, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if mgr == nil {
		t.Fatal("knowledge manager is nil")
	}
	names := webToolNames(list)
	if len(names) != 3 || names[0] != "knowledge_search" || names[1] != "knowledge_ingest" ||
		names[2] != "knowledge_list" {
		t.Fatalf("tools = %v", names)
	}
	if !strings.HasPrefix(mgr.Dir(), cfg.Knowledge.Directory()) {
		t.Fatalf("manager dir %q is not under the configured root %q", mgr.Dir(), cfg.Knowledge.Directory())
	}
}

func TestBuildKnowledgeDisabled(t *testing.T) {
	off := false
	cfg := &config.Config{Knowledge: &config.KnowledgeConfig{Enabled: &off}}
	mgr, list, err := buildKnowledge(context.Background(), cfg, t.TempDir(), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if mgr != nil || len(list) != 0 {
		t.Fatalf("disabled knowledge built %v", webToolNames(list))
	}
}

func TestBuildKnowledgeRejectsBadConfig(t *testing.T) {
	cfg := &config.Config{Knowledge: &config.KnowledgeConfig{ChunkTokens: 50, Dir: t.TempDir()}}
	if _, _, err := buildKnowledge(context.Background(), cfg, t.TempDir(), true, nil); err == nil {
		t.Fatal("an invalid knowledge config was accepted")
	}
}

func TestKnowledgeSummary(t *testing.T) {
	if got := knowledgeSummary(nil); !strings.Contains(got, "chunk 800") ||
		!strings.Contains(got, "search 2000 tokens") {
		t.Errorf("summary = %q", got)
	}
	off := false
	cfg := &config.Config{Knowledge: &config.KnowledgeConfig{Enabled: &off}}
	if got := knowledgeSummary(cfg); got != "off" {
		t.Errorf("disabled summary = %q", got)
	}
}

func TestKnowledgeCommand(t *testing.T) {
	cfg := &config.Config{Knowledge: &config.KnowledgeConfig{Dir: t.TempDir()}}
	mgr, _, err := buildKnowledge(context.Background(), cfg, t.TempDir(), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	commands := ext.NewCommandRegistry()
	registerKnowledgeCommands(commands, mgr)
	cmd, ok := commands.Get("knowledge")
	if !ok {
		t.Fatal("knowledge command was not registered")
	}
	if err := cmd.Handler(context.Background(), "ingest /does/not/exist.md"); err == nil {
		t.Fatal("ingesting a missing path succeeded")
	}
	if err := cmd.Handler(context.Background(), "bogus"); err == nil {
		t.Fatal("an unknown subcommand succeeded")
	}
	doc := filepath.Join(t.TempDir(), "note.md")
	if err := os.WriteFile(doc, []byte("# Note\n\nThe cache stores parsed pages.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Handler(context.Background(), "ingest "+doc); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if err := cmd.Handler(context.Background(), "search cache"); err != nil {
		t.Fatalf("search: %v", err)
	}
	if err := cmd.Handler(context.Background(), ""); err != nil {
		t.Fatalf("list: %v", err)
	}
	docs := mgr.List("")
	if len(docs) != 1 {
		t.Fatalf("docs = %+v", docs)
	}
	if err := cmd.Handler(context.Background(), "remove "+docs[0].DocID); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if mgr.Count() != 0 {
		t.Fatalf("remove left %d documents", mgr.Count())
	}
}
