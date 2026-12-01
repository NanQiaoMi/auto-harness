package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"

	"github.com/NanQiaoMi/auto-harness/jsonout"
	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/perm"
	harnessruntime "github.com/NanQiaoMi/auto-harness/runtime"
	"github.com/NanQiaoMi/auto-harness/serve"
	"github.com/NanQiaoMi/auto-harness/session"
)

const serveUsage = `usage: harness serve [options]

Drives harness runs over HTTP: start a run, follow its event stream, answer
permission questions, read the result.

options:
  -addr <host:port>   listen address (default 127.0.0.1:8080)
  -token <token>      bearer token required on every request (default: $HARNESS_SERVE_TOKEN)
  -workdir <path>     project root for every run (default: current directory)
  -model <id>         model for every run
  -profile <name>     agent profile
  -pack <name>        domain pack
  -no-subagents       disable delegated background agents
  -no-git-checkpoints disable automatic workspace checkpoints
  -runs-dir <path>    run metadata journal directory (default ~/.harness/runs)
  -no-run-log         do not persist run metadata

endpoints:
  POST /v1/runs                     start a run in a new session
  POST /v1/sessions/{id}/runs       continue a saved session (404 unknown, 409 busy)
  GET  /v1/runs/{id}/events         server-sent events (the JSON output stream)
  POST /v1/runs/{id}/abort          stop a run
  POST /v1/runs/{id}/prompt         queue a follow-up message
  GET  /v1/runs, GET /v1/sessions   inventories, including runs from earlier
                                    processes (read-only: 410 on abort/prompt)
  GET  /v1/approvals                permission questions
  POST /v1/approvals/{id}           answer one ({"allow": true|false})
  GET  /healthz, /metrics, /openapi.json, /

Run metadata (id, session, prompt summary, timestamps, status, exit reason and
an event count) is appended to <runs-dir>/runs.jsonl, so a restart still lists
the runs that came before. The event stream itself is not copied: it is already
in the session file. A run still marked running when the process died is
recovered as "interrupted".

The event records are the same shape as ` + "`--mode json`" + `: the harness's own
event names, one JSON object per server-sent event. A question nobody answers
within two minutes is denied, which is the same fail-closed rule the
non-interactive modes use.
`

// runServeCommand handles "harness serve ..." before the main flag parsing.
func runServeCommand(args []string) (int, error) {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	addr := flags.String("addr", serve.DefaultAddr, "listen address")
	token := flags.String("token", os.Getenv("HARNESS_SERVE_TOKEN"), "bearer token")
	workdir := flags.String("workdir", "", "project root")
	model := flags.String("model", "", "model")
	profile := flags.String("profile", "", "agent profile")
	packName := flags.String("pack", "", "domain pack")
	noSubagents := flags.Bool("no-subagents", false, "disable delegated agents")
	noCheckpoints := flags.Bool("no-git-checkpoints", false, "disable checkpoints")
	runsDir := flags.String("runs-dir", serve.DefaultRunsDir(), "run metadata journal directory")
	noRunLog := flags.Bool("no-run-log", false, "disable run metadata persistence")
	if err := flags.Parse(args); err != nil {
		fmt.Fprint(os.Stderr, serveUsage)
		return 1, err
	}
	if flags.NArg() > 0 {
		return 1, fmt.Errorf("usage: harness serve [options]")
	}

	dir := *workdir
	if dir == "" {
		current, err := os.Getwd()
		if err != nil {
			return 1, err
		}
		dir = current
	}
	base := harnessruntime.Options{
		Workdir:          dir,
		Model:            *model,
		Profile:          *profile,
		Pack:             *packName,
		NoSubagents:      *noSubagents,
		NoGitCheckpoints: *noCheckpoints,
	}
	options := serve.Options{Addr: *addr, Token: *token, RunsDir: *runsDir}
	if *noRunLog {
		options.RunsDir = ""
	}
	server := newServeServer(base, options)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *token == "" {
		fmt.Fprintln(os.Stderr, "[warn] serve: no token set; any local process can drive this server")
	}
	if err := server.JournalError(); err != nil {
		// A journal that cannot be opened must not stop the service; it only
		// means a restart will not find these runs.
		fmt.Fprintf(os.Stderr, "[warn] serve: run metadata is not persisted: %v\n", err)
	}
	fmt.Fprintf(os.Stderr, "harness serve: listening on http://%s\n", server.Addr())
	if err := server.ListenAndServe(ctx); err != nil {
		return 1, err
	}
	return 0, nil
}

// newServeServer wires the runtime backend into an HTTP server.
func newServeServer(base harnessruntime.Options, opts serve.Options) *serve.Server {
	backend := &runtimeBackend{base: base}
	opts.Backend = backend
	// Workflows are part of the same service: a client that can follow a
	// run already knows how to follow a workflow.
	opts.Workflows = backend
	return serve.New(opts)
}

// runtimeBackend builds one runtime per run.
//
// A run per runtime keeps the isolation the CLI has: its own session,
// registry, agent and event bus. The base options come from the command
// line; the request may add a model, profile or pack.
type runtimeBackend struct {
	base harnessruntime.Options
}

// Start implements serve.Backend.
func (b *runtimeBackend) Start(ctx context.Context, req serve.StartRequest, approvals serve.Approver, runID string) (serve.Run, error) {
	return b.start(ctx, "", req, approvals, runID)
}

// StartSession implements serve.SessionBackend.
//
// The session is loaded by runtime.Build from Options.SessionID, which is the
// same field `harness -session <id>` sets: a resumed run gets the CLI's load
// path — same transcript, same branch, same model-change entries — rather than
// a second reader of the session format that could drift from it.
func (b *runtimeBackend) StartSession(ctx context.Context, sessionID string, req serve.StartRequest, approvals serve.Approver, runID string) (serve.Run, error) {
	if strings.TrimSpace(sessionID) == "" {
		return nil, fmt.Errorf("%w: an empty session id", serve.ErrSessionNotFound)
	}
	return b.start(ctx, sessionID, req, approvals, runID)
}

// start builds one runtime and starts its run. target is empty for a new
// session and names the saved session to continue otherwise.
func (b *runtimeBackend) start(ctx context.Context, target string, req serve.StartRequest, approvals serve.Approver, runID string) (serve.Run, error) {
	opts := b.base
	// The service has no terminal: questions go to the HTTP approval queue.
	opts.Interactive = false
	opts.Lines = nil
	opts.Approver = &httpApprover{approver: approvals}
	opts.SessionID = target
	if strings.TrimSpace(req.Model) != "" {
		opts.Model = req.Model
	}
	if strings.TrimSpace(req.Profile) != "" {
		opts.Profile = req.Profile
	}
	if strings.TrimSpace(req.Pack) != "" {
		opts.Pack = req.Pack
	}

	rt, err := harnessruntime.Build(ctx, opts)
	if err != nil {
		// A resume of a session that is not there is the client's problem,
		// not a broken server: say so with an identity the HTTP layer can
		// turn into 404, instead of matching on the error text. Other load
		// failures (a corrupt transcript, a missing profile) stay 502.
		if target != "" && errors.Is(err, session.ErrNotFound) {
			return nil, fmt.Errorf("%w: %s", serve.ErrSessionNotFound, target)
		}
		return nil, err
	}
	images, err := loadCLIImages(req.Images)
	if err != nil {
		_ = rt.Close()
		return nil, err
	}

	records := make(chan string, 256)
	lines := newRecordWriter(records)
	writer := jsonout.NewWriter(lines)
	if rt.Redact != nil {
		writer.Redact = rt.Redact.RedactBytes
	}
	if err := writer.WriteHeader(rt.Session, rt.Workdir); err != nil {
		_ = rt.Close()
		return nil, err
	}
	uninstall := writer.Install(rt.Bus)
	runCtx, cancel := context.WithCancel(ctx)
	run := &runtimeRun{
		id:        runID,
		sessionID: sessionID(rt),
		records:   records,
		done:      make(chan struct{}),
		cancel:    cancel,
		rt:        rt,
		writer:    writer,
		lines:     lines,
		uninstall: uninstall,
	}
	go run.main(runCtx, req.Prompt, images)
	return run, nil
}

// sessionID is the run's session identifier.
func sessionID(rt *harnessruntime.Runtime) string {
	if rt == nil || rt.Session == nil {
		return ""
	}
	return rt.Session.Meta.ID
}

// runtimeRun is one live run over the HTTP surface.
type runtimeRun struct {
	id        string
	sessionID string
	records   chan string
	done      chan struct{}
	cancel    context.CancelFunc
	rt        *harnessruntime.Runtime
	writer    *jsonout.Writer
	lines     *recordWriter
	uninstall func()

	mu       sync.Mutex
	result   serve.Result
	finished bool
}

// main is the run itself.
func (r *runtimeRun) main(ctx context.Context, prompt string, images []llm.Image) {
	defer close(r.done)
	result := serve.Result{Finished: true}
	res, err := r.rt.Agent.RunWithImages(ctx, prompt, images)
	aborted := false
	if res != nil {
		result.Text = res.Final
		result.StopReason = string(res.StopReason)
		aborted = res.Cancelled
	}
	if err != nil {
		result.Error = err.Error()
	}
	r.mu.Lock()
	r.result = result
	r.finished = true
	r.mu.Unlock()
	// The settled record is the last one a client needs: it says no more
	// automatic work is coming. Write it before the stream closes.
	_ = r.writer.WriteSettled(aborted)
	r.uninstall()
	r.lines.Close()
	_ = r.rt.Close()
}

func (r *runtimeRun) ID() string             { return r.id }
func (r *runtimeRun) SessionID() string      { return r.sessionID }
func (r *runtimeRun) Records() <-chan string { return r.records }
func (r *runtimeRun) Done() <-chan struct{}  { return r.done }

func (r *runtimeRun) Result() serve.Result {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.result
}

func (r *runtimeRun) Prompt(ctx context.Context, text string) error {
	r.mu.Lock()
	finished := r.finished
	r.mu.Unlock()
	if finished {
		return fmt.Errorf("the run has finished; start a new run")
	}
	return r.rt.Agent.Enqueue(text)
}

func (r *runtimeRun) Abort(reason string) {
	r.cancel()
}

func (r *runtimeRun) Close() error {
	r.cancel()
	return nil
}

// httpApprover answers a permission question over the HTTP queue.
type httpApprover struct {
	approver serve.Approver
}

// Approve implements perm.Approver.
//
// A transport failure denies the call: the run keeps going with the answer
// "no", which is the same outcome a closed stdin produces. Reporting the
// error instead would turn a lost connection into a failed run.
func (a *httpApprover) Approve(ctx context.Context, call perm.Call, rule *perm.Rule) (bool, error) {
	reason := ""
	if rule != nil {
		reason = rule.Reason
	}
	allow, err := a.approver.Ask(ctx, serve.AskRequest{Tool: call.Tool, Reason: reason, Args: call.Args})
	if err != nil {
		return false, nil
	}
	return allow, nil
}

// recordWriter turns the JSONL stream into records.
//
// jsonout writes newline-delimited JSON; the SSE endpoint wants one record at
// a time. Splitting here keeps the writer's contract untouched.
type recordWriter struct {
	records chan string
	mu      sync.Mutex
	buffer  strings.Builder
	closed  bool
}

func newRecordWriter(records chan string) *recordWriter {
	return &recordWriter{records: records}
}

// Write implements io.Writer.
func (w *recordWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return len(data), nil
	}
	w.buffer.Write(data)
	for {
		text := w.buffer.String()
		index := strings.IndexByte(text, '\n')
		if index < 0 {
			break
		}
		line := strings.TrimSpace(text[:index])
		w.buffer.Reset()
		w.buffer.WriteString(text[index+1:])
		if line == "" {
			continue
		}
		select {
		case w.records <- line:
		default:
			// A run that produces records faster than a client reads them
			// must not block the agent.
		}
	}
	return len(data), nil
}

// Close flushes a trailing record and closes the channel.
func (w *recordWriter) Close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	if tail := strings.TrimSpace(w.buffer.String()); tail != "" {
		select {
		case w.records <- tail:
		default:
		}
	}
	w.closed = true
	close(w.records)
}
