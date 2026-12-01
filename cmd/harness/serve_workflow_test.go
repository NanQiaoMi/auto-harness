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
	"time"

	harnessruntime "github.com/NanQiaoMi/auto-harness/runtime"
	"github.com/NanQiaoMi/auto-harness/serve"
	"github.com/NanQiaoMi/auto-harness/workflow"
)

// TestServeServerStartsAWorkflow drives the real wiring: the HTTP body becomes
// a workflow definition, the engine runs a command step, and the state endpoint
// reports it.
func TestServeServerStartsAWorkflow(t *testing.T) {
	base := harnessruntime.Options{Workdir: t.TempDir(), Quiet: true}
	server := newServeServer(base, serve.Options{Addr: "127.0.0.1:0"})
	httpServer := httptest.NewServer(server.Handler())
	defer httpServer.Close()
	defer server.Close()

	body := `{"definition":{"schema_version":1,"name":"http-flow",
	  "steps":[{"id":"one","kind":"command","command":"true"}]}}`
	request, _ := http.NewRequest(http.MethodPost, httpServer.URL+"/v1/workflows", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response, err := httpServer.Client().Do(request)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if response.StatusCode != http.StatusAccepted {
		payload, _ := io.ReadAll(response.Body)
		response.Body.Close()
		t.Fatalf("start = %d: %s", response.StatusCode, payload)
	}
	var started struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(response.Body).Decode(&started)
	response.Body.Close()
	if !strings.HasPrefix(started.ID, "wf-") {
		t.Fatalf("id = %q", started.ID)
	}

	deadline := time.Now().Add(30 * time.Second)
	for {
		response, err := httpServer.Client().Get(httpServer.URL + "/v1/workflows/" + started.ID)
		if err != nil {
			t.Fatal(err)
		}
		var summary struct {
			Finished bool         `json:"finished"`
			Result   serve.Result `json:"result"`
		}
		_ = json.NewDecoder(response.Body).Decode(&summary)
		response.Body.Close()
		if summary.Finished {
			if summary.Result.StopReason != "succeeded" {
				t.Fatalf("result = %+v", summary.Result)
			}
			if !strings.Contains(summary.Result.Text, "one succeeded") {
				t.Fatalf("text = %q", summary.Result.Text)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the workflow never finished")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestServeRejectsABrokenDefinition keeps a bad definition a 502 rather than a
// half-started run.
func TestServeRejectsABrokenDefinition(t *testing.T) {
	base := harnessruntime.Options{Workdir: t.TempDir(), Quiet: true}
	server := newServeServer(base, serve.Options{Addr: "127.0.0.1:0"})
	httpServer := httptest.NewServer(server.Handler())
	defer httpServer.Close()
	defer server.Close()

	body := `{"definition":{"schema_version":1,"name":"broken"}}`
	request, _ := http.NewRequest(http.MethodPost, httpServer.URL+"/v1/workflows", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response, err := httpServer.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d", response.StatusCode)
	}
	payload, _ := io.ReadAll(response.Body)
	if !strings.Contains(string(payload), "step") {
		t.Fatalf("payload = %s", payload)
	}
}

// TestHTTPWorkflowApproverFailsClosed is the security rule: an unanswered gate
// denies.
func TestHTTPWorkflowApproverFailsClosed(t *testing.T) {
	approver := &httpWorkflowApprover{approver: brokenApprover{}}
	allowed, err := approver.Approve(context.Background(), workflow.Step{ID: "gate"}, "Ship?")
	if err != nil {
		t.Fatalf("an approval transport failure must not fail the run: %v", err)
	}
	if allowed {
		t.Fatal("an unanswered gate must deny")
	}
}

// brokenApprover always fails.
type brokenApprover struct{}

func (brokenApprover) Ask(ctx context.Context, req serve.AskRequest) (bool, error) {
	return true, errors.New("queue unavailable")
}
