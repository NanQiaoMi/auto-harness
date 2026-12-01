package eval

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// boardReport builds a matrix report with the given numbers.
func boardReport(passRate float64, heldOut float64, passed int, cost float64) *MatrixReport {
	return &MatrixReport{
		SchemaVersion: SchemaVersion,
		Summary: MatrixSummary{
			Suites: 2, Tasks: 10, Passed: passed, PassRate: passRate,
			HeldOutTasks: 2, HeldOutPassRate: heldOut, CostUSD: cost,
		},
	}
}

func TestBuildBoardRanksByPassRateThenCost(t *testing.T) {
	board := BuildBoard([]*MatrixReport{
		boardReport(0.60, 0.50, 6, 1.0), // cheap per pass: 0.1667
		boardReport(0.80, 0.75, 8, 4.0), // 0.5
		boardReport(0.80, 0.75, 8, 2.0), // 0.25
	}, BoardOptions{
		Labels: []string{"small", "big-a", "big-b"},
		Now:    func() time.Time { return time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC) },
	})
	if len(board.Entries) != 3 {
		t.Fatalf("entries = %d", len(board.Entries))
	}
	if strings.Join(board.Ranking, ",") != "big-b,big-a,small" {
		t.Fatalf("ranking = %v", board.Ranking)
	}
	if board.Entries[0].Rank != 1 || board.Entries[2].Rank != 3 {
		t.Fatalf("ranks = %+v", board.Entries)
	}
	if got := board.Entries[0].CostPerPass; got < 0.24 || got > 0.26 {
		t.Fatalf("cost per pass = %v", got)
	}
	if board.Entries[2].HeldOutRate != 0.5 {
		t.Fatalf("held-out rate = %v", board.Entries[2].HeldOutRate)
	}
}

func TestBuildBoardWithoutPassesHasNoCostPerPass(t *testing.T) {
	board := BuildBoard([]*MatrixReport{boardReport(0, 0, 0, 1.0)}, BoardOptions{Labels: []string{"broken"}})
	if board.Entries[0].CostPerPass != 0 {
		t.Fatalf("cost per pass = %v", board.Entries[0].CostPerPass)
	}
	markdown := RenderBoardMarkdown(board)
	if !strings.Contains(markdown, "| — |") {
		t.Fatalf("markdown = %s", markdown)
	}
}

func TestBuildBoardLabels(t *testing.T) {
	report := &MatrixReport{Entries: []MatrixEntry{{Name: "coding", Dir: "/x/packs/coding/evals"}}}
	board := BuildBoard([]*MatrixReport{report}, BoardOptions{})
	if board.Entries[0].Name != "coding" {
		t.Fatalf("name = %q", board.Entries[0].Name)
	}
	// No label, no name, no dir: a positional fallback keeps the row
	// addressable.
	board = BuildBoard([]*MatrixReport{{}}, BoardOptions{})
	if board.Entries[0].Name != "candidate-1" {
		t.Fatalf("name = %q", board.Entries[0].Name)
	}
	// An explicit label wins over everything.
	board = BuildBoard([]*MatrixReport{report}, BoardOptions{Labels: []string{"opus"}})
	if board.Entries[0].Name != "opus" {
		t.Fatalf("name = %q", board.Entries[0].Name)
	}
}

func TestRenderBoardMarkdown(t *testing.T) {
	board := BuildBoard([]*MatrixReport{
		boardReport(0.9, 0.8, 9, 1.0),
		boardReport(0.5, 0.4, 5, 0.2),
	}, BoardOptions{Labels: []string{"a", "b"}})
	markdown := RenderBoardMarkdown(board)
	for _, want := range []string{"# Eval board", "| 1 | a |", "| 2 | b |", "Best pass rate: **a**", "cheapest per passed run: **b**"} {
		if !strings.Contains(markdown, want) {
			t.Fatalf("markdown lacks %q:\n%s", want, markdown)
		}
	}
}

func TestWriteAndLoadBoardReports(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "a.json")
	second := filepath.Join(dir, "b.json")
	for path, rate := range map[string]float64{first: 0.9, second: 0.6} {
		report := boardReport(rate, 0, int(rate*10), 1.0)
		if err := writeJSONFile(path, report); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	reports, err := LoadReports([]string{first, second})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(reports) != 2 {
		t.Fatalf("reports = %d", len(reports))
	}
	board := BuildBoard(reports, BoardOptions{Labels: []string{"first", "second"}})
	jsonPath := filepath.Join(dir, "board.json")
	markdownPath := filepath.Join(dir, "board.md")
	if err := WriteBoard(board, jsonPath, markdownPath); err != nil {
		t.Fatalf("write board: %v", err)
	}
	data, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Board
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(decoded.Entries) != 2 || decoded.Ranking[0] != "first" {
		t.Fatalf("board = %+v", decoded)
	}
	if _, err := os.Stat(markdownPath); err != nil {
		t.Fatalf("markdown: %v", err)
	}
	if _, err := LoadReports([]string{filepath.Join(dir, "missing.json")}); err == nil {
		t.Fatal("a missing report must fail")
	}
}
