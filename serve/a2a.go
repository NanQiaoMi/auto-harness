package serve

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// Agent-to-agent: the smallest useful subset.
//
// Two agents that both speak A2A can hand each other work without a bespoke
// integration: one publishes a card describing what it can do, the other sends
// a message and polls a task. The subset here is the card, `message/send` and
// `tasks/get` — enough for a caller to submit work and learn the outcome.
// Streaming and push notifications are declared unsupported rather than
// pretended: a caller reads the card and chooses.
//
// Every A2A task becomes one run of this server, so the agent card describes
// the same agent an HTTP client drives.

// AgentCard is the document at /.well-known/agent.json.
type AgentCard struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// URL is where the A2A endpoint lives, relative to the server root.
	URL     string `json:"url"`
	Version string `json:"version"`
	// Capabilities tells a caller what it may rely on.
	Capabilities AgentCapabilities `json:"capabilities"`
	// DefaultInputModes and DefaultOutputModes are MIME types.
	DefaultInputModes  []string `json:"defaultInputModes"`
	DefaultOutputModes []string `json:"defaultOutputModes"`
	// Skills describe what the agent is good at.
	Skills []AgentSkill `json:"skills"`
	// SecuritySchemes mirrors what the HTTP layer actually enforces.
	SecuritySchemes map[string]any   `json:"securitySchemes,omitempty"`
	Security        []map[string]any `json:"security,omitempty"`
}

// AgentCapabilities is what the implementation supports.
type AgentCapabilities struct {
	Streaming              bool `json:"streaming"`
	PushNotifications      bool `json:"pushNotifications"`
	StateTransitionHistory bool `json:"stateTransitionHistory"`
}

// AgentSkill is one advertised ability.
type AgentSkill struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Tags        []string `json:"tags,omitempty"`
	Examples    []string `json:"examples,omitempty"`
}

// Task states used by this subset.
const (
	TaskSubmitted = "submitted"
	TaskWorking   = "working"
	TaskCompleted = "completed"
	TaskFailed    = "failed"
	TaskCanceled  = "canceled"
)

// TaskStatus is the state block of a task.
type TaskStatus struct {
	State   string `json:"state"`
	Message string `json:"message,omitempty"`
}

// Artifact is one output of a task.
type Artifact struct {
	ArtifactID string         `json:"artifactId"`
	Name       string         `json:"name,omitempty"`
	Parts      []ArtifactPart `json:"parts"`
}

// ArtifactPart is one piece of an artifact.
type ArtifactPart struct {
	Text string `json:"text,omitempty"`
}

// Task is what message/send returns and tasks/get reads.
type Task struct {
	ID        string     `json:"id"`
	ContextID string     `json:"contextId,omitempty"`
	Status    TaskStatus `json:"status"`
	Artifacts []Artifact `json:"artifacts,omitempty"`
}

// a2aRequest is one JSON-RPC call.
type a2aRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  struct {
		// Message is the message/send payload.
		Message struct {
			Role  string `json:"role"`
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"message"`
		// ID is the tasks/get payload.
		ID string `json:"id"`
	} `json:"params"`
}

// a2aResponse is one JSON-RPC answer.
type a2aResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// AgentCardHandler serves the card.
func (s *Server) handleAgentCard(w http.ResponseWriter, r *http.Request) {
	card := AgentCard{
		Name:        "auto-harness",
		Description: "A coding and operations agent: it reads a repository, runs commands and reports what it verified.",
		URL:         "/a2a",
		Version:     "0.1",
		Capabilities: AgentCapabilities{
			// message/stream is implemented over SSE; push notifications
			// still are not.
			Streaming:              true,
			PushNotifications:      false,
			StateTransitionHistory: false,
		},
		DefaultInputModes:  []string{"text/plain"},
		DefaultOutputModes: []string{"text/plain"},
		Skills: []AgentSkill{
			{
				ID:          "coding-task",
				Name:        "Coding task",
				Description: "Change a repository, run its checks and report the result.",
				Tags:        []string{"coding", "repository", "tests"},
				Examples:    []string{"Fix the failing pagination test and run go test ./..."},
			},
			{
				ID:          "ops-triage",
				Name:        "Operations triage",
				Description: "Read logs and configuration, then explain a failure with evidence.",
				Tags:        []string{"ops", "logs", "incident"},
			},
		},
	}
	if s.opts.Token != "" {
		card.SecuritySchemes = map[string]any{
			"bearer": map[string]any{"type": "http", "scheme": "bearer"},
		}
		card.Security = []map[string]any{{"bearer": []any{}}}
	}
	writeJSON(w, http.StatusOK, card)
}

// handleA2A answers one JSON-RPC call.
func (s *Server) handleA2A(w http.ResponseWriter, r *http.Request) {
	var request a2aRequest
	if err := decodeBody(r, &request); err != nil {
		writeJSON(w, http.StatusOK, a2aResponse{JSONRPC: "2.0", Error: &rpcError{Code: -32700, Message: err.Error()}})
		return
	}
	if request.Method == "message/stream" {
		s.streamA2ATask(w, r, request)
		return
	}
	reply := a2aResponse{JSONRPC: "2.0", ID: request.ID}
	switch request.Method {
	case "message/send":
		task, err := s.startA2ATask(request)
		if err != nil {
			reply.Error = err
		} else {
			reply.Result = task
		}
	case "tasks/get":
		task, err := s.getA2ATask(request.Params.ID)
		if err != nil {
			reply.Error = err
		} else {
			reply.Result = task
		}
	default:
		reply.Error = &rpcError{Code: -32601, Message: "method not found: " + request.Method}
	}
	writeJSON(w, http.StatusOK, reply)
}

// startA2ATask turns one message into a run.
func (s *Server) startA2ATask(request a2aRequest) (Task, *rpcError) {
	if s.opts.Backend == nil {
		return Task{}, &rpcError{Code: -32603, Message: "no backend is configured"}
	}
	var prompt strings.Builder
	for _, part := range request.Params.Message.Parts {
		if text := strings.TrimSpace(part.Text); text != "" {
			prompt.WriteString(text)
			prompt.WriteString("\n")
		}
	}
	if strings.TrimSpace(prompt.String()) == "" {
		return Task{}, &rpcError{Code: -32602, Message: "the message has no text part"}
	}
	id := newID()
	approvals := &runApprover{runID: id, store: s.approvals, metrics: s.metrics}
	run, err := s.opts.Backend.Start(s.base, StartRequest{Prompt: strings.TrimSpace(prompt.String())}, approvals, id)
	if err != nil {
		s.metrics.runsFailed.Add(1)
		return Task{}, &rpcError{Code: -32603, Message: err.Error()}
	}
	state := s.runs.add(run, runMeta{kind: "a2a", prompt: summarizePrompt(prompt.String())})
	s.metrics.a2aTasks.Add(1)
	go s.pump(state)
	return Task{ID: run.ID(), Status: TaskStatus{State: TaskSubmitted}}, nil
}

// streamA2ATask starts a task and streams its state over server-sent events.
//
// A2A's streaming variant carries the same task object, one frame per state
// change. The subset here reports submitted, working and the terminal state
// with its artifacts; a caller that wants the agent's own events uses
// /v1/runs/{id}/events, which is the richer stream.
func (s *Server) streamA2ATask(w http.ResponseWriter, r *http.Request, request a2aRequest) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusOK, a2aResponse{JSONRPC: "2.0", ID: request.ID,
			Error: &rpcError{Code: -32603, Message: "streaming is not supported by this connection"}})
		return
	}
	task, rpcErr := s.startA2ATask(request)
	if rpcErr != nil {
		writeJSON(w, http.StatusOK, a2aResponse{JSONRPC: "2.0", ID: request.ID, Error: rpcErr})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	writeA2AFrame := func(task Task) {
		envelope := a2aResponse{JSONRPC: "2.0", ID: request.ID, Result: task}
		encoded, err := json.Marshal(envelope)
		if err != nil {
			return
		}
		_, _ = w.Write([]byte("data: " + string(encoded) + "\n\n"))
		flusher.Flush()
	}
	writeA2AFrame(task)

	// Poll the run rather than tapping its event channel: the channel has one
	// consumer (the pump) and a second reader would steal records from the
	// run's own stream.
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(10 * time.Minute)
	defer deadline.Stop()
	last := TaskSubmitted
	for {
		select {
		case <-r.Context().Done():
			return
		case <-deadline.C:
			writeA2AFrame(Task{ID: task.ID, Status: TaskStatus{State: TaskFailed, Message: "the task did not finish within 10 minutes"}})
			return
		case <-ticker.C:
			current, rpcErr := s.getA2ATask(task.ID)
			if rpcErr != nil {
				writeA2AFrame(Task{ID: task.ID, Status: TaskStatus{State: TaskFailed, Message: rpcErr.Message}})
				return
			}
			if current.Status.State == last && len(current.Artifacts) == 0 {
				continue
			}
			writeA2AFrame(current)
			last = current.Status.State
			if last == TaskCompleted || last == TaskFailed || last == TaskCanceled {
				return
			}
		}
	}
}

// getA2ATask reads one task.
func (s *Server) getA2ATask(id string) (Task, *rpcError) {
	if strings.TrimSpace(id) == "" {
		return Task{}, &rpcError{Code: -32602, Message: "a task id is required"}
	}
	state, ok := s.runs.get(id)
	if !ok {
		// -32001 is A2A's "task not found".
		return Task{}, &rpcError{Code: -32001, Message: "task not found: " + id}
	}
	summary := state.summary()
	task := Task{ID: id, ContextID: summary["session_id"].(string)}
	result, _ := summary["result"].(Result)
	finished, _ := summary["finished"].(bool)
	switch {
	case !finished:
		task.Status = TaskStatus{State: TaskWorking}
	case result.Error != "":
		task.Status = TaskStatus{State: TaskFailed, Message: result.Error}
	case result.StopReason == "aborted":
		task.Status = TaskStatus{State: TaskCanceled}
	default:
		task.Status = TaskStatus{State: TaskCompleted}
		if result.Text != "" {
			task.Artifacts = []Artifact{{
				ArtifactID: id + "-text",
				Name:       "answer",
				Parts:      []ArtifactPart{{Text: result.Text}},
			}}
		}
	}
	return task, nil
}

// a2aRoutes wires the endpoints.
func (s *Server) a2aRoutes() {
	s.mux.HandleFunc("GET /.well-known/agent.json", s.handleAgentCard)
	s.mux.HandleFunc("POST /a2a", s.handleA2A)
}

// a2aOpenAPI is the card and the JSON-RPC endpoint.
var a2aOpenAPI = map[string]any{
	"/.well-known/agent.json": map[string]any{
		"get": map[string]any{
			"summary":   "Agent card: what this agent can do and how to talk to it.",
			"responses": map[string]any{"200": map[string]any{"description": "agent card"}},
		},
	},
	"/a2a": map[string]any{
		"post": map[string]any{
			"summary": "Agent-to-agent JSON-RPC: message/send and tasks/get.",
			"responses": map[string]any{
				"200": map[string]any{"description": "JSON-RPC response (errors are inside the envelope)"},
			},
		},
	},
}

// a2aTaskCount is the number of A2A tasks started, for the metrics endpoint.
func (s *Server) a2aTaskCount() int64 { return s.metrics.a2aTasks.Load() }

// rpcError is a JSON-RPC error object.
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}
