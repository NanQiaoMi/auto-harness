package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/llm"
	harnessruntime "github.com/NanQiaoMi/auto-harness/runtime"
	"github.com/NanQiaoMi/auto-harness/serve"
	"github.com/NanQiaoMi/auto-harness/session"
)

// modelRecorder is a scripted OpenAI-compatible endpoint: it answers every
// completion with one line of text and keeps the request bodies, so a test can
// read the context the model was actually given.
type modelRecorder struct {
	mu       sync.Mutex
	requests []string
}

func (m *modelRecorder) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	m.mu.Lock()
	m.requests = append(m.requests, string(body))
	m.mu.Unlock()

	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"e2e-ok"}}]}`+"\n\n")
	fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\n")
	fmt.Fprint(w, `data: {"choices":[],"usage":{"prompt_tokens":5,"completion_tokens":2}}`+"\n\n")
	fmt.Fprint(w, "data: [DONE]\n\n")
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}

// requestContaining returns the completion request that carried text.
func (m *modelRecorder) requestContaining(text string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, request := range m.requests {
		if strings.Contains(request, text) {
			return request
		}
	}
	return ""
}

// TestServeResumesASavedSession drives the real wiring: a transcript written
// the way an earlier run leaves one, then POST /v1/sessions/{id}/runs. The
// resumed run must reach the model with the old turns in its context, which is
// only true if the endpoint goes through runtime.Build's SessionID (the CLI's
// `-session` path) instead of opening a fresh session.
func TestServeResumesASavedSession(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	recorder := &modelRecorder{}
	model := httptest.NewServer(http.HandlerFunc(recorder.serve))
	defer model.Close()

	// Background model work would add requests that are not the conversation;
	// the test wants the turn the client asked for.
	disabled := false
	cfg := &config.Config{
		Provider:   "openai",
		Model:      "mock-model",
		BaseURL:    model.URL + "/v1",
		APIKey:     "test-key",
		SessionDir: filepath.Join(home, ".harness", "sessions"),
		Planning:   &config.PlanningConfig{Enabled: &disabled},
		Memory:     &config.MemoryConfig{Enabled: &disabled},
	}
	saved, err := session.New(cfg.SessionDir, cfg.Model)
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	if err := saved.Append(
		llm.Message{Role: llm.RoleUser, Content: "the first question"},
		llm.Message{Role: llm.RoleAssistant, Content: "the first answer"},
	); err != nil {
		t.Fatalf("append: %v", err)
	}
	sessionID := saved.Meta.ID
	if err := saved.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	base := harnessruntime.Options{
		Config:           cfg,
		Workdir:          t.TempDir(),
		Quiet:            true,
		NoSubagents:      true,
		NoGitCheckpoints: true,
		NoMCP:            true,
	}
	server := newServeServer(base, serve.Options{Addr: "127.0.0.1:0"})
	httpServer := httptest.NewServer(server.Handler())
	defer httpServer.Close()
	defer server.Close()
	client := httpServer.Client()

	// An id nobody saved is a 404 decided by the loader, not by a guess.
	missing, _ := http.NewRequest(http.MethodPost, httpServer.URL+"/v1/sessions/nope/runs",
		strings.NewReader(`{"prompt":"x"}`))
	missing.Header.Set("Content-Type", "application/json")
	response, err := client.Do(missing)
	if err != nil {
		t.Fatalf("missing: %v", err)
	}
	payload, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown session = %d: %s", response.StatusCode, payload)
	}

	request, _ := http.NewRequest(http.MethodPost, httpServer.URL+"/v1/sessions/"+sessionID+"/runs",
		strings.NewReader(`{"prompt":"the second question"}`))
	request.Header.Set("Content-Type", "application/json")
	response, err = client.Do(request)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if response.StatusCode != http.StatusAccepted {
		payload, _ := io.ReadAll(response.Body)
		response.Body.Close()
		t.Fatalf("resume = %d: %s", response.StatusCode, payload)
	}
	var started struct {
		ID        string `json:"id"`
		SessionID string `json:"session_id"`
	}
	if err := json.NewDecoder(response.Body).Decode(&started); err != nil {
		t.Fatalf("decode: %v", err)
	}
	response.Body.Close()
	if started.ID == "" || started.SessionID != sessionID {
		t.Fatalf("started = %+v", started)
	}

	// Wait for the run the client was told to follow.
	var result serve.Result
	deadline := time.Now().Add(60 * time.Second)
	for {
		response, err := client.Get(httpServer.URL + "/v1/runs/" + started.ID)
		if err != nil {
			t.Fatalf("get run: %v", err)
		}
		var body struct {
			Finished bool         `json:"finished"`
			Result   serve.Result `json:"result"`
		}
		_ = json.NewDecoder(response.Body).Decode(&body)
		response.Body.Close()
		if body.Finished {
			result = body.Result
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the resumed run never finished")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if result.Error != "" {
		t.Fatalf("the resumed run failed: %+v", result)
	}
	if result.Text != "e2e-ok" {
		t.Fatalf("result = %+v", result)
	}

	context := recorder.requestContaining("the second question")
	if context == "" {
		t.Fatalf("the model was never asked the new prompt; requests = %v", recorder.requests)
	}
	for _, want := range []string{"the first question", "the first answer", "the second question"} {
		if !strings.Contains(context, want) {
			t.Fatalf("the model context lacks %q:\n%s", want, context)
		}
	}

	// The transcript on disk grew instead of being replaced.
	reloaded, err := session.Load(cfg.SessionDir, sessionID)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	defer reloaded.Close()
	if len(reloaded.Messages) != 4 {
		t.Fatalf("messages = %d: %+v", len(reloaded.Messages), reloaded.Messages)
	}
	if reloaded.Messages[0].Content != "the first question" || reloaded.Messages[3].Content != "e2e-ok" {
		t.Fatalf("messages = %+v", reloaded.Messages)
	}
}
