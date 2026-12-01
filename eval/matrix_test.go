package eval

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeMatrixSuite creates a minimal suite directory with one task.
func writeMatrixSuite(t *testing.T, dir string, heldOut bool) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	held := ""
	if heldOut {
		held = `"held_out": true,`
	}
	task := `{"schema_version": 1, "id": "` + filepath.Base(dir) + `-task", "prompt": "x",
	  "checks": [{"type": "file_exists", "path": "x.txt"}], ` + held + `"tags": ["smoke"]}`
	if err := os.WriteFile(filepath.Join(dir, "task.json"), []byte(task), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoverSuites(t *testing.T) {
	// The packs layout: <root>/<pack>/evals/<task>/task.json.
	packsRoot := t.TempDir()
	writeMatrixSuite(t, filepath.Join(packsRoot, "coding", "evals"), false)
	writeMatrixSuite(t, filepath.Join(packsRoot, "ops", "evals"), true)
	suites, err := DiscoverSuites([]string{packsRoot})
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	names := make([]string, 0, len(suites))
	for _, suite := range suites {
		names = append(names, suite.Name)
	}
	if strings.Join(names, ",") != "coding,ops" {
		t.Fatalf("suites = %v", names)
	}

	// The suite layout: <root>/<task>/task.json is one suite.
	suiteRoot := t.TempDir()
	writeMatrixSuite(t, filepath.Join(suiteRoot, "one"), false)
	writeMatrixSuite(t, filepath.Join(suiteRoot, "two"), true)
	direct, err := DiscoverSuites([]string{suiteRoot})
	if err != nil || len(direct) != 1 {
		t.Fatalf("direct = %+v err = %v", direct, err)
	}
	if direct[0].Name != filepath.Base(suiteRoot) {
		t.Fatalf("name = %q", direct[0].Name)
	}

	// A directory holding task.json itself is one suite.
	single := t.TempDir()
	writeMatrixSuite(t, single, false)
	one, err := DiscoverSuites([]string{single})
	if err != nil || len(one) != 1 || one[0].Name != filepath.Base(single) {
		t.Fatalf("one = %+v err = %v", one, err)
	}

	if _, err := DiscoverSuites([]string{filepath.Join(packsRoot, "missing")}); err == nil {
		t.Fatal("a missing root must fail")
	}
}

// fakeReport builds one suite result with public and held-out tasks.
func fakeReport(name string, publicPassed, publicRuns, heldPassed, heldRuns int, cost float64) *Report {
	return &Report{
		SuiteDir: name,
		Summary:  Summary{Tasks: publicRuns + heldRuns, Passed: publicPassed + heldPassed, TotalCostUSD: cost},
		Tasks: []TaskSummary{
			{TaskID: "public", Runs: publicRuns, Passed: publicPassed, HeldOut: false},
			{TaskID: "held", Runs: heldRuns, Passed: heldPassed, HeldOut: true},
		},
	}
}

func TestRunMatrixAggregatesAndSplitsHeldOut(t *testing.T) {
	root := t.TempDir()
	writeMatrixSuite(t, filepath.Join(root, "coding", "evals"), false)
	writeMatrixSuite(t, filepath.Join(root, "ops", "evals"), true)

	var seen []string
	runner := func(ctx context.Context, opts Options) (*Report, error) {
		seen = append(seen, opts.Dir)
		if strings.Contains(opts.Dir, "coding") {
			return fakeReport("coding", 8, 10, 2, 2, 0.5), nil
		}
		return fakeReport("ops", 4, 5, 0, 1, 0.25), nil
	}
	reportPath := filepath.Join(t.TempDir(), "matrix.json")
	markdownPath := filepath.Join(t.TempDir(), "matrix.md")
	report, err := RunMatrix(context.Background(), MatrixOptions{
		Roots:        []string{root},
		Runner:       runner,
		ReportPath:   reportPath,
		MarkdownPath: markdownPath,
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(seen) != 2 {
		t.Fatalf("the runner saw %d suites", len(seen))
	}
	if len(report.Entries) != 2 {
		t.Fatalf("entries = %+v", report.Entries)
	}
	// Public: 8/10 + 4/5 = 12/15.
	if report.Summary.Tasks != 15 || report.Summary.Passed != 12 {
		t.Fatalf("summary = %+v", report.Summary)
	}
	if got := report.Summary.PassRate; got < 0.79 || got > 0.81 {
		t.Fatalf("pass rate = %v", got)
	}
	// Held-out: 2/2 + 0/1 = 2/3.
	if report.Summary.HeldOutTasks != 3 {
		t.Fatalf("held out runs = %d", report.Summary.HeldOutTasks)
	}
	if got := report.Summary.HeldOutPassRate; got < 0.66 || got > 0.67 {
		t.Fatalf("held-out rate = %v", got)
	}
	if report.Summary.CostUSD != 0.75 {
		t.Fatalf("cost = %v", report.Summary.CostUSD)
	}

	if _, err := os.Stat(reportPath); err != nil {
		t.Fatalf("report: %v", err)
	}
	markdown, err := os.ReadFile(markdownPath)
	if err != nil {
		t.Fatalf("markdown: %v", err)
	}
	for _, want := range []string{"| coding |", "| ops |", "**all**"} {
		if !strings.Contains(string(markdown), want) {
			t.Fatalf("markdown lacks %q:\n%s", want, markdown)
		}
	}

	loaded, err := LoadMatrixReport(reportPath)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if loaded.Summary.Passed != report.Summary.Passed {
		t.Fatalf("round trip = %+v", loaded.Summary)
	}
}

func TestRunMatrixRecordsSuiteFailures(t *testing.T) {
	root := t.TempDir()
	writeMatrixSuite(t, filepath.Join(root, "coding", "evals"), false)
	runner := func(ctx context.Context, opts Options) (*Report, error) {
		return nil, errors.New("harness crashed")
	}
	report, err := RunMatrix(context.Background(), MatrixOptions{Roots: []string{root}, Runner: runner})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if report.Summary.Failed != 1 || report.Entries[0].Error == "" {
		t.Fatalf("report = %+v", report)
	}
}

func TestCompareMatrixGate(t *testing.T) {
	baseline := &MatrixReport{Summary: MatrixSummary{PassRate: 0.80, CostUSD: 1.0}}
	tolerance := GateTolerance{MaxPassRateDrop: 0.05, MaxCostIncrease: 0.25}

	// Within tolerance: passes.
	ok := CompareMatrix(baseline, &MatrixReport{Summary: MatrixSummary{PassRate: 0.78, CostUSD: 1.1}}, tolerance)
	if !ok.Passed {
		t.Fatalf("a small drop should pass: %+v", ok)
	}

	// A pass-rate drop beyond tolerance fails.
	bad := CompareMatrix(baseline, &MatrixReport{Summary: MatrixSummary{PassRate: 0.70, CostUSD: 1.0}}, tolerance)
	if bad.Passed || !strings.Contains(strings.Join(bad.Problems, ";"), "pass rate dropped") {
		t.Fatalf("gate = %+v", bad)
	}

	// A cost increase beyond tolerance fails.
	costly := CompareMatrix(baseline, &MatrixReport{Summary: MatrixSummary{PassRate: 0.80, CostUSD: 1.5}}, tolerance)
	if costly.Passed || !strings.Contains(strings.Join(costly.Problems, ";"), "cost grew") {
		t.Fatalf("gate = %+v", costly)
	}

	// A suite that did not run fails the gate even if the rates look fine.
	broken := CompareMatrix(baseline, &MatrixReport{
		Summary: MatrixSummary{PassRate: 0.80, CostUSD: 1.0},
		Entries: []MatrixEntry{{Name: "ops", Error: "crashed"}},
	}, tolerance)
	if broken.Passed || !strings.Contains(strings.Join(broken.Problems, ";"), "failed to run") {
		t.Fatalf("gate = %+v", broken)
	}
}

func TestRunMatrixGateFailsTheRun(t *testing.T) {
	root := t.TempDir()
	writeMatrixSuite(t, filepath.Join(root, "coding", "evals"), false)
	baselinePath := filepath.Join(t.TempDir(), "baseline.json")
	baseline := &MatrixReport{SchemaVersion: SchemaVersion, Summary: MatrixSummary{PassRate: 1.0, CostUSD: 1.0}}
	if err := writeJSONFile(baselinePath, baseline); err != nil {
		t.Fatal(err)
	}
	runner := func(ctx context.Context, opts Options) (*Report, error) {
		return fakeReport("coding", 0, 1, 0, 0, 1.0), nil
	}
	_, err := RunMatrix(context.Background(), MatrixOptions{
		Roots:     []string{root},
		Runner:    runner,
		Baseline:  baselinePath,
		Gate:      true,
		Tolerance: GateTolerance{MaxPassRateDrop: 0.05, MaxCostIncrease: 0.25},
	})
	if err == nil || !strings.Contains(err.Error(), "gate failed") {
		t.Fatalf("err = %v", err)
	}
}

func TestRunMatrixRejectsEmptyInput(t *testing.T) {
	if _, err := RunMatrix(context.Background(), MatrixOptions{}); err == nil {
		t.Fatal("no roots must fail")
	}
	if _, err := RunMatrix(context.Background(), MatrixOptions{Roots: []string{t.TempDir()}}); err == nil {
		t.Fatal("no suites must fail")
	}
}
