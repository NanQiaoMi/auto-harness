package serve

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// fakeWorkflowBackend starts scripted workflow runs.
type fakeWorkflowBackend struct {
	err  error
	seen []StartWorkflowRequest
}

func (b *fakeWorkflowBackend) StartWorkflow(ctx context.Context, request StartWorkflowRequest, approvals Approver, runID string) (Run, error) {
	if b.err != nil {
		return nil, b.err
	}
	b.seen = append(b.seen, request)
	run := newFakeRun(runID, "")
	go func() {
		run.emit(`{"type":"run_started","detail":"test-flow"}`)
		run.emit(`{"type":"step_finished","step":"one","status":"succeeded"}`)
		run.finish("done", "succeeded")
	}()
	return run, nil
}

// newWorkflowServer builds a server with both backends.
func newWorkflowServer(t *testing.T) (*fakeBackend, *fakeWorkflowBackend, string, *http.Client) {
	t.Helper()
	prompts := &fakeBackend{}
	workflows := &fakeWorkflowBackend{}
	server := New(Options{Backend: prompts, Workflows: workflows})
	base, client := newWorkflowHTTP(t, server)
	return prompts, workflows, base, client
}

// newWorkflowHTTP starts a test HTTP server for the handler.
func newWorkflowHTTP(t *testing.T, server *Server) (string, *http.Client) {
	t.Helper()
	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(func() {
		httpServer.Close()
		server.Close()
	})
	return httpServer.URL, httpServer.Client()
}

func TestStartWorkflowAndReadState(t *testing.T) {
	_, backend, base, client := newWorkflowServer(t)
	definition := `{"schema_version":1,"name":"test-flow","steps":[{"id":"one","kind":"command","command":"true"}]}`
	body, err := json.Marshal(map[string]any{"definition": json.RawMessage(definition)})
	if err != nil {
		t.Fatal(err)
	}
	request, _ := http.NewRequest(http.MethodPost, base+"/v1/workflows", strings.NewReader(string(body)))
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		payload, _ := io.ReadAll(response.Body)
		t.Fatalf("start = %d: %s", response.StatusCode, payload)
	}
	var started struct {
		ID     string `json:"id"`
		Events string `json:"events"`
		State  string `json:"state"`
	}
	if err := json.NewDecoder(response.Body).Decode(&started); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !strings.HasPrefix(started.ID, "wf-") || started.Events == "" || started.State == "" {
		t.Fatalf("started = %+v", started)
	}
	if len(backend.seen) != 1 || !strings.Contains(string(backend.seen[0].Definition), "test-flow") {
		t.Fatalf("backend saw %+v", backend.seen)
	}

	// The state endpoint answers with the run summary once finished.
	deadline := time.Now().Add(5 * time.Second)
	for {
		response, err := client.Get(base + "/v1/workflows/" + started.ID)
		if err != nil {
			t.Fatal(err)
		}
		var summary struct {
			ID       string `json:"id"`
			Finished bool   `json:"finished"`
			Result   Result `json:"result"`
		}
		_ = json.NewDecoder(response.Body).Decode(&summary)
		response.Body.Close()
		if summary.Finished {
			if summary.ID != started.ID || summary.Result.StopReason != "succeeded" {
				t.Fatalf("summary = %+v", summary)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the workflow never finished")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Its event stream is the run stream.
	records := readEvents(t, client, base+"/v1/workflows/"+started.ID+"/events")
	joined := strings.Join(records, "\n")
	if !strings.Contains(joined, "run_started") || !strings.Contains(joined, "step_finished") {
		t.Fatalf("records = %v", records)
	}

	// Listing separates workflows from prompt runs.
	listResponse, err := client.Get(base + "/v1/workflows")
	if err != nil {
		t.Fatal(err)
	}
	var list struct {
		Workflows []struct {
			ID string `json:"id"`
		} `json:"workflows"`
	}
	_ = json.NewDecoder(listResponse.Body).Decode(&list)
	listResponse.Body.Close()
	if len(list.Workflows) != 1 || list.Workflows[0].ID != started.ID {
		t.Fatalf("list = %+v", list)
	}
}

func TestStartWorkflowValidation(t *testing.T) {
	_, _, base, client := newWorkflowServer(t)
	for _, body := range []string{`{}`, `{"definition":""}`, `{"definition":null}`} {
		request, _ := http.NewRequest(http.MethodPost, base+"/v1/workflows", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != http.StatusBadRequest {
			t.Fatalf("body %q = %d", body, response.StatusCode)
		}
		response.Body.Close()
	}
	response, err := client.Get(base + "/v1/workflows/missing")
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("missing = %d", response.StatusCode)
	}
	response.Body.Close()
}

func TestWorkflowBackendAbsent(t *testing.T) {
	server := New(Options{Backend: &fakeBackend{}})
	base, client := newWorkflowHTTP(t, server)
	request, _ := http.NewRequest(http.MethodPost, base+"/v1/workflows",
		strings.NewReader(`{"definition":{"schema_version":1,"name":"x","steps":[]}}`))
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d", response.StatusCode)
	}
	response.Body.Close()
}

func TestWorkflowAbortAndPrompt(t *testing.T) {
	_, backend, base, client := newWorkflowServer(t)
	body := `{"definition":{"schema_version":1,"name":"slow","steps":[{"id":"a","kind":"command","command":"true"}]}}`
	request, _ := http.NewRequest(http.MethodPost, base+"/v1/workflows", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	var started struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(response.Body).Decode(&started)
	response.Body.Close()

	// A workflow takes no follow-up prompts.
	response = postJSON(t, client, base+"/v1/runs/"+started.ID+"/prompt", map[string]any{"prompt": "more"})
	response.Body.Close()
	if response.StatusCode != http.StatusConflict {
		t.Fatalf("prompt = %d", response.StatusCode)
	}

	response = postJSON(t, client, base+"/v1/workflows/"+started.ID+"/abort", map[string]any{})
	response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("abort = %d", response.StatusCode)
	}
	_ = backend
}

func TestOpenAPIListsWorkflows(t *testing.T) {
	_, _, base, client := newWorkflowServer(t)
	response, err := client.Get(base + "/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var document struct {
		Paths map[string]json.RawMessage `json:"paths"`
	}
	if err := json.NewDecoder(response.Body).Decode(&document); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if _, ok := document.Paths["/v1/workflows"]; !ok {
		t.Fatal("openapi is missing /v1/workflows")
	}
	if _, ok := document.Paths["/v1/runs"]; !ok {
		t.Fatal("openapi lost the run endpoints")
	}
}
