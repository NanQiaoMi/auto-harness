package serve

import (
	"bufio"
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

// fakeRun is a scripted run.
type fakeRun struct {
	id      string
	session string
	records chan string
	done    chan struct{}
	result  Result

	release     chan struct{}
	releaseOnce sync.Once
	ctx         context.Context

	mu       sync.Mutex
	aborted  string
	prompts  []string
	finished bool
}

// open releases a held run.
func (f *fakeRun) open() {
	f.releaseOnce.Do(func() { close(f.release) })
}

func newFakeRun(id, session string) *fakeRun {
	return &fakeRun{id: id, session: session, records: make(chan string, 64),
		done: make(chan struct{}), release: make(chan struct{})}
}

func (f *fakeRun) ID() string        { return f.id }
func (f *fakeRun) SessionID() string { return f.session }
func (f *fakeRun) Records() <-chan string {
	return f.records
}
func (f *fakeRun) Done() <-chan struct{} { return f.done }
func (f *fakeRun) Result() Result {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.result
}
func (f *fakeRun) Abort(reason string) {
	f.mu.Lock()
	f.aborted = reason
	f.mu.Unlock()
	f.open()
}
func (f *fakeRun) Prompt(ctx context.Context, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.finished {
		return fmt.Errorf("run finished")
	}
	f.prompts = append(f.prompts, text)
	return nil
}
func (f *fakeRun) Close() error {
	f.open()
	return nil
}

// emit publishes one record.
func (f *fakeRun) emit(record string) { f.records <- record }

// finish ends the run with a result.
func (f *fakeRun) finish(text, stop string) {
	f.mu.Lock()
	f.finished = true
	f.result = Result{Finished: true, Text: text, StopReason: stop}
	f.mu.Unlock()
	close(f.records)
	close(f.done)
}

// fakeBackend starts fake runs. "approval" in the prompt makes the run ask a
// permission question first.
type fakeBackend struct {
	mu   sync.Mutex
	runs []*fakeRun
	// gate blocks Start until closed, for the abort test.
	gate chan struct{}
}

func (b *fakeBackend) Start(ctx context.Context, req StartRequest, approvals Approver, runID string) (Run, error) {
	run := newFakeRun(runID, "session-"+runID)
	run.ctx = ctx
	b.mu.Lock()
	b.runs = append(b.runs, run)
	b.mu.Unlock()
	if b.gate != nil {
		select {
		case <-b.gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	go func() {
		run.emit(`{"type":"agent_start"}`)
		if strings.Contains(req.Prompt, "hold") {
			<-run.release
		}
		if strings.Contains(req.Prompt, "approval") {
			allow, err := approvals.Ask(context.Background(), AskRequest{Tool: "bash", Reason: "needs a decision"})
			run.emit(fmt.Sprintf(`{"type":"approval_result","allow":%t,"error":%q}`, allow, fmt.Sprint(err)))
		}
		run.emit(`{"type":"turn_start"}`)
		run.emit(`{"type":"turn_end"}`)
		run.emit(`{"type":"message_update","delta":"done"}`)
		run.finish("done", "completed")
	}()
	return run, nil
}

func (b *fakeBackend) last() *fakeRun {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.runs) == 0 {
		return nil
	}
	return b.runs[len(b.runs)-1]
}

// newTestServer builds a server over a scripted backend.
func newTestServer(t *testing.T, opts Options) (*Server, *fakeBackend, *httptest.Server) {
	t.Helper()
	backend := &fakeBackend{}
	opts.Backend = backend
	server := New(opts)
	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(func() {
		httpServer.Close()
		server.Close()
	})
	return server, backend, httpServer
}

// postJSON sends a JSON request.
func postJSON(t *testing.T, client *http.Client, url string, body any) *http.Response {
	t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(http.MethodPost, url, strings.NewReader(string(encoded)))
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

// startRun starts one run and returns its id.
func startRun(t *testing.T, client *http.Client, base, prompt string) string {
	t.Helper()
	response := postJSON(t, client, base+"/v1/runs", map[string]any{"prompt": prompt})
	defer response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		body, _ := io.ReadAll(response.Body)
		t.Fatalf("start = %d: %s", response.StatusCode, body)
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
	return body.ID
}

// readEvents collects the SSE data lines of one run until the end frame.
func readEvents(t *testing.T, client *http.Client, url string) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(response.Body)
		t.Fatalf("events = %d: %s", response.StatusCode, body)
	}
	var records []string
	scanner := bufio.NewScanner(response.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data: ") {
			records = append(records, strings.TrimPrefix(line, "data: "))
		}
		if line == "event: end" {
			return records
		}
	}
	return records
}

func TestStartRunStreamAndResult(t *testing.T) {
	_, _, httpServer := newTestServer(t, Options{})
	client := httpServer.Client()
	id := startRun(t, client, httpServer.URL, "hello")

	records := readEvents(t, client, httpServer.URL+"/v1/runs/"+id+"/events")
	joined := strings.Join(records, "\n")
	if !strings.Contains(joined, "agent_start") || !strings.Contains(joined, `"delta":"done"`) {
		t.Fatalf("records = %v", records)
	}

	// The result is readable once the run finished.
	deadline := time.Now().Add(5 * time.Second)
	for {
		response, err := client.Get(httpServer.URL + "/v1/runs/" + id)
		if err != nil {
			t.Fatal(err)
		}
		var body struct {
			Finished bool   `json:"finished"`
			Result   Result `json:"result"`
			Records  int    `json:"records"`
		}
		_ = json.NewDecoder(response.Body).Decode(&body)
		response.Body.Close()
		if body.Finished {
			if body.Result.Text != "done" || body.Result.StopReason != "completed" {
				t.Fatalf("result = %+v", body.Result)
			}
			if body.Records < 4 {
				t.Fatalf("records = %d", body.Records)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the run never finished")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestReplayFromIndex(t *testing.T) {
	_, backend, httpServer := newTestServer(t, Options{})
	client := httpServer.Client()
	id := startRun(t, client, httpServer.URL, "hello")
	// Wait for the first run to finish so replay has a full buffer.
	readEvents(t, client, httpServer.URL+"/v1/runs/"+id+"/events")
	run := backend.last()
	if run == nil {
		t.Fatal("no run")
	}
	records := readEvents(t, client, httpServer.URL+"/v1/runs/"+id+"/events?from=2")
	if len(records) == 0 {
		t.Fatal("replay from an index should return the tail")
	}
	if strings.Contains(records[0], "agent_start") {
		t.Fatalf("from=2 should skip the first two records, got %v", records)
	}
}

func TestAuth(t *testing.T) {
	_, _, httpServer := newTestServer(t, Options{Token: "s3cret"})
	client := httpServer.Client()

	// The health check stays open: a probe should not need a credential.
	response, err := client.Get(httpServer.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("healthz = %d", response.StatusCode)
	}
	response.Body.Close()

	response, err = client.Get(httpServer.URL + "/v1/runs")
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated = %d", response.StatusCode)
	}
	response.Body.Close()

	request, _ := http.NewRequest(http.MethodGet, httpServer.URL+"/v1/runs", nil)
	request.Header.Set("Authorization", "Bearer s3cret")
	response, err = client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("authenticated = %d", response.StatusCode)
	}
	response.Body.Close()
}

func TestApprovalRoundtrip(t *testing.T) {
	_, _, httpServer := newTestServer(t, Options{ApprovalTimeout: 5 * time.Second})
	client := httpServer.Client()
	id := startRun(t, client, httpServer.URL, "needs approval")

	// Wait for the question.
	var approval struct {
		ID     string `json:"id"`
		RunID  string `json:"run_id"`
		Tool   string `json:"tool"`
		Reason string `json:"reason"`
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		response, err := client.Get(httpServer.URL + "/v1/approvals")
		if err != nil {
			t.Fatal(err)
		}
		var body struct {
			Approvals []struct {
				ID     string `json:"id"`
				RunID  string `json:"run_id"`
				Tool   string `json:"tool"`
				Reason string `json:"reason"`
			} `json:"approvals"`
		}
		_ = json.NewDecoder(response.Body).Decode(&body)
		response.Body.Close()
		if len(body.Approvals) == 1 {
			approval.ID = body.Approvals[0].ID
			approval.RunID = body.Approvals[0].RunID
			approval.Tool = body.Approvals[0].Tool
			approval.Reason = body.Approvals[0].Reason
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no approval was asked")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if approval.RunID != id || approval.Tool != "bash" || approval.Reason != "needs a decision" {
		t.Fatalf("approval = %+v", approval)
	}

	response := postJSON(t, client, httpServer.URL+"/v1/approvals/"+approval.ID, map[string]any{"allow": true})
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("decision = %d", response.StatusCode)
	}

	records := readEvents(t, client, httpServer.URL+"/v1/runs/"+id+"/events")
	if !strings.Contains(strings.Join(records, "\n"), `"allow":true`) {
		t.Fatalf("records = %v", records)
	}
}

func TestApprovalExpiresDenied(t *testing.T) {
	_, _, httpServer := newTestServer(t, Options{ApprovalTimeout: 150 * time.Millisecond})
	client := httpServer.Client()
	id := startRun(t, client, httpServer.URL, "needs approval")
	records := readEvents(t, client, httpServer.URL+"/v1/runs/"+id+"/events")
	joined := strings.Join(records, "\n")
	// Fail closed: an unanswered question is a denial, and the run says so.
	if !strings.Contains(joined, `"allow":false`) || !strings.Contains(joined, "denied") {
		t.Fatalf("records = %v", records)
	}
}

func TestAbortStopsTheRun(t *testing.T) {
	_, backend, httpServer := newTestServer(t, Options{})
	client := httpServer.Client()
	id := startRun(t, client, httpServer.URL, "long task")
	response := postJSON(t, client, httpServer.URL+"/v1/runs/"+id+"/abort", map[string]any{})
	response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("abort = %d", response.StatusCode)
	}
	run := backend.last()
	run.mu.Lock()
	aborted := run.aborted
	run.mu.Unlock()
	if aborted == "" {
		t.Fatal("the run was not aborted")
	}
}

func TestPromptQueuesIntoTheRun(t *testing.T) {
	_, backend, httpServer := newTestServer(t, Options{})
	client := httpServer.Client()
	id := startRun(t, client, httpServer.URL, "hold this run")
	response := postJSON(t, client, httpServer.URL+"/v1/runs/"+id+"/prompt", map[string]any{"prompt": "second"})
	response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("prompt = %d", response.StatusCode)
	}
	run := backend.last()
	run.mu.Lock()
	prompts := append([]string(nil), run.prompts...)
	run.mu.Unlock()
	if len(prompts) != 1 || prompts[0] != "second" {
		t.Fatalf("prompts = %v", prompts)
	}
}

func TestValidationErrors(t *testing.T) {
	server, _, httpServer := newTestServer(t, Options{})
	client := httpServer.Client()

	response := postJSON(t, client, httpServer.URL+"/v1/runs", map[string]any{"prompt": "  "})
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty prompt = %d", response.StatusCode)
	}
	response.Body.Close()

	response = postJSON(t, client, httpServer.URL+"/v1/runs", map[string]any{"prompt": "x", "unknown": true})
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown field = %d", response.StatusCode)
	}
	response.Body.Close()

	response, err := client.Get(httpServer.URL + "/v1/runs/nope")
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown run = %d", response.StatusCode)
	}
	response.Body.Close()

	response = postJSON(t, client, httpServer.URL+"/v1/approvals/nope", map[string]any{"allow": true})
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown approval = %d", response.StatusCode)
	}
	response.Body.Close()

	// The list endpoints work even with nothing to list.
	for _, path := range []string{"/v1/runs", "/v1/sessions", "/v1/approvals"} {
		response, err := client.Get(httpServer.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != http.StatusOK {
			t.Fatalf("%s = %d", path, response.StatusCode)
		}
		response.Body.Close()
	}
	_ = server
}

func TestMetricsAndOpenAPI(t *testing.T) {
	_, _, httpServer := newTestServer(t, Options{})
	client := httpServer.Client()
	startRun(t, client, httpServer.URL, "hello")

	response, err := client.Get(httpServer.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	text := string(body)
	for _, want := range []string{"harness_runs_started_total", "harness_events_sent_total", "harness_approvals_pending"} {
		if !strings.Contains(text, want) {
			t.Fatalf("metrics lack %q:\n%s", want, text)
		}
	}
	if !strings.Contains(text, "harness_runs_started_total 1") {
		t.Fatalf("started counter did not move:\n%s", text)
	}

	response, err = client.Get(httpServer.URL + "/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		OpenAPI string                     `json:"openapi"`
		Paths   map[string]json.RawMessage `json:"paths"`
	}
	if err := json.NewDecoder(response.Body).Decode(&document); err != nil {
		t.Fatalf("openapi: %v", err)
	}
	response.Body.Close()
	if document.OpenAPI != "3.1.0" || len(document.Paths) < 8 {
		t.Fatalf("openapi = %+v", document)
	}
	if _, ok := document.Paths["/v1/runs"]; !ok {
		t.Fatal("openapi is missing /v1/runs")
	}
}

func TestUIPage(t *testing.T) {
	_, _, httpServer := newTestServer(t, Options{})
	response, err := httpServer.Client().Get(httpServer.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("ui = %d", response.StatusCode)
	}
	if contentType := response.Header.Get("Content-Type"); !strings.Contains(contentType, "text/html") {
		t.Fatalf("content type = %q", contentType)
	}
	body, _ := io.ReadAll(response.Body)
	for _, want := range []string{"Start run", "/v1/approvals", "Authorization", "/v1/sessions/", "Continue"} {
		if !strings.Contains(string(body), want) {
			t.Fatalf("ui lacks %q", want)
		}
	}
}

func TestServerCloseAbortsRuns(t *testing.T) {
	server, backend, httpServer := newTestServer(t, Options{})
	client := httpServer.Client()
	startRun(t, client, httpServer.URL, "long task")
	server.Close()
	run := backend.last()
	run.mu.Lock()
	aborted := run.aborted
	run.mu.Unlock()
	if aborted != "server shutdown" {
		t.Fatalf("aborted = %q", aborted)
	}
}

// TestRunOutlivesTheRequest is a regression: tying the run to the POST's
// context cancels it the moment the handler returns.
func TestRunOutlivesTheRequest(t *testing.T) {
	_, backend, httpServer := newTestServer(t, Options{})
	client := httpServer.Client()
	startRun(t, client, httpServer.URL, "hold this run")
	run := backend.last()
	if run == nil {
		t.Fatal("no run")
	}
	if run.ctx == nil {
		t.Fatal("the backend did not receive a context")
	}
	// The POST response is fully read by now; the handler has returned.
	deadline := time.Now().Add(time.Second)
	for run.ctx.Err() == nil && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if err := run.ctx.Err(); err != nil {
		t.Fatalf("the run context was cancelled with the request: %v", err)
	}
}
