package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// MatrixOptions describes one run over several suites.
type MatrixOptions struct {
	// Roots are directories to scan. A root may be a packs directory (its
	// children are packs, each with an `evals` subdirectory) or a single
	// suite directory.
	Roots []string
	// ReportPath and MarkdownPath are the aggregate outputs.
	ReportPath   string
	MarkdownPath string
	// Baseline is an earlier aggregate report to compare against.
	Baseline string
	// Gate fails the run when the comparison regresses.
	Gate bool
	// Tolerance configures the comparison.
	Tolerance GateTolerance
	// Runner runs one suite. It defaults to RunSuite; tests inject a fake.
	Runner func(context.Context, Options) (*Report, error)
	// SuiteOptions are passed to every suite run.
	SuiteOptions Options
	// Now is injectable for tests.
	Now func() time.Time
}

// GateTolerance is how much worse a run may get before the gate fails.
type GateTolerance struct {
	// MaxPassRateDrop is the allowed absolute drop in pass rate (0.05 =
	// five percentage points).
	MaxPassRateDrop float64
	// MaxCostIncrease is the allowed relative increase in mean cost per
	// run (0.25 = 25%).
	MaxCostIncrease float64
}

// DefaultTolerance is the gate's default: a five point pass-rate drop or a
// quarter more cost per run is a regression, smaller movements are noise.
var DefaultTolerance = GateTolerance{MaxPassRateDrop: 0.05, MaxCostIncrease: 0.25}

// MatrixEntry is one suite's result.
type MatrixEntry struct {
	Name   string `json:"name"`
	Dir    string `json:"dir"`
	Tasks  int    `json:"tasks"`
	Passed int    `json:"passed"`
	Failed int    `json:"failed"`
	// HeldOut counts the tasks marked held_out in this suite.
	HeldOut int `json:"held_out,omitempty"`
	// PassRate is the suite's public pass rate (held-out tasks excluded).
	PassRate float64 `json:"pass_rate"`
	// CostUSD is the suite's total cost.
	CostUSD float64 `json:"cost_usd,omitempty"`
	// Error is set when the suite could not run at all.
	Error string `json:"error,omitempty"`
}

// MatrixSummary aggregates the suites.
type MatrixSummary struct {
	Suites   int     `json:"suites"`
	Failed   int     `json:"failed_suites"`
	Tasks    int     `json:"tasks"`
	Passed   int     `json:"passed"`
	PassRate float64 `json:"pass_rate"`
	// HeldOutTasks and HeldOutPassRate are reported separately so a public
	// improvement cannot hide a held-out regression.
	HeldOutTasks    int     `json:"held_out_tasks"`
	HeldOutPassRate float64 `json:"held_out_pass_rate"`
	CostUSD         float64 `json:"cost_usd,omitempty"`
}

// GateResult is the comparison against a baseline.
type GateResult struct {
	Passed          bool     `json:"passed"`
	BaselinePath    string   `json:"baseline_path,omitempty"`
	BaselineRate    float64  `json:"baseline_pass_rate"`
	CurrentRate     float64  `json:"current_pass_rate"`
	BaselineCost    float64  `json:"baseline_cost_usd,omitempty"`
	CurrentCost     float64  `json:"current_cost_usd,omitempty"`
	MaxRateDrop     float64  `json:"max_rate_drop"`
	MaxCostIncrease float64  `json:"max_cost_increase"`
	Problems        []string `json:"problems,omitempty"`
}

// MatrixReport is the aggregate document.
type MatrixReport struct {
	SchemaVersion string        `json:"schema_version"`
	GeneratedAt   string        `json:"generated_at"`
	Entries       []MatrixEntry `json:"entries"`
	Summary       MatrixSummary `json:"summary"`
	// Tasks is the per-task roll-up of every suite: the same TaskSummary a
	// single-suite report carries, with Suite set to the matrix suite (pack)
	// name. It is optional: reports written before it existed still load,
	// and `eval compare` degrades to comparing totals for them.
	Tasks []TaskSummary `json:"tasks,omitempty"`
	Gate  *GateResult   `json:"gate,omitempty"`
}

// RunMatrix runs several suites and writes one report.
func RunMatrix(ctx context.Context, opts MatrixOptions) (*MatrixReport, error) {
	if opts.Runner == nil {
		opts.Runner = RunSuite
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if len(opts.Roots) == 0 {
		return nil, fmt.Errorf("eval: at least one root is required")
	}
	suites, err := DiscoverSuites(opts.Roots)
	if err != nil {
		return nil, err
	}
	if len(suites) == 0 {
		return nil, fmt.Errorf("eval: no suites found under %s", strings.Join(opts.Roots, ", "))
	}

	report := &MatrixReport{
		SchemaVersion: SchemaVersion,
		GeneratedAt:   opts.Now().UTC().Format(time.RFC3339),
	}
	var suiteReports []*Report
	traceRoot, traceBase := matrixTraceRoot(opts)
	traceDirs := map[string]bool{}
	for _, suite := range suites {
		entry := MatrixEntry{Name: suite.Name, Dir: suite.Dir}
		suiteOpts := opts.SuiteOptions
		suiteOpts.Dir = suite.Dir
		// Each suite writes no report of its own: the matrix owns the
		// output, and a per-suite file would only be a copy.
		suiteOpts.ReportPath = ""
		suiteOpts.MarkdownPath = ""
		// Kept traces go under one directory per suite: two suites may
		// hold a task with the same id, and their run ids would collide.
		if traceRoot != "" {
			suiteOpts.TraceDir = filepath.Join(traceRoot, uniqueTraceSegment(suite.Name, traceDirs))
			suiteOpts.TraceBase = traceBase
		}
		// A pack suite needs the pack active, or the child run has none of
		// its profile, skills or permission rules. The layout says which.
		packDir := filepath.Dir(suite.Dir)
		if info, err := os.Stat(filepath.Join(packDir, "pack.json")); err == nil && !info.IsDir() {
			suiteOpts.ExtraArgs = append([]string{"-pack", packDir}, suiteOpts.ExtraArgs...)
		}
		result, runErr := opts.Runner(ctx, suiteOpts)
		if runErr != nil {
			entry.Error = runErr.Error()
			report.Entries = append(report.Entries, entry)
			continue
		}
		entry.Tasks = result.Summary.Tasks
		entry.Passed = result.Summary.Passed
		entry.Failed = result.Summary.Failed
		entry.PassRate = result.Summary.PassRate
		entry.CostUSD = result.Summary.TotalCostUSD
		entry.HeldOut = countHeldOut(result.Tasks)
		// Carry the per-task detail into the aggregate: a total alone cannot
		// say which task moved, and `eval compare --per-task` reads this
		// list. The suite name is the matrix entry's name, so a row reads
		// "coding/fix-parse" however the task file spells its own suite.
		for _, task := range result.Tasks {
			task.Suite = entry.Name
			report.Tasks = append(report.Tasks, task)
		}
		suiteReports = append(suiteReports, result)
		report.Entries = append(report.Entries, entry)
	}
	report.Summary = summariseMatrix(report.Entries, suiteReports)

	if strings.TrimSpace(opts.Baseline) != "" {
		baseline, err := LoadMatrixReport(opts.Baseline)
		if err != nil {
			return nil, fmt.Errorf("eval: baseline: %w", err)
		}
		gate := CompareMatrix(baseline, report, opts.Tolerance)
		gate.BaselinePath = opts.Baseline
		report.Gate = &gate
	}

	if err := writeMatrixReport(report, opts); err != nil {
		return nil, err
	}
	if opts.Gate && report.Gate != nil && !report.Gate.Passed {
		return report, fmt.Errorf("eval: the gate failed: %s", strings.Join(report.Gate.Problems, "; "))
	}
	return report, nil
}

// SuiteRef is one discovered suite.
type SuiteRef struct {
	Name string
	Dir  string
}

// DiscoverSuites finds every suite under the roots.
//
// Two layouts are accepted: a packs directory (`<root>/<pack>/evals`) and a
// plain suite directory (`<root>/evals`). The name is the pack's directory
// name, so a report reads "coding", "ops", not "evals".
func DiscoverSuites(roots []string) ([]SuiteRef, error) {
	seen := map[string]bool{}
	var suites []SuiteRef
	add := func(name, dir string) {
		abs, err := filepath.Abs(dir)
		if err != nil {
			abs = dir
		}
		if seen[abs] {
			return
		}
		seen[abs] = true
		suites = append(suites, SuiteRef{Name: name, Dir: abs})
	}
	for _, root := range roots {
		info, err := os.Stat(root)
		if err != nil {
			return nil, fmt.Errorf("eval: %w", err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("eval: %s is not a directory", root)
		}
		// One suite: it has a task.json, or its children are task
		// directories and nothing looks like a pack layout.
		if hasDirectTask(root) {
			add(filepath.Base(root), root)
			continue
		}
		if !anyChildHasPackEvals(root) && hasSuiteChildren(root) {
			add(filepath.Base(root), root)
			continue
		}
		// A container: <pack>/evals for each child.
		entries, err := os.ReadDir(root)
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			if evals := filepath.Join(root, entry.Name(), "evals"); hasTasks(evals) {
				add(entry.Name(), evals)
			}
		}
		// <root>/evals itself.
		if evals := filepath.Join(root, "evals"); hasTasks(evals) {
			add(filepath.Base(root)+"-evals", evals)
		}
	}
	sort.Slice(suites, func(i, j int) bool { return suites[i].Name < suites[j].Name })
	return suites, nil
}

// hasDirectTask reports whether a directory holds task.json itself.
func hasDirectTask(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(dir, "task.json"))
	return err == nil && !info.IsDir()
}

// hasSuiteChildren reports whether a directory's children are task
// directories, the "suite/" layout.
func hasSuiteChildren(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.IsDir() && hasDirectTask(filepath.Join(dir, entry.Name())) {
			return true
		}
	}
	return false
}

// anyChildHasPackEvals reports whether a child has an evals directory with
// tasks, the packs layout.
func anyChildHasPackEvals(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.IsDir() && hasTasks(filepath.Join(dir, entry.Name(), "evals")) {
			return true
		}
	}
	return false
}

// hasTasks reports whether a directory is a suite: it holds a task.json
// itself, or a direct child does.
//
// The check is deliberately one level deep. Discover walks recursively, so
// "contains a task somewhere" would make a packs directory look like one giant
// suite instead of five pack suites.
func hasTasks(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	if info, err := os.Stat(filepath.Join(dir, "task.json")); err == nil && !info.IsDir() {
		return true
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		if info, err := os.Stat(filepath.Join(dir, entry.Name(), "task.json")); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

// countHeldOut counts the held-out tasks in a suite result.
func countHeldOut(tasks []TaskSummary) int {
	count := 0
	for _, task := range tasks {
		if task.HeldOut {
			count++
		}
	}
	return count
}

// summariseMatrix aggregates the suites, splitting held-out results.
//
// The public pass rate is what the gate compares; the held-out rate is
// reported beside it so a change that only helps the tasks it was tuned on is
// visible.
func summariseMatrix(entries []MatrixEntry, reports []*Report) MatrixSummary {
	summary := MatrixSummary{Suites: len(entries)}
	publicRuns, publicPassed := 0, 0
	heldRuns, heldPassed := 0, 0
	for index, entry := range entries {
		if entry.Error != "" {
			summary.Failed++
			continue
		}
		summary.CostUSD += entry.CostUSD
		if index >= len(reports) || reports[index] == nil {
			continue
		}
		for _, task := range reports[index].Tasks {
			if task.HeldOut {
				heldRuns += task.Runs
				heldPassed += task.Passed
				continue
			}
			publicRuns += task.Runs
			publicPassed += task.Passed
		}
	}
	summary.Tasks = publicRuns
	summary.Passed = publicPassed
	if publicRuns > 0 {
		summary.PassRate = float64(publicPassed) / float64(publicRuns)
	}
	summary.HeldOutTasks = heldRuns
	if heldRuns > 0 {
		summary.HeldOutPassRate = float64(heldPassed) / float64(heldRuns)
	}
	return summary
}

// CompareMatrix is the regression gate.
//
// It compares the public pass rate and the cost per run: the held-out rate is
// reported but not gated, because a gate on a small held-out set is noise, and
// gating it invites tuning to it.
func CompareMatrix(baseline, current *MatrixReport, tolerance GateTolerance) GateResult {
	if tolerance == (GateTolerance{}) {
		tolerance = DefaultTolerance
	}
	result := GateResult{
		Passed:          true,
		BaselineRate:    baseline.Summary.PassRate,
		CurrentRate:     current.Summary.PassRate,
		BaselineCost:    baseline.Summary.CostUSD,
		CurrentCost:     current.Summary.CostUSD,
		MaxRateDrop:     tolerance.MaxPassRateDrop,
		MaxCostIncrease: tolerance.MaxCostIncrease,
	}
	if drop := baseline.Summary.PassRate - current.Summary.PassRate; drop > tolerance.MaxPassRateDrop {
		result.Passed = false
		result.Problems = append(result.Problems, fmt.Sprintf(
			"pass rate dropped %.3f (%.3f → %.3f), more than the allowed %.3f",
			drop, baseline.Summary.PassRate, current.Summary.PassRate, tolerance.MaxPassRateDrop))
	}
	if baseline.Summary.CostUSD > 0 && current.Summary.CostUSD > 0 {
		increase := (current.Summary.CostUSD - baseline.Summary.CostUSD) / baseline.Summary.CostUSD
		if increase > tolerance.MaxCostIncrease {
			result.Passed = false
			result.Problems = append(result.Problems, fmt.Sprintf(
				"cost grew %.1f%% (%.4f → %.4f), more than the allowed %.0f%%",
				increase*100, baseline.Summary.CostUSD, current.Summary.CostUSD, tolerance.MaxCostIncrease*100))
		}
	}
	for _, entry := range current.Entries {
		if entry.Error != "" {
			result.Passed = false
			result.Problems = append(result.Problems, fmt.Sprintf("suite %s failed to run: %s", entry.Name, entry.Error))
		}
	}
	return result
}

// LoadMatrixReport reads an aggregate report.
func LoadMatrixReport(path string) (*MatrixReport, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var report MatrixReport
	if err := json.Unmarshal(data, &report); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &report, nil
}

// writeMatrixReport writes the JSON and Markdown forms.
func writeMatrixReport(report *MatrixReport, opts MatrixOptions) error {
	if strings.TrimSpace(opts.ReportPath) != "" {
		if err := writeJSONFile(opts.ReportPath, report); err != nil {
			return err
		}
	}
	if strings.TrimSpace(opts.MarkdownPath) != "" {
		if err := os.WriteFile(opts.MarkdownPath, []byte(matrixMarkdown(report)), 0o644); err != nil {
			return fmt.Errorf("eval: %w", err)
		}
	}
	return nil
}

// writeJSONFile writes an indented JSON file atomically.
func writeJSONFile(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("eval: %w", err)
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".report-*")
	if err != nil {
		return fmt.Errorf("eval: %w", err)
	}
	name := temp.Name()
	defer os.Remove(name)
	if _, err := temp.Write(append(data, '\n')); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// matrixMarkdown renders the aggregate as a table.
func matrixMarkdown(report *MatrixReport) string {
	var b strings.Builder
	b.WriteString("# Eval matrix\n\n")
	fmt.Fprintf(&b, "Generated: %s\n\n", report.GeneratedAt)
	b.WriteString("| suite | tasks | pass rate | held-out | cost USD |\n|---|---|---|---|---|\n")
	for _, entry := range report.Entries {
		if entry.Error != "" {
			fmt.Fprintf(&b, "| %s | - | **failed to run** | - | - |\n", entry.Name)
			continue
		}
		fmt.Fprintf(&b, "| %s | %d | %.1f%% | %d | %.4f |\n",
			entry.Name, entry.Tasks, entry.PassRate*100, entry.HeldOut, entry.CostUSD)
	}
	fmt.Fprintf(&b, "| **all** | %d | %.1f%% | %d | %.4f |\n\n",
		report.Summary.Tasks, report.Summary.PassRate*100, report.Summary.HeldOutTasks, report.Summary.CostUSD)
	if report.Gate != nil {
		status := "passed"
		if !report.Gate.Passed {
			status = "FAILED"
		}
		fmt.Fprintf(&b, "Gate: **%s** (baseline pass rate %.3f, cost %.4f)\n\n",
			status, report.Gate.BaselineRate, report.Gate.BaselineCost)
		for _, problem := range report.Gate.Problems {
			fmt.Fprintf(&b, "- %s\n", problem)
		}
	}
	return b.String()
}

// matrixTraceRoot returns where a matrix keeps its suites' traces and the
// directory their recorded paths are relative to. Both are empty when no
// trace is kept.
func matrixTraceRoot(opts MatrixOptions) (root, base string) {
	mode, err := ParseTraceMode(string(opts.SuiteOptions.TraceMode))
	if err != nil || mode == TraceNone {
		// An invalid mode is reported by the first suite's RunSuite.
		return "", ""
	}
	root, base = opts.SuiteOptions.TraceDir, opts.SuiteOptions.TraceBase
	if report := strings.TrimSpace(opts.ReportPath); report != "" {
		if base == "" {
			base = filepath.Dir(report)
		}
		if root == "" {
			root = filepath.Join(filepath.Dir(report), "traces")
		}
	}
	return root, base
}

// uniqueTraceSegment turns a suite name into one directory name, unique
// among the ones already used.
func uniqueTraceSegment(name string, used map[string]bool) string {
	segment := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			return r
		}
		return '-'
	}, name)
	segment = strings.Trim(segment, ".-")
	if segment == "" {
		segment = "suite"
	}
	candidate := segment
	for n := 2; used[candidate]; n++ {
		candidate = fmt.Sprintf("%s-%d", segment, n)
	}
	used[candidate] = true
	return candidate
}
