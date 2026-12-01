package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// WorkflowBackend starts workflow runs.
//
// A workflow is not a prompt: it has steps, gates and its own state, and it
// keeps running after the POST that started it. The server treats it as one
// more kind of run — same event stream, same abort, same store — because a
// client that can follow a run already knows how to follow a workflow.
type WorkflowBackend interface {
	// StartWorkflow starts the definition and returns its run.
	StartWorkflow(ctx context.Context, request StartWorkflowRequest, approvals Approver, runID string) (Run, error)
}

// StartWorkflowRequest is the request body.
type StartWorkflowRequest struct {
	// Definition is the workflow JSON, inline.
	//
	// A path would be less data on the wire and a much larger question:
	// which paths may an HTTP client name? Inline keeps the server's file
	// access out of the API.
	Definition json.RawMessage `json:"definition"`
	// DefinitionPath is deliberately absent. See Definition.
}

// workflowAsRun adapts a workflow run to the run the server already drives.
//
// The adapter exists so workflows reuse the event pump, the replay buffer, the
// abort path and the store instead of growing a second copy of each. A
// workflow has no session of its own — its agent steps share the runtime's
// session — and takes no follow-up prompts.
type workflowAsRun struct {
	inner Run
}

func (w workflowAsRun) ID() string             { return w.inner.ID() }
func (w workflowAsRun) SessionID() string      { return w.inner.SessionID() }
func (w workflowAsRun) Records() <-chan string { return w.inner.Records() }
func (w workflowAsRun) Abort(reason string)    { w.inner.Abort(reason) }
func (w workflowAsRun) Result() Result         { return w.inner.Result() }
func (w workflowAsRun) Done() <-chan struct{}  { return w.inner.Done() }
func (w workflowAsRun) Close() error           { return w.inner.Close() }

// Prompt refuses: a workflow's steps are fixed when it starts.
func (w workflowAsRun) Prompt(ctx context.Context, text string) error {
	return fmt.Errorf("a workflow takes no follow-up prompts")
}

// workflowLabel is what the journal keeps about a workflow: its name, not its
// definition. The definition can be large and belongs to the caller.
func workflowLabel(definition json.RawMessage) string {
	var header struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(definition, &header); err != nil {
		return ""
	}
	return summarizePrompt(header.Name)
}

// handleStartWorkflow accepts one definition and starts it.
func (s *Server) handleStartWorkflow(w http.ResponseWriter, r *http.Request) {
	if s.opts.Workflows == nil {
		writeError(w, http.StatusServiceUnavailable, "workflows are not enabled on this server")
		return
	}
	var request StartWorkflowRequest
	if err := decodeBody(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// The definition must be a JSON object. A string, an array or null is a
	// client bug that would otherwise reach the backend as "some bytes".
	trimmed := bytes.TrimSpace(request.Definition)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		writeError(w, http.StatusBadRequest, "definition must be a JSON object")
		return
	}
	id := "wf-" + newID()
	approvals := &runApprover{runID: id, store: s.approvals, metrics: s.metrics}
	run, err := s.opts.Workflows.StartWorkflow(s.base, request, approvals, id)
	if err != nil {
		s.metrics.runsFailed.Add(1)
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	state := s.runs.add(workflowAsRun{inner: run}, runMeta{kind: "workflow", prompt: workflowLabel(request.Definition)})
	s.metrics.workflowsStarted.Add(1)
	go s.pump(state)
	writeJSON(w, http.StatusAccepted, map[string]any{
		"id":     run.ID(),
		"events": "/v1/workflows/" + run.ID() + "/events",
		"state":  "/v1/workflows/" + run.ID(),
	})
}

// handleGetWorkflow reports one workflow run.
func (s *Server) handleGetWorkflow(w http.ResponseWriter, r *http.Request) {
	state, ok := s.runs.get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "no such workflow run")
		return
	}
	writeJSON(w, http.StatusOK, state.summary())
}

// handleWorkflowEvents streams a workflow's records.
//
// It is the run stream: same frame format, same replay index, same end event.
func (s *Server) handleWorkflowEvents(w http.ResponseWriter, r *http.Request) {
	s.handleEvents(w, r)
}

// handleWorkflowAbort stops a workflow run.
func (s *Server) handleWorkflowAbort(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.runs.get(r.PathValue("id")); !ok {
		writeError(w, http.StatusNotFound, "no such workflow run")
		return
	}
	s.handleAbort(w, r)
}

// handleListWorkflows lists the workflows this server started.
//
// The store is shared with prompts, so the list is filtered by the id prefix
// the server assigns: "wf-" for workflows, a bare hex id for runs.
func (s *Server) handleListWorkflows(w http.ResponseWriter, r *http.Request) {
	out := make([]map[string]any, 0, 4)
	for _, run := range s.runs.all() {
		if !strings.HasPrefix(run.ID(), "wf-") {
			continue
		}
		if state, ok := s.runs.get(run.ID()); ok {
			out = append(out, state.summary())
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"workflows": out})
}

// workflowRoutes is the endpoint set, kept beside the handlers.
func (s *Server) workflowRoutes() {
	s.mux.HandleFunc("POST /v1/workflows", s.handleStartWorkflow)
	s.mux.HandleFunc("GET /v1/workflows", s.handleListWorkflows)
	s.mux.HandleFunc("GET /v1/workflows/{id}", s.handleGetWorkflow)
	s.mux.HandleFunc("GET /v1/workflows/{id}/events", s.handleWorkflowEvents)
	s.mux.HandleFunc("POST /v1/workflows/{id}/abort", s.handleWorkflowAbort)
}

// workflowOpenAPI describes the workflow endpoints.
var workflowOpenAPI = map[string]any{
	"/v1/workflows": map[string]any{
		"post": map[string]any{
			"summary": "Start a workflow from an inline definition.",
			"requestBody": map[string]any{"required": true, "content": map[string]any{"application/json": map[string]any{
				"schema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"definition": map[string]any{"type": "object", "description": "The workflow definition (schema_version, name, steps)."},
					},
					"required":             []any{"definition"},
					"additionalProperties": false,
				},
			}}},
			"responses": map[string]any{
				"202": map[string]any{"description": "accepted", "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id": map[string]any{"type": "string"}, "events": map[string]any{"type": "string"}, "state": map[string]any{"type": "string"},
					},
				}}}},
				"400": map[string]any{"description": "invalid definition"},
				"503": map[string]any{"description": "workflows are not enabled"},
			},
		},
		"get": map[string]any{
			"summary":   "List workflow runs.",
			"responses": map[string]any{"200": map[string]any{"description": "workflows"}},
		},
	},
	"/v1/workflows/{id}": map[string]any{
		"get": map[string]any{
			"summary":    "One workflow run and its state.",
			"parameters": []any{map[string]any{"name": "id", "in": "path", "required": true, "schema": map[string]any{"type": "string"}}},
			"responses":  map[string]any{"200": map[string]any{"description": "run"}, "404": map[string]any{"description": "no such workflow run"}},
		},
	},
	"/v1/workflows/{id}/events": map[string]any{
		"get": map[string]any{
			"summary": "Server-sent events for a workflow: the same frame format as a run.",
			"parameters": []any{
				map[string]any{"name": "id", "in": "path", "required": true, "schema": map[string]any{"type": "string"}},
				map[string]any{"name": "from", "in": "query", "schema": map[string]any{"type": "integer", "minimum": 0}},
			},
			"responses": map[string]any{
				"200": map[string]any{"description": "event stream"},
				"410": historyGone,
			},
		},
	},
	"/v1/workflows/{id}/abort": map[string]any{
		"post": map[string]any{
			"summary":    "Stop a workflow run.",
			"parameters": []any{map[string]any{"name": "id", "in": "path", "required": true, "schema": map[string]any{"type": "string"}}},
			"responses": map[string]any{
				"202": map[string]any{"description": "aborting"},
				"410": historyGone,
			},
		},
	},
}

// workflowsStarted counts workflow runs for the metrics endpoint.
func (s *Server) workflowCount() int {
	count := 0
	for _, run := range s.runs.all() {
		if strings.HasPrefix(run.ID(), "wf-") {
			count++
		}
	}
	return count
}
