package serve

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// transcriptBackend keeps a transcript per session the way the real backend
// gets one from the session store: a run appended to an existing session is
// handed everything the session already holds. It publishes that history as
// the run's first record, so a test can assert what the model would have seen
// instead of trusting the handler's bookkeeping.
type transcriptBackend struct {
	mu       sync.Mutex
	sessions map[string][]string
	runs     []*fakeRun
	next     int
}

func newTranscriptBackend() *transcriptBackend {
	return &transcriptBackend{sessions: map[string][]string{}}
}

// Start opens a new session for the run.
func (b *transcriptBackend) Start(ctx context.Context, req StartRequest, approvals Approver, runID string) (Run, error) {
	b.mu.Lock()
	b.next++
	sessionID := fmt.Sprintf("session-%d", b.next)
	b.sessions[sessionID] = nil
	b.mu.Unlock()
	return b.start(runID, sessionID, req), nil
}

// StartSession appends the run to a session that already exists.
func (b *transcriptBackend) StartSession(ctx context.Context, sessionID string, req StartRequest, approvals Approver, runID string) (Run, error) {
	b.mu.Lock()
	_, known := b.sessions[sessionID]
	b.mu.Unlock()
	if !known {
		return nil, fmt.Errorf("%w: %s", ErrSessionNotFound, sessionID)
	}
	return b.start(runID, sessionID, req), nil
}

func (b *transcriptBackend) start(runID, sessionID string, req StartRequest) Run {
	run := newFakeRun(runID, sessionID)
	b.mu.Lock()
	b.sessions[sessionID] = append(b.sessions[sessionID], req.Prompt)
	history := append([]string(nil), b.sessions[sessionID]...)
	b.runs = append(b.runs, run)
	b.mu.Unlock()

	go func() {
		record, err := json.Marshal(map[string]any{
			"type":     "context",
			"session":  sessionID,
			"messages": history,
		})
		if err != nil {
			record = []byte(`{"type":"context"}`)
		}
		run.emit(string(record))
		run.emit(`{"type":"agent_start"}`)
		if strings.Contains(req.Prompt, "hold") {
			<-run.release
		}
		run.finish("done", "completed")
	}()
	return run
}

// last returns the most recently started run.
func (b *transcriptBackend) last() *fakeRun {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.runs) == 0 {
		return nil
	}
	return b.runs[len(b.runs)-1]
}

// started is the number of runs the backend was asked to start.
func (b *transcriptBackend) started() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.runs)
}

// transcript returns the messages of one session.
func (b *transcriptBackend) transcript(sessionID string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.sessions[sessionID]...)
}

// newSessionServer builds a server over the transcript backend.
func newSessionServer(t *testing.T) (*Server, *transcriptBackend, *httptest.Server) {
	t.Helper()
	backend := newTranscriptBackend()
	server := New(Options{Backend: backend})
	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(func() {
		httpServer.Close()
		server.Close()
	})
	return server, backend, httpServer
}

// startThrough posts a start body to path and returns the run and session ids.
func startThrough(t *testing.T, client *http.Client, base, path, prompt string) (string, string) {
	t.Helper()
	response := postJSON(t, client, base+path, map[string]any{"prompt": prompt})
	defer response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		body, _ := io.ReadAll(response.Body)
		t.Fatalf("%s = %d: %s", path, response.StatusCode, body)
	}
	var body struct {
		ID        string `json:"id"`
		SessionID string `json:"session_id"`
	}
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.ID == "" || body.SessionID == "" {
		t.Fatalf("body = %+v", body)
	}
	return body.ID, body.SessionID
}

// postBody sends a body verbatim, for the malformed ones.
func postBody(t *testing.T, client *http.Client, url, body string) *http.Response {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	return response
}

// waitRunFinished polls a run until it reports finished.
func waitRunFinished(t *testing.T, client *http.Client, base, id string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		response, err := client.Get(base + "/v1/runs/" + id)
		if err != nil {
			t.Fatal(err)
		}
		var body struct {
			Finished bool `json:"finished"`
		}
		_ = json.NewDecoder(response.Body).Decode(&body)
		response.Body.Close()
		if body.Finished {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("run %s never finished", id)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestSessionResumeSeesPreviousTurns is the whole point of the endpoint: start
// a run, let it finish, continue the same session, and find the first prompt
// in the context the second run was given.
func TestSessionResumeSeesPreviousTurns(t *testing.T) {
	_, backend, httpServer := newSessionServer(t)
	client := httpServer.Client()

	firstID, sessionID := startThrough(t, client, httpServer.URL, "/v1/runs", "remember the blue door")
	waitRunFinished(t, client, httpServer.URL, firstID)

	secondID, resumed := startThrough(t, client, httpServer.URL,
		"/v1/sessions/"+sessionID+"/runs", "what colour was the door")
	if resumed != sessionID {
		t.Fatalf("resumed session = %q, want %q", resumed, sessionID)
	}
	if secondID == firstID {
		t.Fatalf("the resume reused run id %q", firstID)
	}

	records := readEvents(t, client, httpServer.URL+"/v1/runs/"+secondID+"/events")
	if len(records) == 0 {
		t.Fatal("the resumed run produced no records")
	}
	var contextRecord struct {
		Type     string   `json:"type"`
		Session  string   `json:"session"`
		Messages []string `json:"messages"`
	}
	if err := json.Unmarshal([]byte(records[0]), &contextRecord); err != nil {
		t.Fatalf("first record %q: %v", records[0], err)
	}
	if contextRecord.Type != "context" || contextRecord.Session != sessionID {
		t.Fatalf("record = %+v", contextRecord)
	}
	if len(contextRecord.Messages) != 2 ||
		contextRecord.Messages[0] != "remember the blue door" ||
		contextRecord.Messages[1] != "what colour was the door" {
		t.Fatalf("the resumed run did not see the conversation: %v", contextRecord.Messages)
	}
	if transcript := backend.transcript(sessionID); len(transcript) != 2 {
		t.Fatalf("transcript = %v", transcript)
	}

	// The result is readable through the same endpoints as any run.
	waitRunFinished(t, client, httpServer.URL, secondID)

	response, err := client.Get(httpServer.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	metrics, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if !strings.Contains(string(metrics), "harness_runs_resumed_total 1") {
		t.Fatalf("metrics lack the resume counter:\n%s", metrics)
	}
}

// TestSessionResumeListsOneRowPerSession checks the inventory the UI builds on:
// a resumed session appears once, with the run that wrote to it last.
func TestSessionResumeListsOneRowPerSession(t *testing.T) {
	_, _, httpServer := newSessionServer(t)
	client := httpServer.Client()

	firstID, sessionID := startThrough(t, client, httpServer.URL, "/v1/runs", "first")
	waitRunFinished(t, client, httpServer.URL, firstID)
	// The second run holds, so the session is live while the list is read.
	secondID, _ := startThrough(t, client, httpServer.URL, "/v1/sessions/"+sessionID+"/runs", "hold second")

	response, err := client.Get(httpServer.URL + "/v1/sessions")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var body struct {
		Sessions []struct {
			SessionID string `json:"session_id"`
			RunID     string `json:"run_id"`
			Busy      bool   `json:"busy"`
		} `json:"sessions"`
	}
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if len(body.Sessions) != 1 {
		t.Fatalf("sessions = %+v", body.Sessions)
	}
	row := body.Sessions[0]
	if row.SessionID != sessionID || row.RunID != secondID || !row.Busy {
		t.Fatalf("row = %+v", row)
	}
}

// TestSessionResumeConflictWhileRunning is the 409: one conversation, one
// writer. Finishing the run frees the session again.
func TestSessionResumeConflictWhileRunning(t *testing.T) {
	_, backend, httpServer := newSessionServer(t)
	client := httpServer.Client()

	firstID, sessionID := startThrough(t, client, httpServer.URL, "/v1/runs", "hold the door")

	response := postJSON(t, client, httpServer.URL+"/v1/sessions/"+sessionID+"/runs",
		map[string]any{"prompt": "second writer"})
	payload, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusConflict {
		t.Fatalf("busy session = %d: %s", response.StatusCode, payload)
	}
	if !strings.Contains(string(payload), "already running") {
		t.Fatalf("payload = %s", payload)
	}
	if started := backend.started(); started != 1 {
		t.Fatalf("a refused resume started a run: %d", started)
	}

	// Release the holder; once it reports finished the session is free.
	backend.last().open()
	waitRunFinished(t, client, httpServer.URL, firstID)

	_, resumed := startThrough(t, client, httpServer.URL, "/v1/sessions/"+sessionID+"/runs", "third")
	if resumed != sessionID {
		t.Fatalf("resumed session = %q", resumed)
	}
}

// TestSessionResumeConcurrentStartsOnlyOneWins launches two resumes at once:
// the claim is taken under the store's lock, so exactly one starts and the
// other gets 409 instead of two runs appending to one transcript.
func TestSessionResumeConcurrentStartsOnlyOneWins(t *testing.T) {
	_, backend, httpServer := newSessionServer(t)
	client := httpServer.Client()

	firstID, sessionID := startThrough(t, client, httpServer.URL, "/v1/runs", "seed")
	waitRunFinished(t, client, httpServer.URL, firstID)

	post := func() int {
		request, err := http.NewRequest(http.MethodPost,
			httpServer.URL+"/v1/sessions/"+sessionID+"/runs", strings.NewReader(`{"prompt":"hold race"}`))
		if err != nil {
			return -1
		}
		request.Header.Set("Content-Type", "application/json")
		response, err := client.Do(request)
		if err != nil {
			return -1
		}
		response.Body.Close()
		return response.StatusCode
	}

	statuses := make(chan int, 2)
	var wg sync.WaitGroup
	for index := 0; index < 2; index++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			statuses <- post()
		}()
	}
	wg.Wait()
	close(statuses)

	accepted, conflicts := 0, 0
	for status := range statuses {
		switch status {
		case http.StatusAccepted:
			accepted++
		case http.StatusConflict:
			conflicts++
		default:
			t.Fatalf("unexpected status %d", status)
		}
	}
	if accepted != 1 || conflicts != 1 {
		t.Fatalf("accepted = %d, conflicts = %d", accepted, conflicts)
	}
	// One seed run plus the winner; the loser started nothing.
	if started := backend.started(); started != 2 {
		t.Fatalf("runs started = %d, want 2", started)
	}
	backend.last().open()
}

// TestSessionResumeNotFound covers an unknown session and ids that try to
// escape the session directory.
func TestSessionResumeNotFound(t *testing.T) {
	_, backend, httpServer := newSessionServer(t)
	client := httpServer.Client()

	response := postJSON(t, client, httpServer.URL+"/v1/sessions/nope/runs", map[string]any{"prompt": "x"})
	response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown session = %d", response.StatusCode)
	}

	// The loader resolves an id against the session directory, so an escaped
	// separator must not reach it. (A bare "." never gets here: the mux
	// cleans the path first.)
	for _, id := range []string{"..%2F..%2Fetc%2Fpasswd", "a%2Fb"} {
		response = postJSON(t, client, httpServer.URL+"/v1/sessions/"+id+"/runs", map[string]any{"prompt": "x"})
		response.Body.Close()
		if response.StatusCode != http.StatusNotFound {
			t.Fatalf("session id %q = %d, want 404", id, response.StatusCode)
		}
	}
	if started := backend.started(); started != 0 {
		t.Fatalf("a rejected id started %d run(s)", started)
	}
}

// TestValidSessionID pins the rule the endpoint applies.
func TestValidSessionID(t *testing.T) {
	for _, id := range []string{
		"20261202-021500.123456789",
		"20261203-115742.123456789-9f2c0a1d4b6e8f30",
		"session-1",
		"a_b-c.d",
	} {
		if !validSessionID(id) {
			t.Fatalf("%q should be valid", id)
		}
	}
	for _, id := range []string{"", ".", "..", "../x", `a\b`, "a/b", "..%2Fetc"} {
		if validSessionID(id) {
			t.Fatalf("%q should be rejected", id)
		}
	}
}

// TestSessionResumeRejectsBadBody keeps the resume endpoint's validation the
// same as /v1/runs.
func TestSessionResumeRejectsBadBody(t *testing.T) {
	_, _, httpServer := newSessionServer(t)
	client := httpServer.Client()

	_, sessionID := startThrough(t, client, httpServer.URL, "/v1/runs", "seed")
	url := httpServer.URL + "/v1/sessions/" + sessionID + "/runs"

	response := postJSON(t, client, url, map[string]any{"prompt": "   "})
	response.Body.Close()
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty prompt = %d", response.StatusCode)
	}

	response = postJSON(t, client, url, map[string]any{"prompt": "x", "session_id": "other"})
	response.Body.Close()
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown field = %d", response.StatusCode)
	}

	response = postBody(t, client, url, `{"prompt":`)
	response.Body.Close()
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("broken json = %d", response.StatusCode)
	}
}

// TestSessionResumeRequiresCapableBackend keeps a backend that cannot resume
// from silently opening a new session in its place.
func TestSessionResumeRequiresCapableBackend(t *testing.T) {
	_, _, httpServer := newTestServer(t, Options{})
	client := httpServer.Client()

	response := postJSON(t, client, httpServer.URL+"/v1/sessions/any/runs", map[string]any{"prompt": "x"})
	response.Body.Close()
	if response.StatusCode != http.StatusNotImplemented {
		t.Fatalf("incapable backend = %d", response.StatusCode)
	}
}

// TestSessionResumeOpenAPI checks the document advertises the endpoint and the
// statuses a client has to handle.
func TestSessionResumeOpenAPI(t *testing.T) {
	_, _, httpServer := newSessionServer(t)
	response, err := httpServer.Client().Get(httpServer.URL + "/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var document struct {
		Paths map[string]struct {
			Post *struct {
				Responses map[string]json.RawMessage `json:"responses"`
			} `json:"post"`
		} `json:"paths"`
	}
	if err := json.NewDecoder(response.Body).Decode(&document); err != nil {
		t.Fatal(err)
	}
	path, ok := document.Paths["/v1/sessions/{id}/runs"]
	if !ok || path.Post == nil {
		t.Fatalf("openapi lacks POST /v1/sessions/{id}/runs")
	}
	for _, status := range []string{"202", "400", "404", "409", "501"} {
		if _, ok := path.Post.Responses[status]; !ok {
			t.Fatalf("openapi lacks response %s", status)
		}
	}
}
