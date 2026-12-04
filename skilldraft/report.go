package skilldraft

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// DefaultDraftsDir is where a batch draft writes unless the caller says
// otherwise: inside the repository, where it can be reviewed as a diff.
const DefaultDraftsDir = "docs/skill-drafts"

// ReportOptions configures FromReport.
type ReportOptions struct {
	// ReportPath is the eval report: a single-suite report or a matrix
	// report, the two shapes `harness eval` writes.
	ReportPath string
	// OutDir is the drafts root. Each draft goes to
	// <OutDir>/<slug>/SKILL.md. Empty means DefaultDraftsDir.
	OutDir string
	// TraceDirs are the directories searched for a failed run's event
	// stream, in the order given, after any path the report records. The
	// report's own directory is searched too (traces/ and runs/), because a
	// report written before R6-9 carries no trace path: see the note on
	// FromReport.
	TraceDirs []string
	// HomeDir and RepoRoot override the install directories the guard
	// knows about. Empty means "read the system's home directory" and
	// "discover the repository from the working directory".
	HomeDir  string
	RepoRoot string
	// MaxSteps caps each draft's step list (default 12).
	MaxSteps int
	// Redactor scrubs the draft bodies. nil means the pattern redactor.
	Redactor *Redactor
	// Now is injectable for tests.
	Now func() time.Time
}

// ReportDraft is one written draft.
type ReportDraft struct {
	// Task is the row key: "<suite>/<task_id>", or the bare task id when the
	// report names no suite.
	Task string
	// Pack is the suite (pack) the task belongs to.
	Pack string
	// TaskID is the id inside the pack.
	TaskID string
	// RunID is the failed repetition the draft came from.
	RunID string
	// Trace is the event stream the draft was read from.
	Trace string
	// Path is the written SKILL.md.
	Path string
	// Name is the skill name, which is also the directory name.
	Name string
	// TargetTasks is the inferred target set, as it was written.
	TargetTasks []string
	// Redactions is how many credential-shaped values were scrubbed.
	Redactions int
}

// ReportSkip is a failed task that produced no draft, and why.
type ReportSkip struct {
	Task   string
	Reason string
}

// ReportResult is the batch outcome.
type ReportResult struct {
	// Report and OutDir echo the inputs.
	Report string
	OutDir string
	// Drafts are the written drafts, in report order.
	Drafts []ReportDraft
	// Skipped are the failed tasks that produced nothing. A task lands here
	// when the report has no run_id for it or its trace cannot be found or
	// read; the other tasks are still drafted.
	Skipped []ReportSkip
	// Notice explains an empty but successful run.
	Notice string
}

// FromReport drafts one SKILL.md per failed task in an eval report.
//
// # Where the traces come from
//
// The report is the index, not the evidence: it names the failed run ids, and
// `eval` deletes each run's temporary workspace (the session log lives under
// it and is named after the session, not the run). Since R6-9, eval keeps the
// failed runs' event streams beside the report and records each one's path
// (failed_traces on a task, trace_path on a run, relative to the report's
// directory); a recorded path that exists is read first. Otherwise — an older
// report, or a stream moved elsewhere — a trace is looked up by run id —
// <run_id>.jsonl, <run_id>/trace.jsonl, <run_id>/events.jsonl, or the first
// JSONL inside <run_id>/ — under the caller's trace directories, then under
// <report dir>/traces and <report dir>/runs. A failed task whose trace cannot
// be found is skipped with a reason naming the run ids and the directories
// searched; it is never drafted from guesswork.
//
// # What is written
//
// One draft per failed task, at <OutDir>/<slug>/SKILL.md, with the
// generated_from/target_tasks frontmatter of the design document
// (docs/design/self-improvement-loop.md §4.1). The body is scrubbed by the
// redactor before it reaches the disk.
//
// Nothing is installed, and the guard makes that structural: a target inside
// any skill directory is refused outright, so the only way a draft becomes a
// skill is a person moving it.
//
// A returned error describes the skipped tasks. The drafts that could be built
// are still written and returned with it, so a partial report is partial
// evidence rather than a failed run.
func FromReport(opts ReportOptions) (ReportResult, error) {
	if strings.TrimSpace(opts.ReportPath) == "" {
		return ReportResult{}, fmt.Errorf("skilldraft: an eval report is required")
	}
	if opts.OutDir == "" {
		opts.OutDir = DefaultDraftsDir
	}
	if opts.MaxSteps <= 0 {
		opts.MaxSteps = 12
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Redactor == nil {
		opts.Redactor = NewRedactor()
	}

	report, err := loadEvalReport(opts.ReportPath)
	if err != nil {
		return ReportResult{}, err
	}

	outDir := filepath.Clean(opts.OutDir)
	guard := TargetGuard{HomeDir: opts.HomeDir, RepoRoot: opts.RepoRoot}
	// The drafts root is checked once, before anything is written: a root
	// inside a skill directory is a configuration mistake, not a per-task
	// one, and the caller should hear about it once.
	if err := guard.CheckTarget(filepath.Join(outDir, "draft", "SKILL.md")); err != nil {
		return ReportResult{}, err
	}

	result := ReportResult{Report: opts.ReportPath, OutDir: outDir}
	failed := report.failedTasks()
	if len(failed) == 0 {
		result.Notice = "the report has no failed task: there is nothing to draft"
		return result, nil
	}

	// The target set is inferred per pack: the failed tasks of the same
	// suite are the tasks one procedure change could plausibly move. It is a
	// starting point that a person edits, not a claim about causation.
	targets := map[string][]string{}
	for _, task := range failed {
		targets[task.Suite] = append(targets[task.Suite], taskKey(task.Suite, task.TaskID))
	}
	for pack := range targets {
		sort.Strings(targets[pack])
	}

	roots := reportTraceRoots(opts)
	now := opts.Now().UTC()
	used := map[string]bool{}

	for _, task := range failed {
		key := taskKey(task.Suite, task.TaskID)
		runIDs := report.failedRunIDs(task)
		if len(runIDs) == 0 {
			result.Skipped = append(result.Skipped, ReportSkip{
				Task: key,
				Reason: "missing run_id: the report names no run for this failed task " +
					"(run_id/failed_run_ids are optional fields; regenerate the report with a harness that writes them)",
			})
			continue
		}
		recorded := report.recordedTraces(task, filepath.Dir(opts.ReportPath))
		draft, trace, runID, failure := draftFromRuns(task, runIDs, recorded, roots, opts)
		if failure != nil {
			result.Skipped = append(result.Skipped, ReportSkip{Task: key, Reason: failure.Error()})
			continue
		}

		dir, name, err := allocateDraftDir(outDir, draft.Name, runID, used)
		if err != nil {
			result.Skipped = append(result.Skipped, ReportSkip{Task: key, Reason: err.Error()})
			continue
		}
		draft.Name = name
		draft.GeneratedFrom = &GeneratedFrom{
			Pack:        task.Suite,
			Task:        task.TaskID,
			RunID:       runID,
			Report:      opts.ReportPath,
			GeneratedAt: now,
		}
		draft.TargetTasks = append([]string{}, targets[task.Suite]...)
		draft.Notes = append(draft.Notes,
			"this draft came from a failed eval run: the trace shows what the run did, which is evidence, not a recipe"+
				" — the failure is why the procedure needs writing",
			"the generated_from/target_tasks frontmatter is provenance for `harness eval compare`; the skill loader reads "+
				"flat frontmatter only, so flatten or drop those keys before copying this file into a skill directory")
		body, redactions := opts.Redactor.Scrub(draft.Markdown())
		path := filepath.Join(dir, "SKILL.md")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			result.Skipped = append(result.Skipped, ReportSkip{Task: key, Reason: fmt.Sprintf("write %s: %v", path, err)})
			continue
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			result.Skipped = append(result.Skipped, ReportSkip{Task: key, Reason: fmt.Sprintf("write %s: %v", path, err)})
			continue
		}
		result.Drafts = append(result.Drafts, ReportDraft{
			Task:        key,
			Pack:        task.Suite,
			TaskID:      task.TaskID,
			RunID:       runID,
			Trace:       trace,
			Path:        path,
			Name:        name,
			TargetTasks: draft.TargetTasks,
			Redactions:  redactions,
		})
	}

	if err := skippedError(result.Skipped); err != nil {
		return result, err
	}
	return result, nil
}

// RenderText is the batch summary a person reads.
func (r ReportResult) RenderText() string {
	var b strings.Builder
	fmt.Fprintf(&b, "skill draft --from-report %s\n", r.Report)
	for _, draft := range r.Drafts {
		line := fmt.Sprintf("  wrote  %s  (%s, run %s)", draft.Path, draft.Task, draft.RunID)
		if draft.Redactions > 0 {
			line += fmt.Sprintf(", %d credential(s) redacted", draft.Redactions)
		}
		b.WriteString(line + "\n")
	}
	for _, skip := range r.Skipped {
		fmt.Fprintf(&b, "  skip   %s: %s\n", skip.Task, skip.Reason)
	}
	if r.Notice != "" {
		fmt.Fprintf(&b, "  notice %s\n", r.Notice)
	}
	if len(r.Drafts) > 0 {
		fmt.Fprintf(&b, "  %d draft(s) under %s; nothing was installed — review them, then move one yourself\n",
			len(r.Drafts), r.OutDir)
	}
	return b.String()
}

// skippedError turns the skipped tasks into one error that names each of them.
func skippedError(skipped []ReportSkip) error {
	if len(skipped) == 0 {
		return nil
	}
	parts := make([]string, 0, len(skipped))
	for _, skip := range skipped {
		parts = append(parts, skip.Task+": "+skip.Reason)
	}
	return fmt.Errorf("skilldraft: %d failed task(s) produced no draft: %s",
		len(skipped), strings.Join(parts, "; "))
}

// reportFile is the subset of an eval report this package reads.
//
// The fields are the report's own JSON names; the two shapes (single-suite and
// matrix) differ only in whether tasks carry a suite name, so one struct reads
// both. The package does not import eval: a draft is text and a report is JSON,
// and keeping this reader small keeps the dependency graph of a leaf package
// small.
type reportFile struct {
	SuiteDir *string           `json:"suite_dir"`
	Entries  []json.RawMessage `json:"entries"`
	Tasks    *[]reportTask     `json:"tasks"`
	Runs     []reportRun       `json:"runs"`
}

type reportTask struct {
	TaskID       string   `json:"task_id"`
	TaskName     string   `json:"task_name"`
	Suite        string   `json:"suite"`
	Runs         int      `json:"runs"`
	Passed       int      `json:"passed"`
	Failed       int      `json:"failed"`
	FailedRunIDs []string `json:"failed_run_ids"`
	// FailedTraces maps a failed run id to the event stream eval kept for
	// it, relative to the report's directory (R6-9). Older reports lack it.
	FailedTraces map[string]string `json:"failed_traces"`
}

type reportRun struct {
	TaskID  string `json:"task_id"`
	Suite   string `json:"suite"`
	RunID   string `json:"run_id"`
	Repeat  int    `json:"repeat"`
	Success bool   `json:"success"`
	// TracePath is where eval kept the run's event stream, relative to the
	// report's directory (R6-9). Older reports lack it.
	TracePath string `json:"trace_path"`
}

// loadEvalReport reads a report and insists on per-task detail.
//
// Without tasks[] there is no failing task to name, and a draft whose subject
// is unknown is not a draft: the caller is told to produce a report that
// carries the detail instead of being handed a guess.
func loadEvalReport(path string) (*reportFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("skilldraft: %w", err)
	}
	var report reportFile
	if err := json.Unmarshal(data, &report); err != nil {
		return nil, fmt.Errorf("skilldraft: %s: %w", path, err)
	}
	if report.SuiteDir == nil && report.Entries == nil && report.Tasks == nil {
		return nil, fmt.Errorf("skilldraft: %s: not an eval report (no suite_dir, entries or tasks)", path)
	}
	if report.Tasks == nil || len(*report.Tasks) == 0 {
		return nil, fmt.Errorf(
			"skilldraft: %s: no tasks[] in the report: per-task detail is what names a failed task; "+
				"regenerate the report with a harness that writes it", path)
	}
	return &report, nil
}

// failedTasks returns the failed tasks in key order.
func (r *reportFile) failedTasks() []reportTask {
	var failed []reportTask
	for _, task := range *r.Tasks {
		if !taskFailed(task) {
			continue
		}
		failed = append(failed, task)
	}
	sort.Slice(failed, func(i, j int) bool {
		return taskKey(failed[i].Suite, failed[i].TaskID) < taskKey(failed[j].Suite, failed[j].TaskID)
	})
	return failed
}

// taskFailed reports whether the task has a failing repetition.
func taskFailed(task reportTask) bool {
	if task.Failed > 0 {
		return true
	}
	return task.Runs > 0 && task.Passed < task.Runs
}

// failedRunIDs lists the runs to read for a task, in repeat order.
//
// failed_run_ids is the direct answer; a report that only carries runs[] is
// still traceable when those runs have ids, so the fallback is the runs list,
// not a skip. A task with neither has no provenance and must not be drafted.
func (r *reportFile) failedRunIDs(task reportTask) []string {
	seen := map[string]bool{}
	var ids []string
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		ids = append(ids, id)
	}
	for _, id := range task.FailedRunIDs {
		add(id)
	}
	var fromRuns []reportRun
	for _, run := range r.Runs {
		if run.Success || run.RunID == "" {
			continue
		}
		if !sameTask(run.TaskID, run.Suite, task) {
			continue
		}
		fromRuns = append(fromRuns, run)
	}
	sort.SliceStable(fromRuns, func(i, j int) bool { return fromRuns[i].Repeat < fromRuns[j].Repeat })
	for _, run := range fromRuns {
		add(run.RunID)
	}
	return ids
}

// recordedTraces maps a task's failed run ids to the trace paths the report
// records, resolved against the report's directory. A report written before
// R6-9 records none, and the run-id search is all there is.
func (r *reportFile) recordedTraces(task reportTask, reportDir string) map[string]string {
	recorded := map[string]string{}
	add := func(runID, path string) {
		runID, path = strings.TrimSpace(runID), strings.TrimSpace(path)
		if runID == "" || path == "" || recorded[runID] != "" {
			return
		}
		path = filepath.FromSlash(path)
		if !filepath.IsAbs(path) {
			path = filepath.Join(reportDir, path)
		}
		recorded[runID] = path
	}
	for runID, path := range task.FailedTraces {
		add(runID, path)
	}
	for _, run := range r.Runs {
		if run.Success || !sameTask(run.TaskID, run.Suite, task) {
			continue
		}
		add(run.RunID, run.TracePath)
	}
	return recorded
}

// sameTask matches a run to its task summary.
func sameTask(taskID, suite string, task reportTask) bool {
	if taskID != task.TaskID {
		return false
	}
	// A suite name only discriminates when both sides carry one.
	if suite != "" && task.Suite != "" && suite != task.Suite {
		return false
	}
	return true
}

// taskKey is the row key, the same "<suite>/<task>" shape `eval compare` uses.
func taskKey(suite, taskID string) string {
	if strings.TrimSpace(suite) == "" {
		return taskID
	}
	return suite + "/" + taskID
}

// reportTraceRoots is where a run's event stream is looked for.
func reportTraceRoots(opts ReportOptions) []string {
	var roots []string
	seen := map[string]bool{}
	add := func(dir string) {
		if strings.TrimSpace(dir) == "" {
			return
		}
		clean := filepath.Clean(dir)
		if seen[clean] {
			return
		}
		seen[clean] = true
		roots = append(roots, clean)
	}
	for _, dir := range opts.TraceDirs {
		add(dir)
	}
	reportDir := filepath.Dir(opts.ReportPath)
	add(filepath.Join(reportDir, "traces"))
	add(filepath.Join(reportDir, "runs"))
	return roots
}

// draftFromRuns builds the draft from the first failed run whose trace works.
//
// A task that failed three times has three traces, and the first one that has
// a usable procedure is the one worth reading: the draft's job is to describe
// the attempt, not to pick the best failure. Within one run, the candidates
// are tried in order too, because a run directory can hold more than one
// JSONL (a session log and a workflow event log, for instance) and only one of
// them is an agent trace.
func draftFromRuns(task reportTask, runIDs []string, recorded map[string]string, roots []string, opts ReportOptions) (Draft, string, string, error) {
	var problems []string
	found := false
	for _, runID := range runIDs {
		candidates := findTraces(roots, runID)
		// The path the report recorded is the run's own stream: try it
		// before anything the search turned up.
		if path := recorded[runID]; path != "" && isFile(path) {
			candidates = append([]string{path}, removePath(candidates, path)...)
		}
		if len(candidates) == 0 {
			problems = append(problems, fmt.Sprintf("%s: no event stream", runID))
			continue
		}
		found = true
		for _, path := range candidates {
			draft, err := draftFromFile(path, task, opts)
			if err != nil {
				problems = append(problems, fmt.Sprintf("%s: %v", runID, err))
				continue
			}
			return draft, path, runID, nil
		}
	}
	detail := strings.Join(problems, "; ")
	if !found {
		return Draft{}, "", "", fmt.Errorf(
			"missing trace: no event stream for run id(s) %s; looked in %s for <run_id>.jsonl or <run_id>/*.jsonl",
			strings.Join(runIDs, ", "), strings.Join(roots, ", "))
	}
	return Draft{}, "", "", fmt.Errorf("unusable trace: %s", detail)
}

// removePath drops path from paths, comparing cleaned forms.
func removePath(paths []string, path string) []string {
	clean := filepath.Clean(path)
	out := paths[:0:0]
	for _, candidate := range paths {
		if filepath.Clean(candidate) != clean {
			out = append(out, candidate)
		}
	}
	return out
}

// draftFromFile reads one candidate and turns it into a draft.
func draftFromFile(path string, task reportTask, opts ReportOptions) (Draft, error) {
	file, err := os.Open(path)
	if err != nil {
		return Draft{}, err
	}
	defer file.Close()
	return FromTrace(file, Options{
		Title:    taskTitle(task),
		MaxSteps: opts.MaxSteps,
		Now:      opts.Now,
	})
}

// findTraces lists one run's candidate event streams under every root.
func findTraces(roots []string, runID string) []string {
	var found []string
	seen := map[string]bool{}
	for _, root := range roots {
		for _, path := range traceCandidatesIn(root, runID) {
			if seen[path] {
				continue
			}
			seen[path] = true
			found = append(found, path)
		}
	}
	return found
}

// traceCandidatesIn applies the run-id layouts to one directory.
//
// The run id names the file or the directory; the file inside the directory
// is not fixed, because the harness's session log is named after the session
// and the workflow log after the workflow. A workflow event log comes last:
// it is a JSONL of step events, not of tool calls, so it is the least likely
// candidate to describe a procedure.
func traceCandidatesIn(root, runID string) []string {
	if strings.TrimSpace(root) == "" || strings.TrimSpace(runID) == "" {
		return nil
	}
	var candidates []string
	named := filepath.Join(root, runID+".jsonl")
	if isFile(named) {
		candidates = append(candidates, named)
	}
	trace := filepath.Join(root, runID, "trace.jsonl")
	if isFile(trace) {
		candidates = append(candidates, trace)
	}
	runDir := filepath.Join(root, runID)
	if entries, err := os.ReadDir(runDir); err == nil {
		var others []string
		var events string
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
				continue
			}
			if entry.Name() == "trace.jsonl" || entry.Name() == "events.jsonl" {
				if entry.Name() == "events.jsonl" {
					events = filepath.Join(runDir, entry.Name())
				}
				continue
			}
			others = append(others, filepath.Join(runDir, entry.Name()))
		}
		sort.Strings(others)
		candidates = append(candidates, others...)
		if events != "" {
			candidates = append(candidates, events)
		}
	}
	return candidates
}

// isFile reports whether path is a regular file.
func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// taskTitle is the draft heading: the task's human name, or its id.
func taskTitle(task reportTask) string {
	if name := strings.TrimSpace(task.TaskName); name != "" {
		return name
	}
	return task.TaskID
}

// allocateDraftDir picks the draft's directory.
//
// The slug is the skill name, so two tasks whose drafts share a slug cannot
// share a directory: the second becomes <slug>-2. Re-running the same report
// is the exception — a directory that already holds a draft from the same run
// is rewritten in place, so the report stays the source of truth instead of
// filling the tree with numbered copies.
func allocateDraftDir(outDir, slug, runID string, used map[string]bool) (string, string, error) {
	base := slug
	if base == "" {
		base = "drafted-skill"
	}
	for index := 1; index <= 99; index++ {
		name := base
		if index > 1 {
			name = fmt.Sprintf("%s-%d", base, index)
		}
		if used[name] {
			continue
		}
		dir := filepath.Join(outDir, name)
		info, err := os.Stat(dir)
		switch {
		case err == nil && info.IsDir():
			if runID != "" && existingRunID(filepath.Join(dir, "SKILL.md")) == runID {
				used[name] = true
				return dir, name, nil
			}
			continue
		case err == nil:
			// A file with the slug's name is in the way; the next suffix is
			// cheaper than failing the whole batch.
			continue
		case !os.IsNotExist(err):
			return "", "", fmt.Errorf("skilldraft: %s: %w", dir, err)
		}
		used[name] = true
		return dir, name, nil
	}
	return "", "", fmt.Errorf("skilldraft: too many drafts named %q under %s", base, outDir)
}

// existingRunID reads the run id of a draft already on disk.
//
// The read stops at the end of the frontmatter: a draft body can be long, and
// only the provenance block is interesting here.
func existingRunID(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.SplitN(string(data), "\n", 80)
	opened := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "---" {
			if opened {
				return ""
			}
			opened = true
			continue
		}
		if value, ok := strings.CutPrefix(trimmed, "run_id:"); ok {
			return strings.Trim(strings.TrimSpace(value), `"`)
		}
	}
	return ""
}
