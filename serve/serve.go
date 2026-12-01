// Package serve exposes a harness run over HTTP.
//
// The CLI, RPC and JSON modes all assume one driver sitting at the same
// terminal as the agent. A service cannot: it needs to start a run, follow its
// events, answer a permission question, and read the result, all over the
// network and all while other runs are in flight.
//
// The package owns the transport, the fan-out and the approval queue; it does
// not know how a run is built. A Backend supplies runs, so the same server
// drives the real runtime in production and a scripted fake in tests. The
// event records are the harness's own JSON stream (the `--mode json` shape),
// forwarded verbatim: a web client should not have to learn a second
// vocabulary to follow a run.
package serve

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Defaults.
const (
	// DefaultAddr keeps the server on the loopback interface: a service
	// that edits files should not be reachable from the network by
	// accident.
	DefaultAddr = "127.0.0.1:8080"
	// DefaultApprovalTimeout bounds one permission question. A run whose
	// user never answers is denied, which is the same fail-closed rule the
	// non-interactive modes use.
	DefaultApprovalTimeout = 2 * time.Minute
	// recordBuffer is how many event records a run keeps for replay.
	recordBuffer = 4096
	// heartbeat keeps a quiet SSE connection alive through proxies.
	heartbeat = 20 * time.Second
	// settleTimeout bounds how long Close waits for the run pumps to journal
	// their ending before it records the stragglers as interrupted.
	settleTimeout = 3 * time.Second
)

// Result is how a run ended.
type Result struct {
	Finished   bool   `json:"finished"`
	Text       string `json:"text,omitempty"`
	StopReason string `json:"stop_reason,omitempty"`
	Error      string `json:"error,omitempty"`
}

// StartRequest asks a backend for one run.
type StartRequest struct {
	Prompt  string   `json:"prompt"`
	Model   string   `json:"model,omitempty"`
	Profile string   `json:"profile,omitempty"`
	Pack    string   `json:"pack,omitempty"`
	Images  []string `json:"images,omitempty"`
}

// AskRequest is one permission question.
type AskRequest struct {
	RunID  string         `json:"run_id"`
	Tool   string         `json:"tool"`
	Reason string         `json:"reason,omitempty"`
	Args   map[string]any `json:"args,omitempty"`
}

// Approver answers permission questions. The server implements it and hands
// it to the backend, so a run asks over HTTP instead of stdin.
type Approver interface {
	Ask(ctx context.Context, req AskRequest) (bool, error)
}

// Run is one live run a backend produced.
type Run interface {
	// ID is the run identifier the server assigned.
	ID() string
	// SessionID is the harness session the run writes to.
	SessionID() string
	// Records is the JSONL event stream. It closes when the run ends.
	Records() <-chan string
	// Prompt delivers a follow-up message to the same session.
	Prompt(ctx context.Context, text string) error
	// Abort stops the run.
	Abort(reason string)
	// Result reports the outcome; it is meaningful once Done is closed.
	Result() Result
	// Done closes when the run has finished.
	Done() <-chan struct{}
	// Close releases the run's resources.
	Close() error
}

// Backend starts runs.
type Backend interface {
	Start(ctx context.Context, req StartRequest, approvals Approver, runID string) (Run, error)
}

// SessionBackend is a Backend that can append a run to a session that already
// exists.
//
// The endpoint is only offered when the backend implements it. A backend that
// quietly ignored the session would start a fresh conversation and let the
// client believe it was the old one, which is the failure this feature exists
// to prevent; refusing is better than pretending.
type SessionBackend interface {
	Backend
	// StartSession starts a run that continues sessionID. It reports
	// ErrSessionNotFound when the session does not exist.
	StartSession(ctx context.Context, sessionID string, req StartRequest, approvals Approver, runID string) (Run, error)
}

// ErrSessionNotFound reports that a backend was asked to continue a session it
// does not have. A SessionBackend returns it, wrapped or not.
var ErrSessionNotFound = errors.New("no such session")

// Options configures the server.
type Options struct {
	// Addr is the listen address; empty uses DefaultAddr.
	Addr string
	// Token, when set, is required as a bearer token on every request
	// except the health check.
	Token string
	// ApprovalTimeout bounds one permission question.
	ApprovalTimeout time.Duration
	// Backend starts prompt runs.
	Backend Backend
	// Workflows starts workflow runs. Nil disables the /v1/workflows
	// endpoints, which then answer 503 instead of pretending to work.
	Workflows WorkflowBackend
	// RunsDir is the directory of the run metadata journal; the file inside
	// it is RunLogFile. Empty disables persistence, which is the library
	// default: an embedding program should not write into someone's home
	// directory unasked. The CLI opts in with DefaultRunsDir.
	RunsDir string
	// Now is injectable for tests.
	Now func() time.Time
}

// Server is the HTTP surface.
type Server struct {
	opts      Options
	mux       *http.ServeMux
	runs      *runStore
	approvals *approvalStore
	metrics   *metrics
	// journalErr is why run persistence is off when it was asked for and
	// could not be opened. The server keeps working without it.
	journalErr error

	mu     sync.Mutex
	closed bool
	// base is the lifetime of the server, not of one request: a run must
	// outlive the POST that started it.
	base   context.Context
	cancel context.CancelFunc
}

// New builds a server.
func New(opts Options) *Server {
	if opts.Addr == "" {
		opts.Addr = DefaultAddr
	}
	if opts.ApprovalTimeout <= 0 {
		opts.ApprovalTimeout = DefaultApprovalTimeout
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	base, cancel := context.WithCancel(context.Background())
	server := &Server{
		base:      base,
		cancel:    cancel,
		opts:      opts,
		mux:       http.NewServeMux(),
		runs:      newRunStore(),
		approvals: newApprovalStore(opts.ApprovalTimeout, opts.Now),
		metrics:   &metrics{started: opts.Now()},
	}
	if opts.RunsDir != "" {
		journal, entries, err := openRunLog(opts.RunsDir)
		if err != nil {
			// A journal that cannot be opened must not stop the server:
			// runs still work, they are only not recoverable. The CLI tells
			// the operator through JournalError.
			server.journalErr = err
		} else {
			server.runs.journal = journal
			server.runs.restore(entries, opts.Now)
		}
	}
	server.routes()
	return server
}

// JournalError reports why run persistence is off, when it was requested and
// could not be opened. Nil means persistence is either working or disabled on
// purpose.
func (s *Server) JournalError() error { return s.journalErr }

// Handler returns the HTTP handler, wrapped in the auth middleware.
func (s *Server) Handler() http.Handler {
	return s.auth(s.mux)
}

// ListenAndServe binds Addr and serves until ctx is cancelled.
func (s *Server) ListenAndServe(ctx context.Context) error {
	addr := s.opts.Addr
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("serve: listen %s: %w", addr, err)
	}
	httpServer := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = httpServer.Shutdown(shutdownCtx)
		case <-done:
		}
	}()
	err = httpServer.Serve(listener)
	close(done)
	s.Close()
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

// Addr is the listen address the server wants.
func (s *Server) Addr() string { return s.opts.Addr }

// Close releases every live run.
func (s *Server) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.mu.Unlock()
	s.cancel()
	for _, state := range s.runs.states() {
		state.run.Abort("server shutdown")
		_ = state.run.Close()
	}
	s.approvals.cancelAll("server shutdown")
	// The terminal journal line is written by the run pump, so give it a
	// moment before the journal goes away; whatever is still running after
	// that did not finish and is recorded as interrupted.
	s.runs.settle(settleTimeout, s.opts.Now)
	s.runs.closeJournal()
}

// routes wires the endpoints.
func (s *Server) routes() {
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "runs": s.runs.count()})
	})
	s.mux.HandleFunc("GET /metrics", s.handleMetrics)
	s.mux.HandleFunc("GET /openapi.json", s.handleOpenAPI)
	s.mux.HandleFunc("GET /{$}", s.handleUI)
	s.mux.HandleFunc("POST /v1/runs", s.handleStartRun)
	s.mux.HandleFunc("GET /v1/runs", s.handleListRuns)
	s.mux.HandleFunc("GET /v1/runs/{id}", s.handleGetRun)
	s.mux.HandleFunc("GET /v1/runs/{id}/events", s.handleEvents)
	s.mux.HandleFunc("POST /v1/runs/{id}/abort", s.handleAbort)
	s.mux.HandleFunc("POST /v1/runs/{id}/prompt", s.handlePrompt)
	s.mux.HandleFunc("GET /v1/sessions", s.handleListSessions)
	s.mux.HandleFunc("POST /v1/sessions/{id}/runs", s.handleStartSessionRun)
	s.mux.HandleFunc("GET /v1/approvals", s.handleListApprovals)
	s.mux.HandleFunc("POST /v1/approvals/{id}", s.handleApprovalDecision)
	s.workflowRoutes()
	s.a2aRoutes()
}

// auth enforces the bearer token, except on the health check.
func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.opts.Token == "" || r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}
		header := strings.TrimSpace(r.Header.Get("Authorization"))
		token := strings.TrimSpace(strings.TrimPrefix(header, "Bearer"))
		if subtle.ConstantTimeCompare([]byte(token), []byte(s.opts.Token)) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, http.StatusUnauthorized, "a bearer token is required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// handleStartRun accepts one prompt and starts a run in a new session.
func (s *Server) handleStartRun(w http.ResponseWriter, r *http.Request) {
	s.startRun(w, r, "")
}

// handleStartSessionRun appends a run to a session that already exists.
//
// The request body is the one POST /v1/runs takes: the session is named by the
// path, so a client that can start a run already knows how to continue one.
// Loading the transcript is the backend's job — the CLI's `-session` and this
// endpoint must see the same history, and the only way to guarantee that is to
// share the loader instead of re-reading the file here.
func (s *Server) handleStartSessionRun(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	if !validSessionID(sessionID) {
		writeError(w, http.StatusNotFound, "no such session")
		return
	}
	s.startRun(w, r, sessionID)
}

// startRun is the shared path of both start endpoints: sessionID is empty for
// a run that opens a new session, and the session to continue otherwise.
func (s *Server) startRun(w http.ResponseWriter, r *http.Request, sessionID string) {
	var request StartRequest
	if err := decodeBody(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(request.Prompt) == "" {
		writeError(w, http.StatusBadRequest, "prompt is required")
		return
	}
	if s.opts.Backend == nil {
		writeError(w, http.StatusServiceUnavailable, "no backend is configured")
		return
	}
	var resume SessionBackend
	if sessionID != "" {
		var ok bool
		resume, ok = s.opts.Backend.(SessionBackend)
		if !ok {
			writeError(w, http.StatusNotImplemented, "this backend cannot resume a saved session")
			return
		}
	}
	id := newID()
	// Claim the session before the backend is asked to start: checking and
	// starting cannot be one step, so the store's lock makes the decision
	// atomic. A second client that resumes the same conversation while the
	// first run is alive gets 409 instead of two writers on one transcript.
	if sessionID != "" && !s.runs.reserveSession(sessionID, id) {
		writeError(w, http.StatusConflict, "the session is already running; wait for that run to finish")
		return
	}
	approvals := &runApprover{runID: id, store: s.approvals, metrics: s.metrics}
	// The run's lifetime is the server's, not this request's: a client that
	// hangs up after POST must not cancel the work it just started.
	var run Run
	var err error
	if resume != nil {
		run, err = resume.StartSession(s.base, sessionID, request, approvals, id)
	} else {
		run, err = s.opts.Backend.Start(s.base, request, approvals, id)
	}
	if err != nil {
		// A claim that never became a run would lock the session forever.
		s.runs.releaseSession(sessionID, id)
		if errors.Is(err, ErrSessionNotFound) {
			writeError(w, http.StatusNotFound, "no such session: "+sessionID)
			return
		}
		s.metrics.runsFailed.Add(1)
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	state := s.runs.add(run, runMeta{prompt: summarizePrompt(request.Prompt)})
	if sessionID != "" && run.SessionID() != sessionID {
		// The backend asked for one session and reported another (or
		// none). The claim on the requested id must not outlive the
		// decision, or the session would stay busy for no reason.
		s.runs.releaseSession(sessionID, id)
	}
	s.metrics.runsStarted.Add(1)
	if sessionID != "" {
		s.metrics.runsResumed.Add(1)
	}
	go s.pump(state)
	writeJSON(w, http.StatusAccepted, map[string]any{
		"id":         run.ID(),
		"session_id": run.SessionID(),
		"events":     "/v1/runs/" + run.ID() + "/events",
	})
}

// validSessionID reports whether id can name a session file.
//
// The harness names sessions after the moment they started, so a path
// separator or a parent reference is never legitimate. Rejecting them here
// keeps an escaped path segment (`..%2F..%2Fetc`) from being resolved against
// the session directory by a loader that only knows about ids.
func validSessionID(id string) bool {
	if id == "" || id == "." {
		return false
	}
	if strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") {
		return false
	}
	return true
}

// pump forwards a run's records to its subscribers and records the result.
func (s *Server) pump(state *runState) {
	defer state.finish()
	records := state.run.Records()
	for record := range records {
		state.publish(record)
	}
	<-state.run.Done()
	result := state.run.Result()
	state.setResult(result, s.opts.Now())
	// The ending is on disk before the stream is closed: a client that saw
	// the end frame can restart the server and still find the run.
	s.runs.persist(state.entry())
	s.metrics.eventsSent.Add(int64(state.count()))
	if result.Error != "" {
		s.metrics.runsFailed.Add(1)
	} else {
		s.metrics.runsFinished.Add(1)
	}
	// A finished run denies whatever it was still waiting for: a question
	// from a dead run can never be answered usefully.
	s.approvals.cancelRun(state.run.ID(), "run finished")
}

// rejectHistory answers 410 for a run adopted from the journal.
//
// A restored run has no backend: there is nothing to abort, nothing to prompt,
// and its records live in the session file. 410 Gone states the difference
// between "this run has finished" (409) and "this run is not ours any more".
// It reports whether it wrote the response.
func (s *Server) rejectHistory(w http.ResponseWriter, state *runState) bool {
	if !state.isHistory() {
		return false
	}
	writeError(w, http.StatusGone, ErrRunHistory.Error())
	return true
}

// handleListRuns lists the runs the server knows.
func (s *Server) handleListRuns(w http.ResponseWriter, r *http.Request) {
	runs := s.runs.all()
	out := make([]map[string]any, 0, len(runs))
	for _, run := range runs {
		state, ok := s.runs.get(run.ID())
		if !ok {
			continue
		}
		out = append(out, state.summary())
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": out})
}

// handleGetRun reports one run.
func (s *Server) handleGetRun(w http.ResponseWriter, r *http.Request) {
	state, ok := s.runs.get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "no such run")
		return
	}
	writeJSON(w, http.StatusOK, state.summary())
}

// handleEvents streams a run's records as server-sent events.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	state, ok := s.runs.get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "no such run")
		return
	}
	// A restored run has no records here: the stream is in the session file.
	if s.rejectHistory(w, state) {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming is not supported by this connection")
		return
	}
	from := 0
	if raw := r.URL.Query().Get("from"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			from = parsed
		}
	}
	replay, channel, unsubscribe := state.subscribe(from)
	defer unsubscribe()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fmt.Fprintf(w, "retry: 3000\n\n")
	for index, record := range replay {
		writeSSE(w, from+index, record)
	}
	flusher.Flush()
	s.metrics.eventsSent.Add(int64(len(replay)))

	ticker := time.NewTicker(heartbeat)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-state.done:
			// Drain what is still buffered, then say the stream is over.
			// The channel is closed by the store, so a receive loop
			// terminates.
			for record := range channel {
				writeSSE(w, 0, record)
			}
			fmt.Fprint(w, "event: end\ndata: {\"finished\":true}\n\n")
			flusher.Flush()
			return
		case record, open := <-channel:
			if !open {
				continue
			}
			writeSSE(w, 0, record)
			flusher.Flush()
			s.metrics.eventsSent.Add(1)
		case <-ticker.C:
			fmt.Fprint(w, ": heartbeat\n\n")
			flusher.Flush()
		}
	}
}

// handleAbort stops a run.
func (s *Server) handleAbort(w http.ResponseWriter, r *http.Request) {
	state, ok := s.runs.get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "no such run")
		return
	}
	if s.rejectHistory(w, state) {
		return
	}
	state.run.Abort("aborted over http")
	s.approvals.cancelRun(state.run.ID(), "run aborted")
	writeJSON(w, http.StatusAccepted, map[string]any{"id": state.run.ID(), "aborting": true})
}

// handlePrompt sends a follow-up message to a live run's session.
func (s *Server) handlePrompt(w http.ResponseWriter, r *http.Request) {
	state, ok := s.runs.get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "no such run")
		return
	}
	// Refuse before reading the body: a client must not have to send a prompt
	// to learn that this run cannot take one.
	if s.rejectHistory(w, state) {
		return
	}
	var body struct {
		Prompt string `json:"prompt"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(body.Prompt) == "" {
		writeError(w, http.StatusBadRequest, "prompt is required")
		return
	}
	if err := state.run.Prompt(r.Context(), body.Prompt); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"id": state.run.ID(), "queued": true})
}

// handleListSessions lists the sessions the runs wrote to.
//
// One row per session, not per run: a resumed session is the same conversation
// and should appear once, under its most recent run, with "busy" set while a
// run is still writing to it (the state a second resume would answer 409 for).
func (s *Server) handleListSessions(w http.ResponseWriter, r *http.Request) {
	runs := s.runs.all()
	rows := make([]map[string]any, 0, len(runs))
	index := make(map[string]int, len(runs))
	for _, run := range runs {
		sessionID := run.SessionID()
		if sessionID == "" {
			continue
		}
		if at, ok := index[sessionID]; ok {
			rows[at]["run_id"] = run.ID()
			continue
		}
		index[sessionID] = len(rows)
		rows = append(rows, map[string]any{"session_id": sessionID, "run_id": run.ID()})
	}
	for _, row := range rows {
		sessionID, _ := row["session_id"].(string)
		if owner, busy := s.runs.liveSession(sessionID); busy {
			row["busy"] = true
			row["run_id"] = owner
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": rows})
}

// handleListApprovals lists the questions waiting for an answer.
func (s *Server) handleListApprovals(w http.ResponseWriter, r *http.Request) {
	pending := s.approvals.pendingList()
	out := make([]map[string]any, 0, len(pending))
	for _, item := range pending {
		out = append(out, map[string]any{
			"id":       item.id,
			"run_id":   item.request.RunID,
			"tool":     item.request.Tool,
			"reason":   item.request.Reason,
			"args":     item.request.Args,
			"asked_at": item.askedAt.UTC().Format(time.RFC3339),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"approvals": out})
}

// handleApprovalDecision answers one question.
func (s *Server) handleApprovalDecision(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Allow  *bool  `json:"allow"`
		Reason string `json:"reason,omitempty"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Allow == nil {
		writeError(w, http.StatusBadRequest, "allow is required")
		return
	}
	if !s.approvals.decide(r.PathValue("id"), *body.Allow, body.Reason) {
		writeError(w, http.StatusNotFound, "no such approval (it may have expired)")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": r.PathValue("id"), "allow": *body.Allow})
}

// handleMetrics renders Prometheus text.
func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	fmt.Fprintf(w, "# HELP harness_runs_started_total Runs started over HTTP.\n")
	fmt.Fprintf(w, "# TYPE harness_runs_started_total counter\nharness_runs_started_total %d\n", s.metrics.runsStarted.Load())
	fmt.Fprintf(w, "# TYPE harness_runs_finished_total counter\nharness_runs_finished_total %d\n", s.metrics.runsFinished.Load())
	fmt.Fprintf(w, "# TYPE harness_runs_failed_total counter\nharness_runs_failed_total %d\n", s.metrics.runsFailed.Load())
	fmt.Fprintf(w, "# TYPE harness_runs_resumed_total counter\nharness_runs_resumed_total %d\n", s.metrics.runsResumed.Load())
	fmt.Fprintf(w, "# TYPE harness_events_sent_total counter\nharness_events_sent_total %d\n", s.metrics.eventsSent.Load())
	fmt.Fprintf(w, "# TYPE harness_workflows_started_total counter\nharness_workflows_started_total %d\n", s.metrics.workflowsStarted.Load())
	fmt.Fprintf(w, "# TYPE harness_a2a_tasks_total counter\nharness_a2a_tasks_total %d\n", s.metrics.a2aTasks.Load())
	fmt.Fprintf(w, "# TYPE harness_runs_live gauge\nharness_runs_live %d\n", s.runs.liveCount())
	fmt.Fprintf(w, "# TYPE harness_runs_restored gauge\nharness_runs_restored %d\n", s.runs.historyCount())
	fmt.Fprintf(w, "# TYPE harness_run_log_skipped_total counter\nharness_run_log_skipped_total %d\n", s.runs.skippedLines())
	fmt.Fprintf(w, "# TYPE harness_run_log_errors_total counter\nharness_run_log_errors_total %d\n", s.runs.logErrors())
	fmt.Fprintf(w, "# TYPE harness_approvals_pending gauge\nharness_approvals_pending %d\n", s.approvals.pendingCount())
	fmt.Fprintf(w, "# TYPE harness_uptime_seconds counter\nharness_uptime_seconds %.0f\n", s.opts.Now().Sub(s.metrics.started).Seconds())
}

// handleUI serves the single-page client.
func (s *Server) handleUI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, uiPage)
}

// writeSSE writes one event record.
func writeSSE(w io.Writer, index int, record string) {
	if index > 0 {
		fmt.Fprintf(w, "id: %d\n", index)
	}
	// One record per data line: the record itself is a single line of JSON,
	// so no escaping is needed.
	_, _ = io.WriteString(w, "data: "+record+"\n\n")
}

// writeJSON writes a JSON response.
func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	encoder := json.NewEncoder(w)
	_ = encoder.Encode(value)
}

// writeError writes a JSON error.
func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]any{"error": message})
}

// decodeBody decodes a JSON request body with a size bound.
func decodeBody(r *http.Request, target any) error {
	if r.Body == nil {
		return fmt.Errorf("a JSON body is required")
	}
	decoder := json.NewDecoder(io.LimitReader(r.Body, 4<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("invalid body: %w", err)
	}
	return nil
}

// metrics are the counters the Prometheus endpoint exposes.
type metrics struct {
	started          time.Time
	runsStarted      atomic.Int64
	runsFinished     atomic.Int64
	runsFailed       atomic.Int64
	runsResumed      atomic.Int64
	eventsSent       atomic.Int64
	workflowsStarted atomic.Int64
	a2aTasks         atomic.Int64
}

// newID returns a short random identifier.
func newID() string { return randomID(12) }
