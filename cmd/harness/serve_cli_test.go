package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/perm"
	harnessruntime "github.com/NanQiaoMi/auto-harness/runtime"
	"github.com/NanQiaoMi/auto-harness/serve"
)

func TestRecordWriterSplitsLines(t *testing.T) {
	records := make(chan string, 8)
	writer := newRecordWriter(records)
	// jsonout writes a record in whatever chunks the encoder produces, so
	// the splitter must reassemble across writes.
	if _, err := writer.Write([]byte(`{"type":"agent_start"}` + "\n" + `{"type":"turn`)); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := writer.Write([]byte(`_start"}` + "\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	writer.Write([]byte(`{"type":"tail"}`))
	writer.Close()

	var got []string
	for record := range records {
		got = append(got, record)
	}
	want := []string{`{"type":"agent_start"}`, `{"type":"turn_start"}`, `{"type":"tail"}`}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("records = %v", got)
	}
	// A second Close must not panic on a closed channel.
	writer.Close()
}

// fakeServeApprover records the questions it was asked.
type fakeServeApprover struct {
	allow bool
	err   error
	asked []serve.AskRequest
}

func (f *fakeServeApprover) Ask(ctx context.Context, req serve.AskRequest) (bool, error) {
	f.asked = append(f.asked, req)
	return f.allow, f.err
}

func TestHTTPApproverMapsTheCall(t *testing.T) {
	fake := &fakeServeApprover{allow: true}
	approver := &httpApprover{approver: fake}
	allow, err := approver.Approve(context.Background(),
		perm.Call{Tool: "bash", Args: map[string]any{"command": "npm test"}},
		&perm.Rule{Reason: "runs a build"})
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	if !allow {
		t.Fatal("the answer was not passed through")
	}
	if len(fake.asked) != 1 {
		t.Fatalf("asked = %+v", fake.asked)
	}
	request := fake.asked[0]
	if request.Tool != "bash" || request.Reason != "runs a build" {
		t.Fatalf("request = %+v", request)
	}
	if command, _ := request.Args["command"].(string); command != "npm test" {
		t.Fatalf("args = %+v", request.Args)
	}
}

// TestHTTPApproverFailsClosed is the rule that matters: a broken approval
// channel denies, it does not fail the run.
func TestHTTPApproverFailsClosed(t *testing.T) {
	approver := &httpApprover{approver: &fakeServeApprover{allow: true, err: errors.New("connection reset")}}
	allow, err := approver.Approve(context.Background(), perm.Call{Tool: "bash"}, nil)
	if err != nil {
		t.Fatalf("a transport failure must not become a run error: %v", err)
	}
	if allow {
		t.Fatal("an unanswered question must be denied")
	}
}

// TestServeServerSurface checks the wiring the CLI does: a real server over a
// real backend factory, serving the endpoints that need no model.
func TestServeServerSurface(t *testing.T) {
	base := harnessruntime.Options{Workdir: t.TempDir()}
	server := newServeServer(base, serve.Options{Addr: "127.0.0.1:0"})
	httpServer := httptest.NewServer(server.Handler())
	defer httpServer.Close()
	defer server.Close()

	client := httpServer.Client()
	response, err := client.Get(httpServer.URL + "/healthz")
	if err != nil {
		t.Fatalf("healthz: %v", err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("healthz = %d", response.StatusCode)
	}
	response.Body.Close()

	response, err = client.Get(httpServer.URL + "/openapi.json")
	if err != nil {
		t.Fatalf("openapi: %v", err)
	}
	var document struct {
		OpenAPI string `json:"openapi"`
	}
	if err := json.NewDecoder(response.Body).Decode(&document); err != nil {
		t.Fatalf("decode: %v", err)
	}
	response.Body.Close()
	if document.OpenAPI != "3.1.0" {
		t.Fatalf("openapi = %q", document.OpenAPI)
	}

	response, err = client.Get(httpServer.URL + "/")
	if err != nil {
		t.Fatalf("ui: %v", err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if !strings.Contains(string(body), "auto-harness") {
		t.Fatalf("ui = %q", body)
	}

	// A run with no provider configured must fail as a bad gateway, not
	// crash the server: the model is resolved per run.
	request, _ := http.NewRequest(http.MethodPost, httpServer.URL+"/v1/runs",
		strings.NewReader(`{"prompt":"hi"}`))
	request.Header.Set("Content-Type", "application/json")
	response, err = client.Do(request)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if response.StatusCode != http.StatusBadGateway && response.StatusCode != http.StatusAccepted {
		t.Fatalf("start = %d", response.StatusCode)
	}
	response.Body.Close()
}

func TestServeRejectsArguments(t *testing.T) {
	if code, err := runServeCommand([]string{"unexpected"}); err == nil || code == 0 {
		t.Fatalf("code = %d, err = %v", code, err)
	}
}
