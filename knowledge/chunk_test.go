package knowledge

import (
	"strings"
	"testing"
)

func TestSplitBlocksTracksHeadingsAndLines(t *testing.T) {
	text := "# Guide\n\nIntro paragraph.\n\n## Install\n\nRun the installer.\n\n## Config\n\nEdit the config.\n"
	blocks := splitBlocks(text)
	want := []struct {
		text    string
		start   int
		end     int
		heading string
	}{
		{"# Guide", 1, 1, "Guide"},
		{"Intro paragraph.", 3, 3, "Guide"},
		{"## Install", 5, 5, "Guide > Install"},
		{"Run the installer.", 7, 7, "Guide > Install"},
		{"## Config", 9, 9, "Guide > Config"},
		{"Edit the config.", 11, 11, "Guide > Config"},
	}
	if len(blocks) != len(want) {
		t.Fatalf("blocks = %d, want %d: %+v", len(blocks), len(want), blocks)
	}
	for i, w := range want {
		b := blocks[i]
		if b.text != w.text || b.start != w.start || b.end != w.end || b.heading != w.heading {
			t.Errorf("block %d = %+v, want %+v", i, b, w)
		}
	}
}

func TestSplitBlocksKeepsFencedCodeWhole(t *testing.T) {
	text := "# Code\n\n```go\nfunc a() {}\n\nfunc b() {}\n```\n\nAfter.\n"
	blocks := splitBlocks(text)
	var code *block
	for i := range blocks {
		if strings.HasPrefix(blocks[i].text, "```go") {
			code = &blocks[i]
		}
	}
	if code == nil {
		t.Fatalf("fence block missing: %+v", blocks)
	}
	if !strings.Contains(code.text, "func a() {}\n\nfunc b() {}") {
		t.Fatalf("fenced code was split at the blank line: %q", code.text)
	}
	if code.start != 3 || code.end != 7 {
		t.Fatalf("fence lines = %d-%d, want 3-7", code.start, code.end)
	}
}

func TestSplitBlocksIgnoresHeadingsInsideFence(t *testing.T) {
	text := "```\n# not a heading\n```\n\n# real\n\nBody.\n"
	blocks := splitBlocks(text)
	for _, b := range blocks {
		if b.text == "# not a heading" {
			t.Fatalf("a heading inside a fence changed the heading path: %+v", blocks)
		}
	}
	last := blocks[len(blocks)-1]
	if last.text != "Body." || last.heading != "real" {
		t.Fatalf("last block = %+v", last)
	}
}

func TestChunkDocumentCitations(t *testing.T) {
	text := "# Guide\n\nIntro paragraph.\n\n## Install\n\nRun the installer.\n"
	chunks := ChunkDocument("d_abc", "/tmp/guide.md", "", "Guide", text, ChunkOptions{Tokens: 100})
	if len(chunks) != 1 {
		t.Fatalf("chunks = %d, want 1: %+v", len(chunks), chunks)
	}
	c := chunks[0]
	if c.ID != "d_abc-00000" || c.DocID != "d_abc" || c.Path != "/tmp/guide.md" || c.Title != "Guide" {
		t.Fatalf("chunk identity = %+v", c)
	}
	if c.StartLine != 1 || c.EndLine != 7 {
		t.Fatalf("lines = %d-%d, want 1-7", c.StartLine, c.EndLine)
	}
	if got := c.Citation(); got != "/tmp/guide.md:1-7" {
		t.Fatalf("citation = %q", got)
	}
	urlChunk := Chunk{URL: "https://example.com/a", StartLine: 4, EndLine: 9}
	if got := urlChunk.Citation(); got != "https://example.com/a:4-9" {
		t.Fatalf("url citation = %q", got)
	}
}

func TestChunkOverlapBetweenNeighbors(t *testing.T) {
	var paras []string
	for _, word := range []string{"alpha", "bravo", "charlie", "delta", "echo", "foxtrot", "golf",
		"hotel", "india", "juliet", "kilo", "lima", "mike", "november", "oscar", "papa"} {
		paras = append(paras, "Paragraph "+word+" has a few words in it.")
	}
	text := strings.Join(paras, "\n\n")
	chunks := ChunkDocument("d_x", "/tmp/x.txt", "", "x", text, ChunkOptions{Tokens: 100, Overlap: 0.25})
	if len(chunks) < 2 {
		t.Fatalf("chunks = %d, want at least 2: %+v", len(chunks), chunks)
	}
	for i := 1; i < len(chunks); i++ {
		if chunks[i].StartLine > chunks[i-1].EndLine {
			t.Fatalf("chunk %d starts at %d after chunk %d ended at %d: no overlap",
				i, chunks[i].StartLine, i-1, chunks[i-1].EndLine)
		}
	}
}

func TestChunkDocumentCJK(t *testing.T) {
	var parts []string
	for i := 0; i < 20; i++ {
		parts = append(parts, "这是第"+strings.Repeat("一", 3)+"段用于测试分块的中文内容，包含足够多的字符来产生多个分片。")
	}
	text := "# 中文文档\n\n" + strings.Join(parts, "\n\n")
	chunks := ChunkDocument("d_zh", "/tmp/zh.md", "", "中文文档", text, ChunkOptions{Tokens: 100, Overlap: 0.1})
	if len(chunks) < 2 {
		t.Fatalf("CJK chunks = %d, want at least 2", len(chunks))
	}
	for _, c := range chunks {
		if c.Heading != "中文文档" {
			t.Fatalf("heading = %q", c.Heading)
		}
		if c.StartLine < 1 || c.EndLine < c.StartLine {
			t.Fatalf("bad lines %d-%d", c.StartLine, c.EndLine)
		}
	}
}

func TestChunkDocumentSplitsLongLine(t *testing.T) {
	line := strings.Repeat("中", 1200)
	chunks := ChunkDocument("d_long", "/tmp/long.txt", "", "long", line, ChunkOptions{Tokens: 100})
	if len(chunks) < 5 {
		t.Fatalf("long line produced %d chunks", len(chunks))
	}
	for _, c := range chunks {
		if c.StartLine != 1 || c.EndLine != 1 {
			t.Fatalf("line numbers = %d-%d", c.StartLine, c.EndLine)
		}
		if got := len([]rune(c.Text)); got > 140 {
			t.Fatalf("chunk holds %d runes, above the target window", got)
		}
	}
}

func TestChunkOptionsClamp(t *testing.T) {
	opts := ChunkOptions{Tokens: 5, Overlap: 2}.normalized()
	if opts.Tokens != MinChunkTokens || opts.Overlap != 0.5 {
		t.Fatalf("normalized = %+v", opts)
	}
	opts = ChunkOptions{Tokens: 99999, Overlap: -1}.normalized()
	if opts.Tokens != MaxChunkTokens || opts.Overlap != 0 {
		t.Fatalf("normalized = %+v", opts)
	}
}
