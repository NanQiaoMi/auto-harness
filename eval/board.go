package eval

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
)

// Board ranks several matrix runs against each other.
//
// A matrix answers "did this change regress"; a board answers "which model,
// profile or configuration is best for this task set". They read the same
// reports — one per candidate — and the interesting columns are the ones a
// single report cannot show: cost per passed run, and the held-out rate beside
// the public one so a configuration that only wins on the tasks it was tuned
// on is visible.
type Board struct {
	SchemaVersion string       `json:"schema_version"`
	GeneratedAt   string       `json:"generated_at"`
	Entries       []BoardEntry `json:"entries"`
	// Ranking is the entry names in rank order.
	Ranking []string `json:"ranking"`
}

// BoardEntry is one candidate's numbers.
type BoardEntry struct {
	// Name labels the candidate; a caller that reads reports from files uses
	// the file name, a caller that knows the model uses the model id.
	Name string `json:"name"`
	// Model is the model recorded in the report, when it has one.
	Model string `json:"model,omitempty"`
	// Rank is 1-based, by pass rate and then cost per passed run.
	Rank   int `json:"rank"`
	Suites int `json:"suites"`
	// Tasks and Passed count public runs; held-out runs are separate.
	Tasks       int     `json:"tasks"`
	Passed      int     `json:"passed"`
	PassRate    float64 `json:"pass_rate"`
	HeldOutRuns int     `json:"held_out_runs"`
	HeldOutRate float64 `json:"held_out_pass_rate"`
	// CostUSD is the total cost of the public runs.
	CostUSD float64 `json:"cost_usd"`
	// CostPerPass is CostUSD divided by passed public runs; zero when
	// nothing passed.
	CostPerPass float64 `json:"cost_per_pass_usd,omitempty"`
}

// BoardOptions configures BuildBoard.
type BoardOptions struct {
	// Labels are names for the reports, in the same order. A missing label
	// falls back to the report's suite directory or "candidate-N".
	Labels []string
	// Now is injectable for tests.
	Now func() time.Time
}

// BuildBoard ranks the reports.
//
// Ranking is pass rate first and cost per passed run second: a configuration
// that wins by a point but costs five times as much is not obviously the better
// default, and the board should not hide that behind a single number.
func BuildBoard(reports []*MatrixReport, opts BoardOptions) Board {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	board := Board{
		SchemaVersion: SchemaVersion,
		GeneratedAt:   now().UTC().Format(time.RFC3339),
	}
	for index, report := range reports {
		if report == nil {
			continue
		}
		entry := BoardEntry{
			Suites:   report.Summary.Suites,
			Tasks:    report.Summary.Tasks,
			Passed:   report.Summary.Passed,
			PassRate: report.Summary.PassRate,
			CostUSD:  report.Summary.CostUSD,
		}
		entry.HeldOutRuns = report.Summary.HeldOutTasks
		entry.HeldOutRate = report.Summary.HeldOutPassRate
		if entry.Passed > 0 {
			entry.CostPerPass = entry.CostUSD / float64(entry.Passed)
		}
		entry.Name = boardLabel(report, opts.Labels, index)
		board.Entries = append(board.Entries, entry)
	}

	sort.SliceStable(board.Entries, func(i, j int) bool {
		a, b := board.Entries[i], board.Entries[j]
		if a.PassRate != b.PassRate {
			return a.PassRate > b.PassRate
		}
		if a.CostPerPass != b.CostPerPass {
			return a.CostPerPass < b.CostPerPass
		}
		return a.Name < b.Name
	})
	for index := range board.Entries {
		board.Entries[index].Rank = index + 1
		board.Ranking = append(board.Ranking, board.Entries[index].Name)
	}
	return board
}

// boardLabel picks one candidate's name.
func boardLabel(report *MatrixReport, labels []string, index int) string {
	if index < len(labels) && strings.TrimSpace(labels[index]) != "" {
		return strings.TrimSpace(labels[index])
	}
	if len(report.Entries) == 1 && report.Entries[0].Name != "" {
		return report.Entries[0].Name
	}
	if len(report.Entries) > 0 {
		if base := strings.TrimSpace(report.Entries[0].Dir); base != "" {
			return base
		}
	}
	return fmt.Sprintf("candidate-%d", index+1)
}

// RenderBoardMarkdown renders the board as a table.
func RenderBoardMarkdown(board Board) string {
	var b strings.Builder
	b.WriteString("# Eval board\n\n")
	fmt.Fprintf(&b, "Generated: %s\n\n", board.GeneratedAt)
	b.WriteString("| rank | candidate | model | pass rate | held-out | tasks | cost USD | USD per pass |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|\n")
	for _, entry := range board.Entries {
		model := entry.Model
		if model == "" {
			model = "—"
		}
		costPerPass := "—"
		if entry.CostPerPass > 0 {
			costPerPass = fmt.Sprintf("%.4f", entry.CostPerPass)
		}
		fmt.Fprintf(&b, "| %d | %s | %s | %.1f%% | %.1f%% | %d | %.4f | %s |\n",
			entry.Rank, entry.Name, model, entry.PassRate*100,
			entry.HeldOutRate*100, entry.Tasks, entry.CostUSD, costPerPass)
	}
	best := board.Entries[0]
	fmt.Fprintf(&b, "\nBest pass rate: **%s** (%.1f%%); cheapest per passed run: **%s**.\n",
		best.Name, best.PassRate*100, cheapestPerPass(board))
	return b.String()
}

// cheapestPerPass names the entry with the lowest cost per passed run.
func cheapestPerPass(board Board) string {
	best := ""
	bestCost := 0.0
	for _, entry := range board.Entries {
		if entry.CostPerPass <= 0 {
			continue
		}
		if best == "" || entry.CostPerPass < bestCost {
			best, bestCost = entry.Name, entry.CostPerPass
		}
	}
	if best == "" {
		return "—"
	}
	return best
}

// WriteBoard writes the JSON and Markdown forms.
func WriteBoard(board Board, jsonPath, markdownPath string) error {
	if strings.TrimSpace(jsonPath) != "" {
		if err := writeJSONFile(jsonPath, board); err != nil {
			return err
		}
	}
	if strings.TrimSpace(markdownPath) != "" {
		if err := os.WriteFile(markdownPath, []byte(RenderBoardMarkdown(board)), 0o644); err != nil {
			return fmt.Errorf("eval: %w", err)
		}
	}
	return nil
}

// LoadReports reads several matrix reports.
func LoadReports(paths []string) ([]*MatrixReport, error) {
	reports := make([]*MatrixReport, 0, len(paths))
	for _, path := range paths {
		report, err := LoadMatrixReport(path)
		if err != nil {
			return nil, err
		}
		reports = append(reports, report)
	}
	return reports, nil
}

// MarshalBoard is used by the CLI's -json (stdout) path.
func MarshalBoard(board Board) ([]byte, error) {
	return json.MarshalIndent(board, "", "  ")
}
