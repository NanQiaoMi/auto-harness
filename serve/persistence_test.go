package serve

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// runView is the part of a run summary these tests assert on.
type runView struct {
	ID        string `json:"id"`
	SessionID string `json:"session_id"`
	Kind      string `json:"kind"`
	Prompt    string `json:"prompt"`
	Status    string `json:"status"`
	History   bool   `json:"history"`
	Finished  bool   `json:"finished"`
	Records   int    `json:"records"`
	CreatedAt string `json:"created_at"`
	EndedAt   string `json:"ended_at"`
	Result    Result `json:"result"`
}

// journalServer starts a server over the fake backend with a journal in dir.
// Tests that restart close the server and the HTTP server themselves first.
func journalServer(t *testing.T, dir string) (*Server, *httptest.Server) {
	t.Helper()
	server := New(Options{Backend: &fakeBackend{}, RunsDir: dir})
	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(func() {
		httpServer.Close()
		server.Close()
	})
	return server, httpServer
}

// journalPath is the journal file inside a run directory.
func journalPath(dir string) string { return filepath.Join(dir, RunLogFile) }

// readJournalFile reads the raw journal.
func readJournalFile(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(journalPath(dir))
	if err != nil {
		t.Fatalf("read journal: %v", err)
	}
	return string(data)
}

// nonEmptyLines splits journal content into its lines.
func nonEmptyLines(content string) []string {
	lines := make([]string, 0, 8)
	for _, line := range strings.Split(content, "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// writeJournalFile writes raw journal content, creating dir.
func writeJournalFile(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(journalPath(dir), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// journalLine encodes one entry the way the server does.
func journalLine(t *testing.T, entry runEntry) string {
	t.Helper()
	if entry.Version == 0 {
		entry.Version = runLogVersion
	}
	data, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// listRuns reads GET /v1/runs.
func listRuns(t *testing.T, client *http.Client, base string) []runView {
	t.Helper()
	response, err := client.Get(base + "/v1/runs")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(response.Body)
		t.Fatalf("list runs = %d: %s", response.StatusCode, body)
	}
	var body struct {
		Runs []runView `json:"runs"`
	}
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatalf("decode runs: %v", err)
	}
	return body.Runs
}

// getRun reads one run and its HTTP status.
func getRun(t *testing.T, client *http.Client, base, id string) (runView, int) {
	t.Helper()
	response, err := client.Get(base + "/v1/runs/" + id)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return runView{}, response.StatusCode
	}
	var view runView
	if err := json.NewDecoder(response.Body).Decode(&view); err != nil {
		t.Fatalf("decode run: %v", err)
	}
	return view, response.StatusCode
}

// TestPersistRunsSurviveRestart is the acceptance case: two runs, a restart,
// and both runs still listed with the status they ended with.
func TestPersistRunsSurviveRestart(t *testing.T) {
	dir := t.TempDir()
	server, httpServer := journalServer(t, dir)
	client := httpServer.Client()

	first := startRun(t, client, httpServer.URL, "first task")
	second := startRun(t, client, httpServer.URL, "second task")
	// Reading each stream to its end frame guarantees the run ended and its
	// terminal line was written before the server goes away.
	readEvents(t, client, httpServer.URL+"/v1/runs/"+first+"/events")
	readEvents(t, client, httpServer.URL+"/v1/runs/"+second+"/events")
	httpServer.Close()
	server.Close()

	if lines := nonEmptyLines(readJournalFile(t, dir)); len(lines) != 4 {
		t.Fatalf("journal should hold a start and an end line per run, got %d:\n%s", len(lines), lines)
	}

	_, restarted := journalServer(t, dir)
	again := restarted.Client()
	runs := listRuns(t, again, restarted.URL)
	if len(runs) != 2 {
		t.Fatalf("after the restart the list has %d runs, want 2: %+v", len(runs), runs)
	}
	if runs[0].ID != first || runs[1].ID != second {
		t.Fatalf("the list lost creation order: %q, %q", runs[0].ID, runs[1].ID)
	}
	for index, want := range []struct {
		id      string
		prompt  string
		session string
	}{{first, "first task", "session-" + first}, {second, "second task", "session-" + second}} {
		run := runs[index]
		if run.ID != want.id || run.Prompt != want.prompt {
			t.Fatalf("run %d = %+v, want id %q prompt %q", index, run, want.id, want.prompt)
		}
		if run.SessionID != want.session {
			t.Fatalf("run %s session = %q, want %q", run.ID, run.SessionID, want.session)
		}
		if !run.History || !run.Finished {
			t.Fatalf("run %s should be a finished history entry: %+v", run.ID, run)
		}
		if run.Status != StatusFinished {
			t.Fatalf("run %s status = %q, want %q", run.ID, run.Status, StatusFinished)
		}
		if run.Records != 4 {
			t.Fatalf("run %s records = %d, want 4", run.ID, run.Records)
		}
		if run.CreatedAt == "" || run.EndedAt == "" {
			t.Fatalf("run %s lacks timestamps: %+v", run.ID, run)
		}
		if run.Result.StopReason != "completed" {
			t.Fatalf("run %s stop reason = %q", run.ID, run.Result.StopReason)
		}
		view, status := getRun(t, again, restarted.URL, run.ID)
		if status != http.StatusOK || view.Status != StatusFinished {
			t.Fatalf("GET run %s = %d %+v", run.ID, status, view)
		}
	}
}

// TestRestartMarksRunningInterrupted covers a process that died without
// writing its ending: the run did not finish, and the next server says so.
func TestRestartMarksRunningInterrupted(t *testing.T) {
	dir := t.TempDir()
	started := time.Now().UTC().Add(-time.Minute)
	writeJournalFile(t, dir, journalLine(t, runEntry{
		RunID:     "dead-run",
		SessionID: "session-dead",
		Kind:      "run",
		Prompt:    "a job nobody finished",
		Status:    StatusRunning,
		StartedAt: started,
		Records:   3,
	})+"\n")

	server, httpServer := journalServer(t, dir)
	client := httpServer.Client()
	view, status := getRun(t, client, httpServer.URL, "dead-run")
	if status != http.StatusOK {
		t.Fatalf("GET dead-run = %d", status)
	}
	if view.Status != StatusInterrupted {
		t.Fatalf("status = %q, want %q", view.Status, StatusInterrupted)
	}
	if !view.History || !view.Finished {
		t.Fatalf("an interrupted run should be a finished history entry: %+v", view)
	}
	if view.Result.StopReason != StatusInterrupted || view.Result.Error != "" {
		t.Fatalf("result = %+v, want stop_reason %q and no error", view.Result, StatusInterrupted)
	}
	if view.Records != 3 || view.Prompt != "a job nobody finished" {
		t.Fatalf("metadata was not preserved: %+v", view)
	}
	if view.EndedAt == "" {
		t.Fatalf("an interrupted run should carry an end time: %+v", view)
	}

	// The judgement is durable and appended, not rewritten in place: the
	// original running line is still there, followed by its repair.
	lines := nonEmptyLines(readJournalFile(t, dir))
	if len(lines) != 2 {
		t.Fatalf("journal should hold the old line plus one repair, got %d:\n%s", len(lines), lines)
	}
	var repair runEntry
	if err := json.Unmarshal([]byte(lines[1]), &repair); err != nil {
		t.Fatalf("repair line: %v", err)
	}
	if repair.RunID != "dead-run" || repair.Status != StatusInterrupted {
		t.Fatalf("repair line = %+v", repair)
	}

	httpServer.Close()
	server.Close()
	_, again := journalServer(t, dir)
	view, status = getRun(t, again.Client(), again.URL, "dead-run")
	if status != http.StatusOK || view.Status != StatusInterrupted {
		t.Fatalf("after a second restart = %d %+v", status, view)
	}
}

// TestPersistSkipsCorruptLines simulates kill -9: a torn line and a line of
// junk must cost only themselves.
func TestPersistSkipsCorruptLines(t *testing.T) {
	dir := t.TempDir()
	ended := time.Now().UTC().Add(-time.Minute)
	kept := func(id string) string {
		return journalLine(t, runEntry{
			RunID:      id,
			SessionID:  "session-" + id,
			Status:     StatusFinished,
			StartedAt:  ended.Add(-time.Second),
			EndedAt:    &ended,
			StopReason: "completed",
			Records:    7,
		})
	}
	content := kept("kept-one") + "\n" +
		`{"v":1,"run_id":"torn","status":"runni` + "\n" +
		`this line is not JSON at all` + "\n" +
		kept("kept-two") + "\n" +
		`{"v":1,"run_id":"torn-tail","status":"runn` // no trailing newline
	writeJournalFile(t, dir, content)

	server, httpServer := journalServer(t, dir)
	client := httpServer.Client()
	runs := listRuns(t, client, httpServer.URL)
	if len(runs) != 2 {
		t.Fatalf("the two intact runs should survive, got %d: %+v", len(runs), runs)
	}
	if runs[0].ID != "kept-one" || runs[1].ID != "kept-two" {
		t.Fatalf("runs = %q, %q", runs[0].ID, runs[1].ID)
	}
	for _, run := range runs {
		if run.Status != StatusFinished || run.Records != 7 {
			t.Fatalf("run %s = %+v", run.ID, run)
		}
	}
	if skipped := server.runs.skippedLines(); skipped != 3 {
		t.Fatalf("skipped = %d, want 3 (torn, junk, torn tail)", skipped)
	}
	response, err := client.Get(httpServer.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if !strings.Contains(string(body), "harness_run_log_skipped_total 3") {
		t.Fatalf("metrics do not report the skipped lines:\n%s", body)
	}

	// A torn final line without its newline must not glue itself to the next
	// append: starting a run now must still be readable after another restart.
	id := startRun(t, client, httpServer.URL, "after the damage")
	readEvents(t, client, httpServer.URL+"/v1/runs/"+id+"/events")
	httpServer.Close()
	server.Close()

	_, restarted := journalServer(t, dir)
	runs = listRuns(t, restarted.Client(), restarted.URL)
	if len(runs) != 3 {
		t.Fatalf("after appending to a torn journal there are %d runs, want 3: %+v", len(runs), runs)
	}
	if runs[2].ID != id || runs[2].Status != StatusFinished {
		t.Fatalf("the appended run = %+v", runs[2])
	}
}

// TestHistoryRunsAreReadOnly pins the documented 410: metadata survives a
// restart, the ability to drive the run does not.
func TestHistoryRunsAreReadOnly(t *testing.T) {
	dir := t.TempDir()
	ended := time.Now().UTC().Add(-2 * time.Minute)
	writeJournalFile(t, dir, journalLine(t, runEntry{
		RunID:      "old-run",
		SessionID:  "session-old",
		Status:     StatusFinished,
		StartedAt:  ended.Add(-time.Minute),
		EndedAt:    &ended,
		StopReason: "completed",
		Records:    9,
	})+"\n")

	_, httpServer := journalServer(t, dir)
	client := httpServer.Client()

	response := postJSON(t, client, httpServer.URL+"/v1/runs/old-run/abort", map[string]any{})
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusGone {
		t.Fatalf("abort on a history run = %d, want 410: %s", response.StatusCode, body)
	}
	if !strings.Contains(string(body), "read-only") {
		t.Fatalf("abort error body = %s", body)
	}

	response = postJSON(t, client, httpServer.URL+"/v1/runs/old-run/prompt", map[string]any{"prompt": "more"})
	body, _ = io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusGone {
		t.Fatalf("prompt on a history run = %d, want 410: %s", response.StatusCode, body)
	}

	response, err := client.Get(httpServer.URL + "/v1/runs/old-run/events")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusGone {
		t.Fatalf("events on a history run = %d, want 410", response.StatusCode)
	}

	// Reading the run itself still works.
	view, status := getRun(t, client, httpServer.URL, "old-run")
	if status != http.StatusOK || view.Status != StatusFinished || view.Records != 9 {
		t.Fatalf("GET old-run = %d %+v", status, view)
	}

	// A live run on the same server is untouched by the guard.
	live := startRun(t, client, httpServer.URL, "hold this run")
	response = postJSON(t, client, httpServer.URL+"/v1/runs/"+live+"/abort", map[string]any{})
	response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("abort on a live run = %d, want 202", response.StatusCode)
	}

	// The code is the documented one: OpenAPI says 410 on all three paths.
	documentResponse, err := client.Get(httpServer.URL + "/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Paths map[string]map[string]struct {
			Responses map[string]json.RawMessage `json:"responses"`
		} `json:"paths"`
	}
	if err := json.NewDecoder(documentResponse.Body).Decode(&document); err != nil {
		t.Fatalf("openapi: %v", err)
	}
	documentResponse.Body.Close()
	for _, path := range []string{"/v1/runs/{id}/abort", "/v1/runs/{id}/prompt", "/v1/runs/{id}/events"} {
		operation, ok := document.Paths[path]["post"]
		if !ok {
			operation = document.Paths[path]["get"]
		}
		if _, ok := operation.Responses["410"]; !ok {
			t.Fatalf("OpenAPI does not document 410 on %s", path)
		}
	}
}

// TestPersistKeepsMetadataOnly guards the boundary: the journal records what a
// run was, never the records it produced — those are already in the session.
func TestPersistKeepsMetadataOnly(t *testing.T) {
	dir := t.TempDir()
	_, httpServer := journalServer(t, dir)
	client := httpServer.Client()
	prompt := strings.Repeat("x", promptSummaryLimit*2+50)
	id := startRun(t, client, httpServer.URL, prompt)
	readEvents(t, client, httpServer.URL+"/v1/runs/"+id+"/events")

	content := readJournalFile(t, dir)
	for _, leaked := range []string{"agent_start", "message_update", "turn_start", `"type"`} {
		if strings.Contains(content, leaked) {
			t.Fatalf("the journal copied event records (%q):\n%s", leaked, content)
		}
	}
	lines := nonEmptyLines(content)
	if len(lines) != 2 {
		t.Fatalf("one start line and one end line, got %d:\n%s", len(lines), lines)
	}
	var start runEntry
	if err := json.Unmarshal([]byte(lines[0]), &start); err != nil {
		t.Fatalf("start line: %v", err)
	}
	if start.Status != StatusRunning || start.RunID != id {
		t.Fatalf("start line = %+v", start)
	}
	if got := utf8.RuneCountInString(start.Prompt); got != promptSummaryLimit+len("...") {
		t.Fatalf("prompt summary is %d runes, want %d", got, promptSummaryLimit+len("..."))
	}
	var end runEntry
	if err := json.Unmarshal([]byte(lines[1]), &end); err != nil {
		t.Fatalf("end line: %v", err)
	}
	if end.Status != StatusFinished || end.Records != 4 || end.EndedAt == nil {
		t.Fatalf("end line = %+v", end)
	}
}

// TestPersistDefaultDirectory pins the documented location: the journal sits
// beside the session store, not in a serve-specific directory of its own.
func TestPersistDefaultDirectory(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("no home directory: %v", err)
	}
	if got, want := DefaultRunsDir(), filepath.Join(home, ".harness", "runs"); got != want {
		t.Fatalf("DefaultRunsDir() = %q, want %q", got, want)
	}
	if RunLogFile != "runs.jsonl" {
		t.Fatalf("RunLogFile = %q", RunLogFile)
	}
}

// TestPersistOpenFailureKeepsTheServerUsable: a run directory that cannot be
// created is reported, not fatal.
func TestPersistOpenFailureKeepsTheServerUsable(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocked, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	server := New(Options{Backend: &fakeBackend{}, RunsDir: blocked})
	defer server.Close()
	if server.JournalError() == nil {
		t.Fatal("a file where the run directory should be must be reported")
	}
	httpServer := httptest.NewServer(server.Handler())
	defer httpServer.Close()
	client := httpServer.Client()
	id := startRun(t, client, httpServer.URL, "still works")
	if records := readEvents(t, client, httpServer.URL+"/v1/runs/"+id+"/events"); len(records) == 0 {
		t.Fatal("the run produced no records")
	}
}
