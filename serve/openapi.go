package serve

import (
	"net/http"
)

// handleOpenAPI serves the machine-readable description of the API.
//
// It is written as a literal document rather than generated: the surface is
// small, and a hand-written description is the one that stays accurate when
// an endpoint changes.
func (s *Server) handleOpenAPI(w http.ResponseWriter, r *http.Request) {
	// The workflow endpoints live beside the run endpoints in the same
	// document: one server, one description.
	document := make(map[string]any, len(openAPIDocument))
	for key, value := range openAPIDocument {
		document[key] = value
	}
	paths := map[string]any{}
	if existing, ok := openAPIDocument["paths"].(map[string]any); ok {
		for key, value := range existing {
			paths[key] = value
		}
	}
	for key, value := range workflowOpenAPI {
		paths[key] = value
	}
	for key, value := range a2aOpenAPI {
		paths[key] = value
	}
	document["paths"] = paths
	writeJSON(w, http.StatusOK, document)
}

// historyGone is the 410 every write path answers for a run restored from the
// journal: metadata survived the restart, the live handle did not.
var historyGone = map[string]any{
	"description": "The run was restored from the journal after a restart; history is read-only. Start a new run.",
	"content": map[string]any{
		"application/json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/Error"}},
	},
}

// openAPIDocument describes the HTTP surface.
var openAPIDocument = map[string]any{
	"openapi": "3.1.0",
	"info": map[string]any{
		"title":       "auto-harness",
		"version":     "0.1",
		"description": "Drive one harness run: start it, follow its event stream, answer permission questions, read the result. Run metadata is journalled to RunsDir/runs.jsonl, so GET /v1/runs still lists earlier runs after a restart; a restored run is read-only and answers 410 Gone to abort, prompt and events.",
	},
	"servers": []any{map[string]any{"url": "/"}},
	"components": map[string]any{
		"securitySchemes": map[string]any{
			"bearer": map[string]any{"type": "http", "scheme": "bearer"},
		},
		"schemas": map[string]any{
			"StartRequest": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"prompt":  map[string]any{"type": "string"},
					"model":   map[string]any{"type": "string"},
					"profile": map[string]any{"type": "string"},
					"pack":    map[string]any{"type": "string"},
					"images":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				},
				"required":             []any{"prompt"},
				"additionalProperties": false,
			},
			"Run": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":         map[string]any{"type": "string"},
					"session_id": map[string]any{"type": "string"},
					"created_at": map[string]any{"type": "string", "format": "date-time"},
					"ended_at":   map[string]any{"type": "string", "format": "date-time"},
					"finished":   map[string]any{"type": "boolean"},
					"status": map[string]any{
						"type":        "string",
						"enum":        []any{StatusRunning, StatusFinished, StatusFailed, StatusInterrupted},
						"description": "running | finished | failed | interrupted. A run still marked running when the server stopped is recovered as interrupted: the process died, the run did not end.",
					},
					"history": map[string]any{
						"type":        "boolean",
						"description": "true when the run was restored from the journal: its metadata survives a restart, its event stream does not.",
					},
					"kind":   map[string]any{"type": "string", "description": "run, workflow or a2a."},
					"prompt": map[string]any{"type": "string", "description": "Truncated prompt the run started with (runs only)."},
					"records": map[string]any{
						"type":        "integer",
						"description": "How many event records the run produced. A count only: the records themselves stay in the session.",
					},
					"result": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"finished":    map[string]any{"type": "boolean"},
							"text":        map[string]any{"type": "string"},
							"stop_reason": map[string]any{"type": "string"},
							"error":       map[string]any{"type": "string"},
						},
					},
				},
			},
			"Approval": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":       map[string]any{"type": "string"},
					"run_id":   map[string]any{"type": "string"},
					"tool":     map[string]any{"type": "string"},
					"reason":   map[string]any{"type": "string"},
					"args":     map[string]any{"type": "object"},
					"asked_at": map[string]any{"type": "string", "format": "date-time"},
				},
			},
			"Error": map[string]any{
				"type":       "object",
				"properties": map[string]any{"error": map[string]any{"type": "string"}},
			},
			// StartedRun is what both start endpoints answer with: the run
			// to follow and the session it writes to.
			"StartedRun": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":         map[string]any{"type": "string"},
					"session_id": map[string]any{"type": "string"},
					"events":     map[string]any{"type": "string"},
				},
				"required": []any{"id", "session_id", "events"},
			},
		},
	},
	"security": []any{map[string]any{"bearer": []any{}}},
	"paths": map[string]any{
		"/healthz": map[string]any{
			"get": map[string]any{
				"summary":  "Liveness probe; the only endpoint that needs no token.",
				"security": []any{},
				"responses": map[string]any{
					"200": map[string]any{"description": "ok", "content": map[string]any{
						"application/json": map[string]any{"schema": map[string]any{
							"type":       "object",
							"properties": map[string]any{"ok": map[string]any{"type": "boolean"}, "runs": map[string]any{"type": "integer"}},
						}},
					}},
				},
			},
		},
		"/metrics": map[string]any{
			"get": map[string]any{
				"summary": "Prometheus text metrics: counters for runs, events and pending approvals.",
				"responses": map[string]any{
					"200": map[string]any{"description": "metrics", "content": map[string]any{
						"text/plain": map[string]any{"schema": map[string]any{"type": "string"}},
					}},
				},
			},
		},
		"/v1/runs": map[string]any{
			"post": map[string]any{
				"summary":     "Start a run in a new session.",
				"requestBody": map[string]any{"required": true, "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/StartRequest"}}}},
				"responses": map[string]any{
					"202": map[string]any{"description": "accepted", "content": map[string]any{
						"application/json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/StartedRun"}},
					}},
					"400": map[string]any{"description": "invalid request", "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/Error"}}}},
					"502": map[string]any{"description": "the backend could not start the run"},
				},
			},
			"get": map[string]any{
				"summary": "List the runs this server knows.",
				"responses": map[string]any{
					"200": map[string]any{"description": "runs", "content": map[string]any{
						"application/json": map[string]any{"schema": map[string]any{
							"type":       "object",
							"properties": map[string]any{"runs": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/Run"}}},
						}},
					}},
				},
			},
		},
		"/v1/runs/{id}": map[string]any{
			"get": map[string]any{
				"summary": "One run, including its result once finished.",
				"parameters": []any{map[string]any{
					"name": "id", "in": "path", "required": true, "schema": map[string]any{"type": "string"},
				}},
				"responses": map[string]any{
					"200": map[string]any{"description": "run", "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/Run"}}}},
					"404": map[string]any{"description": "no such run"},
				},
			},
		},
		"/v1/runs/{id}/events": map[string]any{
			"get": map[string]any{
				"summary": "Server-sent events: the run's own JSON records, one per data line. A final `event: end` frame marks the end.",
				"parameters": []any{
					map[string]any{"name": "id", "in": "path", "required": true, "schema": map[string]any{"type": "string"}},
					map[string]any{"name": "from", "in": "query", "schema": map[string]any{"type": "integer", "minimum": 0}, "description": "Replay from this record index (the ring buffer keeps the last 4096)."},
				},
				"responses": map[string]any{
					"200": map[string]any{"description": "event stream", "content": map[string]any{
						"text/event-stream": map[string]any{"schema": map[string]any{"type": "string"}},
					}},
					"404": map[string]any{"description": "no such run"},
					"410": historyGone,
				},
			},
		},
		"/v1/runs/{id}/abort": map[string]any{
			"post": map[string]any{
				"summary":    "Stop a run and deny whatever it was waiting for.",
				"parameters": []any{map[string]any{"name": "id", "in": "path", "required": true, "schema": map[string]any{"type": "string"}}},
				"responses": map[string]any{
					"202": map[string]any{"description": "aborting"},
					"404": map[string]any{"description": "no such run"},
					"410": historyGone,
				},
			},
		},
		"/v1/runs/{id}/prompt": map[string]any{
			"post": map[string]any{
				"summary":     "Queue a follow-up message into the run's session.",
				"parameters":  []any{map[string]any{"name": "id", "in": "path", "required": true, "schema": map[string]any{"type": "string"}}},
				"requestBody": map[string]any{"required": true, "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"type": "object", "properties": map[string]any{"prompt": map[string]any{"type": "string"}}, "required": []any{"prompt"}}}}},
				"responses": map[string]any{
					"202": map[string]any{"description": "queued"},
					"409": map[string]any{"description": "the run is live but cannot accept input"},
					"410": historyGone,
				},
			},
		},
		"/v1/sessions": map[string]any{
			"get": map[string]any{
				"summary": "The sessions the runs wrote to, one row per session; busy is true while a run is still writing to it.",
				"responses": map[string]any{"200": map[string]any{"description": "sessions", "content": map[string]any{
					"application/json": map[string]any{"schema": map[string]any{
						"type": "object",
						"properties": map[string]any{"sessions": map[string]any{"type": "array", "items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"session_id": map[string]any{"type": "string"},
								"run_id":     map[string]any{"type": "string"},
								"busy":       map[string]any{"type": "boolean"},
							},
						}}},
					}},
				}}},
			},
		},
		"/v1/sessions/{id}/runs": map[string]any{
			"post": map[string]any{
				"summary": "Continue a saved session: the body is the same StartRequest, and the run sees the session's history before the new prompt.",
				"parameters": []any{map[string]any{
					"name": "id", "in": "path", "required": true, "schema": map[string]any{"type": "string"},
					"description": "Session id, as reported by GET /v1/sessions or by an earlier run's session_id.",
				}},
				"requestBody": map[string]any{"required": true, "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/StartRequest"}}}},
				"responses": map[string]any{
					"202": map[string]any{"description": "accepted", "content": map[string]any{
						"application/json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/StartedRun"}},
					}},
					"400": map[string]any{"description": "invalid request", "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/Error"}}}},
					"404": map[string]any{"description": "no such session", "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/Error"}}}},
					"409": map[string]any{"description": "the session is already running; wait for that run to finish or abort it", "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/Error"}}}},
					"501": map[string]any{"description": "the configured backend cannot resume a saved session"},
					"502": map[string]any{"description": "the backend could not start the run"},
					"503": map[string]any{"description": "no backend is configured"},
				},
			},
		},
		"/v1/approvals": map[string]any{
			"get": map[string]any{
				"summary": "Permission questions waiting for an answer.",
				"responses": map[string]any{"200": map[string]any{"description": "approvals", "content": map[string]any{
					"application/json": map[string]any{"schema": map[string]any{
						"type":       "object",
						"properties": map[string]any{"approvals": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/Approval"}}},
					}},
				}}},
			},
		},
		"/v1/approvals/{id}": map[string]any{
			"post": map[string]any{
				"summary":    "Answer one question. An unanswered question is denied when it expires.",
				"parameters": []any{map[string]any{"name": "id", "in": "path", "required": true, "schema": map[string]any{"type": "string"}}},
				"requestBody": map[string]any{"required": true, "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"allow":  map[string]any{"type": "boolean"},
						"reason": map[string]any{"type": "string"},
					},
					"required": []any{"allow"},
				}}}},
				"responses": map[string]any{"200": map[string]any{"description": "recorded"}, "404": map[string]any{"description": "no such approval"}},
			},
		},
	},
}
