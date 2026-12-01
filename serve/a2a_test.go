package serve

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// newA2AServer starts a server with the standard fake backends.
func newA2AServer(t *testing.T, token string) (string, *http.Client, *Server) {
	t.Helper()
	server := New(Options{Backend: &taggedBackend{records: 3}, Token: token})
	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(func() {
		httpServer.Close()
		server.Close()
	})
	return httpServer.URL, httpServer.Client(), server
}

func TestAgentCard(t *testing.T) {
	base, client, _ := newA2AServer(t, "")
	response, err := client.Get(base + "/.well-known/agent.json")
	if err != nil {
		t.Fatalf("card: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("card = %d", response.StatusCode)
	}
	var card AgentCard
	if err := json.NewDecoder(response.Body).Decode(&card); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if card.Name != "auto-harness" || card.URL != "/a2a" {
		t.Fatalf("card = %+v", card)
	}
	// Streaming is implemented over SSE; push notifications are not, and the
	// card says so rather than letting a caller discover it.
	if !card.Capabilities.Streaming || card.Capabilities.PushNotifications {
		t.Fatalf("capabilities = %+v", card.Capabilities)
	}
	if len(card.Skills) < 2 || card.Skills[0].ID == "" || len(card.Skills[0].Tags) == 0 {
		t.Fatalf("skills = %+v", card.Skills)
	}
	if card.SecuritySchemes != nil {
		t.Fatalf("a tokenless server must not advertise a scheme: %+v", card.SecuritySchemes)
	}

	// With a token the card says what the HTTP layer enforces.
	base, client, _ = newA2AServer(t, "s3cret")
	request, _ := http.NewRequest(http.MethodGet, base+"/.well-known/agent.json", nil)
	request.Header.Set("Authorization", "Bearer s3cret")
	response, err = client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if err := json.NewDecoder(response.Body).Decode(&card); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if _, ok := card.SecuritySchemes["bearer"]; !ok {
		t.Fatalf("card = %+v", card.SecuritySchemes)
	}
}

func TestA2AMessageSendAndTaskGet(t *testing.T) {
	base, client, _ := newA2AServer(t, "")
	body := `{"jsonrpc":"2.0","id":1,"method":"message/send","params":{"message":{"role":"user","parts":[{"text":"do the thing"}]}}}`
	response := postJSON(t, client, base+"/a2a", json.RawMessage(body))
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("send = %d", response.StatusCode)
	}
	var envelope struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  Task            `json:"result"`
		Error   *struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	if err := json.NewDecoder(response.Body).Decode(&envelope); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if envelope.Error != nil {
		t.Fatalf("error = %+v", envelope.Error)
	}
	if envelope.Result.ID == "" || envelope.Result.Status.State != TaskSubmitted {
		t.Fatalf("task = %+v", envelope.Result)
	}

	// Poll until the run finishes; the artifact carries the final text.
	deadline := time.Now().Add(5 * time.Second)
	for {
		poll := `{"jsonrpc":"2.0","id":2,"method":"tasks/get","params":{"id":"` + envelope.Result.ID + `"}}`
		response := postJSON(t, client, base+"/a2a", json.RawMessage(poll))
		var state struct {
			Result Task `json:"result"`
		}
		_ = json.NewDecoder(response.Body).Decode(&state)
		response.Body.Close()
		if state.Result.Status.State == TaskCompleted {
			if len(state.Result.Artifacts) != 1 || state.Result.Artifacts[0].Parts[0].Text != "done" {
				t.Fatalf("artifacts = %+v", state.Result.Artifacts)
			}
			if state.Result.ContextID == "" {
				t.Fatal("the task should carry a context id")
			}
			return
		}
		if state.Result.Status.State == TaskFailed {
			t.Fatalf("failed: %+v", state.Result.Status)
		}
		if time.Now().After(deadline) {
			t.Fatalf("task never completed: %+v", state.Result)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestA2AErrors(t *testing.T) {
	base, client, _ := newA2AServer(t, "")
	cases := []struct {
		body string
		code float64
	}{
		{`{"jsonrpc":"2.0","id":1,"method":"tasks/push"}`, -32601},
		{`{"jsonrpc":"2.0","id":2,"method":"message/send","params":{"message":{"parts":[]}}}`, -32602},
		{`{"jsonrpc":"2.0","id":3,"method":"tasks/get","params":{"id":"nope"}}`, -32001},
		{`{"jsonrpc":"2.0","id":4,"method":"tasks/get","params":{}}`, -32602},
	}
	for _, testCase := range cases {
		response := postJSON(t, client, base+"/a2a", json.RawMessage(testCase.body))
		var envelope struct {
			Error *struct {
				Code float64 `json:"code"`
			} `json:"error"`
		}
		_ = json.NewDecoder(response.Body).Decode(&envelope)
		response.Body.Close()
		if envelope.Error == nil || envelope.Error.Code != testCase.code {
			t.Fatalf("body %s: error = %+v", testCase.body, envelope.Error)
		}
	}

	// A body that is not JSON-RPC is a parse error inside the envelope.
	request, _ := http.NewRequest(http.MethodPost, base+"/a2a", strings.NewReader("not json"))
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if !strings.Contains(string(payload), "-32700") {
		t.Fatalf("payload = %s", payload)
	}
}

func TestA2ARequiresTheToken(t *testing.T) {
	base, client, _ := newA2AServer(t, "s3cret")
	response, err := client.Get(base + "/.well-known/agent.json")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("card without a token = %d", response.StatusCode)
	}
}

// TestA2AMessageStream streams a task to completion.
func TestA2AMessageStream(t *testing.T) {
	base, client, _ := newA2AServer(t, "")
	body := `{"jsonrpc":"2.0","id":7,"method":"message/stream","params":{"message":{"role":"user","parts":[{"text":"do it"}]}}}`
	request, _ := http.NewRequest(http.MethodPost, base+"/a2a", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", response.StatusCode)
	}
	if contentType := response.Header.Get("Content-Type"); !strings.Contains(contentType, "text/event-stream") {
		t.Fatalf("content type = %q", contentType)
	}

	var states []string
	var artifactText string
	scanner := bufio.NewScanner(response.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var frame struct {
			JSONRPC string `json:"jsonrpc"`
			ID      int    `json:"id"`
			Result  Task   `json:"result"`
		}
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &frame); err != nil {
			t.Fatalf("frame %q: %v", line, err)
		}
		if frame.JSONRPC != "2.0" || frame.ID != 7 {
			t.Fatalf("frame = %+v", frame)
		}
		states = append(states, frame.Result.Status.State)
		if len(frame.Result.Artifacts) > 0 {
			artifactText = frame.Result.Artifacts[0].Parts[0].Text
		}
		if frame.Result.Status.State == TaskCompleted {
			break
		}
	}
	if len(states) < 2 || states[0] != TaskSubmitted {
		t.Fatalf("states = %v", states)
	}
	if states[len(states)-1] != TaskCompleted {
		t.Fatalf("states = %v", states)
	}
	if artifactText != "done" {
		t.Fatalf("artifact = %q", artifactText)
	}
}

// TestAgentCardAdvertisesStreaming keeps the card honest.
func TestAgentCardAdvertisesStreaming(t *testing.T) {
	base, client, _ := newA2AServer(t, "")
	response, err := client.Get(base + "/.well-known/agent.json")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var card AgentCard
	if err := json.NewDecoder(response.Body).Decode(&card); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !card.Capabilities.Streaming || card.Capabilities.PushNotifications {
		t.Fatalf("capabilities = %+v", card.Capabilities)
	}
}
