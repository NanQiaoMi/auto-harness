package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeTestFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadCacheAnswersUnchangedForIdenticalContent(t *testing.T) {
	dir := t.TempDir()
	content := strings.Repeat("package sample\n\nfunc f() {}\n", 30)
	writeTestFile(t, dir, "a.go", content)
	tool := NewReadToolAt(dir)

	first := execTool(t, tool, `{"path":"a.go"}`)
	if first.IsError {
		t.Fatalf("first read: %s", first.Content)
	}
	if !strings.Contains(first.Content, "sample") {
		t.Fatalf("first read has no content: %q", first.Content)
	}

	second := execTool(t, tool, `{"path":"a.go"}`)
	if second.IsError {
		t.Fatalf("second read: %s", second.Content)
	}
	if !strings.HasPrefix(second.Content, "unchanged:") {
		t.Fatalf("second read = %q, want an unchanged marker", second.Content)
	}
	if strings.Contains(second.Content, "func f()") {
		t.Fatalf("unchanged read repeated the content: %q", second.Content)
	}
	if len(second.Content) >= len(first.Content)/4 {
		t.Fatalf("unchanged marker is not compact: first=%d second=%d bytes",
			len(first.Content), len(second.Content))
	}
}

func TestReadCacheKeepsUnchangedAfterTouch(t *testing.T) {
	dir := t.TempDir()
	content := strings.Repeat("line\n", 100)
	path := writeTestFile(t, dir, "a.txt", content)
	tool := NewReadToolAt(dir)

	execTool(t, tool, `{"path":"a.txt"}`)

	// A touch changes mtime but not content.
	if err := os.Chtimes(path, timeZero(), timeZero().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	second := execTool(t, tool, `{"path":"a.txt"}`)
	if !strings.HasPrefix(second.Content, "unchanged:") {
		t.Fatalf("touched file = %q, want unchanged", second.Content)
	}
}

func TestReadCacheReturnsFullContentAfterChange(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "a.txt", strings.Repeat("old\n", 100))
	tool := NewReadToolAt(dir)

	execTool(t, tool, `{"path":"a.txt"}`)
	writeTestFile(t, dir, "a.txt", strings.Repeat("new\n", 100))
	res := execTool(t, tool, `{"path":"a.txt"}`)
	if strings.HasPrefix(res.Content, "unchanged:") {
		t.Fatalf("changed file answered unchanged: %q", res.Content)
	}
	if !strings.Contains(res.Content, "new") {
		t.Fatalf("changed file did not return new content: %q", res.Content)
	}
}

func TestReadCacheKeysByRange(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "a.txt", strings.Repeat("line\n", 100))
	tool := NewReadToolAt(dir)

	execTool(t, tool, `{"path":"a.txt","offset":1,"limit":10}`)
	second := execTool(t, tool, `{"path":"a.txt","offset":1,"limit":10}`)
	if !strings.HasPrefix(second.Content, "unchanged:") {
		t.Fatalf("same range = %q, want unchanged", second.Content)
	}
	other := execTool(t, tool, `{"path":"a.txt","offset":11,"limit":10}`)
	if strings.HasPrefix(other.Content, "unchanged:") {
		t.Fatalf("different range reused the cache: %q", other.Content)
	}
	if !strings.Contains(other.Content, "line") {
		t.Fatalf("different range returned no content: %q", other.Content)
	}

	execTool(t, tool, `{"path":"a.txt","offset":11,"limit":10}`)
	reset := tool.ResetRetained
	if reset == nil {
		t.Fatal("read tool has no ResetRetained hook")
	}
	reset()
	afterReset := execTool(t, tool, `{"path":"a.txt","offset":1,"limit":10}`)
	if strings.HasPrefix(afterReset.Content, "unchanged:") {
		t.Fatalf("reset cache still answered unchanged: %q", afterReset.Content)
	}
}

func TestReadCacheLeavesImagesAlone(t *testing.T) {
	dir := t.TempDir()
	im := image.NewRGBA(image.Rect(0, 0, 4, 4))
	im.Set(0, 0, color.RGBA{G: 200, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, im); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pic.png"), buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	tool := NewReadToolAt(dir)

	first := execTool(t, tool, `{"path":"pic.png"}`)
	second := execTool(t, tool, `{"path":"pic.png"}`)
	if len(second.Images) != 1 {
		t.Fatalf("second image read returned %d images", len(second.Images))
	}
	if strings.HasPrefix(second.Content, "unchanged:") || second.Content != first.Content {
		t.Fatalf("image reads changed: first=%q second=%q", first.Content, second.Content)
	}
}

func TestRegistryResetRetainedCallsEveryHook(t *testing.T) {
	reg := NewRegistry()
	var resets int
	if err := reg.Register(&Tool{
		Name:       "cached",
		Parameters: map[string]any{"type": "object"},
		Execute: func(ctx context.Context, callID string, args json.RawMessage, onUpdate func(Update)) (Result, error) {
			return Result{}, nil
		},
		ResetRetained: func() { resets++ },
	}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(&Tool{
		Name:       "plain",
		Parameters: map[string]any{"type": "object"},
		Execute: func(ctx context.Context, callID string, args json.RawMessage, onUpdate func(Update)) (Result, error) {
			return Result{}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	reg.ResetRetained()
	if resets != 1 {
		t.Fatalf("resets = %d, want 1", resets)
	}
}

// timeZero is a fixed timestamp for Chtimes; it keeps the test free of
// wall-clock dependencies beyond ordering.
func timeZero() time.Time {
	return time.Unix(1_700_000_000, 0)
}
