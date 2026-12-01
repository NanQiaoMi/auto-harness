package main

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/NanQiaoMi/auto-harness/config"
	harnessruntime "github.com/NanQiaoMi/auto-harness/runtime"
	"github.com/NanQiaoMi/auto-harness/serve"
	"github.com/NanQiaoMi/auto-harness/workflow"
)

// StartWorkflow implements serve.WorkflowBackend.
//
// The definition arrives inline. A workflow built here gets its own runtime —
// the agent steps need one — and its state directory is the user's workflow
// store, so a run started over HTTP can be resumed from the CLI with the same
// run id.
func (b *runtimeBackend) StartWorkflow(ctx context.Context, request serve.StartWorkflowRequest, approvals serve.Approver, runID string) (serve.Run, error) {
	definition, err := workflow.Parse(request.Definition)
	if err != nil {
		return nil, err
	}
	rt, err := harnessruntime.Build(ctx, b.base)
	if err != nil {
		return nil, err
	}
	runCtx, cancel := context.WithCancel(ctx)
	records := make(chan string, 256)
	lines := newRecordWriter(records)

	engine, err := workflow.New(workflow.Options{
		Definition: definition,
		Runner:     &workflowRunner{rt: rt, workdir: rt.Workdir},
		Approvals:  &httpWorkflowApprover{approver: approvals},
		Dir:        config.Dir() + "/workflows",
		RunID:      runID,
		OnEvent: func(event workflow.Event) {
			encoded, encodeErr := json.Marshal(event)
			if encodeErr != nil {
				return
			}
			_, _ = lines.Write(append(encoded, '\n'))
		},
	})
	if err != nil {
		cancel()
		_ = rt.Close()
		lines.Close()
		return nil, err
	}
	run := &workflowServeRun{
		id:        runID,
		sessionID: sessionID(rt),
		records:   records,
		done:      make(chan struct{}),
		cancel:    cancel,
		engine:    engine,
		lines:     lines,
		rt:        rt,
	}
	go run.main(runCtx)
	return run, nil
}

// workflowServeRun is one workflow driven by the HTTP server.
type workflowServeRun struct {
	id        string
	sessionID string
	records   chan string
	done      chan struct{}
	cancel    context.CancelFunc
	engine    *workflow.Engine
	lines     *recordWriter
	rt        *harnessruntime.Runtime

	mu     sync.Mutex
	result serve.Result
}

// main executes the workflow.
func (r *workflowServeRun) main(ctx context.Context) {
	defer close(r.done)
	state, err := r.engine.Run(ctx)
	result := serve.Result{Finished: true}
	if state != nil {
		result.StopReason = state.Status
		result.Error = state.Error
		result.Finished = state.Finished()
		result.Text = summariseWorkflow(state)
	}
	if err != nil && result.Error == "" {
		result.Error = err.Error()
	}
	r.mu.Lock()
	r.result = result
	r.mu.Unlock()
	r.lines.Close()
	_ = r.rt.Close()
}

// summariseWorkflow renders one line per step for the result text.
func summariseWorkflow(state *workflow.RunState) string {
	text := fmt.Sprintf("%s: %s", state.Workflow, state.Status)
	for _, step := range state.Steps {
		text += fmt.Sprintf("\n%s %s", step.ID, step.Status)
	}
	return text
}

func (r *workflowServeRun) ID() string             { return r.id }
func (r *workflowServeRun) SessionID() string      { return r.sessionID }
func (r *workflowServeRun) Records() <-chan string { return r.records }
func (r *workflowServeRun) Done() <-chan struct{}  { return r.done }

func (r *workflowServeRun) Result() serve.Result {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.result
}

// Prompt refuses: a workflow's steps are fixed when it starts.
func (r *workflowServeRun) Prompt(ctx context.Context, text string) error {
	return fmt.Errorf("a workflow takes no follow-up prompts")
}

func (r *workflowServeRun) Abort(reason string) {
	r.engine.Cancel(reason)
	r.cancel()
}

func (r *workflowServeRun) Close() error {
	r.cancel()
	return nil
}

// httpWorkflowApprover answers an approval gate over HTTP.
type httpWorkflowApprover struct {
	approver serve.Approver
}

// Approve implements workflow.Approver.
func (a *httpWorkflowApprover) Approve(ctx context.Context, step workflow.Step, message string) (bool, error) {
	allowed, err := a.approver.Ask(ctx, serve.AskRequest{
		Tool:   "workflow:" + step.ID,
		Reason: message,
	})
	if err != nil {
		// Fail closed: an unanswered gate is a denial, not a crashed run.
		return false, nil
	}
	return allowed, nil
}
