// Package agent is the harness core loop, modeled after pi-agent-core:
// a turn loop that streams model output, executes tool calls, and emits
// events at every step so extensions can observe and shape behavior.
package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/NanQiaoMi/auto-harness/contextmgr"
	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/session"
	"github.com/NanQiaoMi/auto-harness/tools"
	"github.com/NanQiaoMi/auto-harness/verify"
)

// DefaultSystemPrompt is used when Config.SystemPrompt is empty.
const DefaultSystemPrompt = `You are a coding agent running inside the auto-harness framework.
You help the user with software tasks by using tools to inspect and modify files,
run commands, and report results.
Be concise and precise. Prefer dedicated file tools over shell commands.
When you are done, reply with a short summary of what changed.`

// Config configures an Agent run loop.
type Config struct {
	Provider     llm.Provider
	Model        string
	SystemPrompt string
	// AgentID identifies this agent in events. The primary agent leaves
	// it empty; a delegated agent receives the orchestrator task ID.
	AgentID string
	// ParentAgentID identifies the delegated agent that started this
	// one, when applicable.
	ParentAgentID string
	// Workspace is the working tree this agent's path tools use.
	Workspace string
	// MaxTokens bounds one completion (provider default when 0).
	MaxTokens int
	// ContextWindow overrides the model's context window for request
	// budgeting. Zero uses the model metadata or the context manager's
	// default.
	ContextWindow int
	// ContextBudget resolves the context window and maximum output for
	// the current model. It lets a model switch update the request
	// budget without rebuilding the agent.
	ContextBudget func(modelID string) (contextWindow, maxOutput int)
	// MaxTurns caps loop iterations (default 25). It is a safety net,
	// not a substitute for the model deciding to stop.
	MaxTurns    int
	Temperature *float64
	Thinking    bool
	// Resolver supplies a provider for a model ID. When set, the agent
	// asks it for a provider on every turn, so switching models can
	// switch providers too (see llm.Registry.ProviderFor).
	Resolver func(modelID string) (llm.Provider, error)
	// ModelLookup resolves model metadata (such as image input support).
	// When nil, llm.Lookup is used.
	ModelLookup func(modelID string) (llm.Model, bool)
	// MaxRetries bounds how many times a failed model request is tried
	// again. Zero means the default (3); a negative value disables
	// retries.
	MaxRetries int
	// RetryBaseDelay is the first backoff delay (default 1s). Each
	// further attempt doubles it.
	RetryBaseDelay time.Duration
	// RetryMaxDelay caps one backoff delay (default 60s).
	RetryMaxDelay time.Duration
	// RateLimitRetries bounds how many times a request that was
	// throttled (HTTP 429) is tried again. Zero means the default (6);
	// a negative value disables these retries. It is separate from
	// MaxRetries so throttling gets a longer budget without making
	// ordinary failures retry more.
	RateLimitRetries int
	// RateLimitRetryBaseDelay is the first backoff for a throttled
	// request that carried no Retry-After header (default 5s). Further
	// attempts double it, jitter is applied, and one delay is capped by
	// RetryMaxDelay.
	RateLimitRetryBaseDelay time.Duration
	// RateLimitRetryBudget caps the total time one request may spend
	// sleeping between throttled attempts (default 2m). The context is
	// still the final word.
	RateLimitRetryBudget time.Duration
	// ToolMaxRetries bounds how many times a failed execution of a tool
	// that declares Retryable is tried again. Zero means the default
	// (1); a negative value disables tool retries.
	ToolMaxRetries int
	// ToolRetryDelay is the backoff before a tool's second attempt; each
	// further attempt doubles it (default 500ms).
	ToolRetryDelay time.Duration
	// MaxRunTokens bounds the tokens one run may spend (input plus
	// output, summed over its requests). Zero means no limit.
	//
	// The check runs between turns, so a run overspends by at most one
	// request: the size of the next request is only known once it is
	// built, and building it is most of the cost. What the run did up
	// to that point is kept in the history, and ErrBudgetExceeded is
	// returned so the caller can say why it stopped.
	MaxRunTokens int
	// Verification says the runtime installed the verification loop.
	// The agent only needs it to add the matching static prompt rules;
	// the loop itself lives outside the kernel.
	Verification bool
	// Guard enables duplicate-call and no-progress detection. Nil
	// disables the guard; the runtime supplies the production default.
	Guard *GuardOptions
	// Artifacts saves the full output of a tool result that exceeds the
	// tool's MaxResultBytes. Nil truncates without keeping a copy.
	Artifacts contextmgr.ArtifactStore
	// PromptCache asks providers to reuse the stable prefix. Nil disables
	// explicit caching; the runtime supplies the production default.
	PromptCache *llm.PromptCacheOptions
	// Fallbacks lists models tried in order when the configured model
	// cannot serve a request. Empty disables fallback.
	Fallbacks []string
	// Health tracks model cooldowns across runs. Nil disables circuit
	// breaking; the runtime shares one tracker between its agents.
	Health *llm.Health
	// MaxRunUSD bounds the estimated cost of one run. Zero means no
	// limit; CostOf must be set to enforce it.
	MaxRunUSD float64
	// CostOf prices one completion for a model. Nil means costs are
	// unknown, so the USD budget cannot be enforced.
	CostOf func(model string, usage llm.Usage) (float64, bool)
	// Plan seeds the task plan before the first turn. It is called only
	// when the todo tool is active, the current branch's plan is empty
	// and the run is a user turn, so an existing plan is never
	// overwritten. A failure is logged and the run continues without a
	// seeded plan.
	Plan func(ctx context.Context, prompt string) error
	// MemoryRecall returns a transient memory block for a user prompt.
	// The block is injected into the request, never the transcript, and
	// after the prompt-cache boundary. Returning an empty string skips
	// it. Nil disables recall.
	MemoryRecall func(ctx context.Context, prompt string) string
}

// Checkpointer creates a rollback point before a mutating tool runs.
// Implementations may treat a non-repository workspace as a no-op, but
// an error vetoes the tool call: losing the rollback guarantee must be
// visible rather than silent.
type Checkpointer interface {
	BeforeTool(ctx context.Context, toolName string, args json.RawMessage) error
}

// Result reports the outcome of one Run.
type Result struct {
	// Final is the last assistant text message.
	Final string
	// Turns counts model completions in this run.
	Turns int
	// Usage accumulates token accounting across the run.
	Usage llm.Usage
	// Cancelled reports whether a hook cancelled the run.
	Cancelled bool
	// Queued counts the follow-up messages this run drained from the
	// queue.
	Queued int
	// Continued reports that a settle handler asked for another run.
	Continued bool
	// BudgetExceeded reports that the run stopped because MaxRunTokens
	// or MaxRunUSD was spent. The history up to that point is kept.
	BudgetExceeded bool
	// CostUSD is the estimated cost of the priced turns in this run.
	// CostKnown is false when no turn could be priced; a partial count
	// stays known, with the unpriced models visible in the request
	// events.
	CostUSD   float64
	CostKnown bool
	// StopReason says why the run ended: completed, max_turns, budget,
	// loop, stalled, aborted or error.
	StopReason StopReason
}

type queuedInput struct {
	text   string
	images []llm.Image
}

// Agent runs the tool-calling loop over a conversation history,
// optionally mirrored to a persistent Session.
type Agent struct {
	cfg   Config
	Tools *tools.Registry
	Bus   *ext.Bus
	// Session, when non-nil, receives every message appended to history.
	Session *session.Session
	// Logf receives non-fatal diagnostics (hook errors, missing tools).
	Logf func(format string, args ...any)
	// Compactor compresses history on Compact when no hook provides
	// replacement messages (see NewSummarizer).
	Compactor Compactor
	// Context sizes and compresses every provider request. It is
	// optional: nil keeps the old behavior.
	Context contextmgr.Builder
	// ContextPolicy, when set, wraps Context before each use.
	//
	// It is how the extension API layers its registered policies over
	// the kernel's builder. It is read on every request rather than
	// captured once, so a hot reload that adds or drops a policy takes
	// effect without rebuilding the agent.
	ContextPolicy func(contextmgr.Builder) contextmgr.Builder
	// Checkpointer snapshots the workspace before mutating tools.
	Checkpointer Checkpointer

	// guard detects repeated calls and stalled runs. Nil means off.
	guard *guard

	history []llm.Message
	// runMemory is the recalled-memory block for the current run. It is
	// transient context: appended to each request after the cache
	// boundary and never written to the session.
	runMemory string

	// queued holds messages a caller submitted while a run was in
	// progress. Run drains them between turns, so a follow-up typed
	// mid-run becomes the next thing the model sees rather than an
	// error or a lost line.
	queued []queuedInput
	// running reports whether a Run is in progress.
	running bool
	// runModel is the model this run degraded to, if any. It stays empty
	// while the configured model serves the run, and resets at the start
	// of each run so the next one starts from the primary again.
	runModel string

	// mu guards the history, the configuration and the queue.
	//
	// A run appends to the history while an outside caller may read
	// it: the RPC server answers "get_messages" while the model is
	// still working, and "set_model" may switch the model mid-run.
	mu sync.Mutex
}

// Compactor turns a long history into a shorter replacement history.
type Compactor func(ctx context.Context, msgs []llm.Message) ([]llm.Message, error)

// NewSummarizer returns a Compactor that replaces the history with a
// single message holding an LLM-generated summary of the conversation.
func NewSummarizer(provider llm.Provider, model string) Compactor {
	return func(ctx context.Context, msgs []llm.Message) ([]llm.Message, error) {
		summary, err := contextmgr.SummarizeOnce(ctx, provider, model, msgs, 2048)
		if err != nil {
			return nil, fmt.Errorf("agent: summarizer: %w", err)
		}
		return []llm.Message{contextmgr.SummaryMessage(summary)}, nil
	}
}

// New creates an Agent. bus and registry must not be nil.
func New(cfg Config, bus *ext.Bus, registry *tools.Registry) *Agent {
	if cfg.MaxTurns <= 0 {
		cfg.MaxTurns = 25
	}
	if cfg.SystemPrompt == "" {
		cfg.SystemPrompt = DefaultSystemPrompt
	}
	if cfg.MaxRetries == 0 {
		cfg.MaxRetries = DefaultMaxRetries
	}
	if cfg.RetryBaseDelay <= 0 {
		cfg.RetryBaseDelay = DefaultRetryBaseDelay
	}
	if cfg.RetryMaxDelay <= 0 {
		cfg.RetryMaxDelay = DefaultRetryMaxDelay
	}
	if cfg.RateLimitRetries == 0 {
		cfg.RateLimitRetries = DefaultRateLimitRetries
	}
	if cfg.RateLimitRetryBaseDelay <= 0 {
		cfg.RateLimitRetryBaseDelay = DefaultRateLimitBaseDelay
	}
	if cfg.RateLimitRetryBudget <= 0 {
		cfg.RateLimitRetryBudget = DefaultRateLimitRetryBudget
	}
	if cfg.ToolRetryDelay <= 0 {
		cfg.ToolRetryDelay = DefaultToolRetryDelay
	}
	var g *guard
	if cfg.Guard != nil {
		g = newGuard(*cfg.Guard)
	}
	return &Agent{cfg: cfg, Bus: bus, Tools: registry, guard: g}
}

// Config returns the agent's effective configuration.
func (a *Agent) Config() Config {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg
}

// SetModel switches the model for subsequent runs. When a resolver is
// installed it also refreshes the provider immediately, so status APIs
// report the same route the next run will use.
func (a *Agent) SetModel(model string) {
	a.mu.Lock()
	a.cfg.Model = model
	// An explicit switch makes any degraded route from the current run
	// obsolete.
	a.runModel = ""
	resolver := a.cfg.Resolver
	a.mu.Unlock()
	if resolver == nil {
		return
	}
	provider, err := resolver(model)
	if err != nil {
		a.mu.Lock()
		if a.cfg.Model == model {
			a.cfg.Provider = nil
		}
		a.mu.Unlock()
		return
	}
	a.mu.Lock()
	if a.cfg.Model == model {
		a.cfg.Provider = provider
	}
	a.mu.Unlock()
}

// SetThinking turns extended thinking on or off for subsequent runs.
func (a *Agent) SetThinking(on bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg.Thinking = on
}

// SetResolver installs a per-model provider resolver, enabling model
// switches that cross providers.
func (a *Agent) SetResolver(fn func(modelID string) (llm.Provider, error)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg.Resolver = fn
}

// SetContextManager installs the request-level context policy.
func (a *Agent) SetContextManager(builder contextmgr.Builder) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.Context = builder
}

// SetPlan installs the initial-plan hook. Nil removes it.
func (a *Agent) SetPlan(fn func(ctx context.Context, prompt string) error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg.Plan = fn
}

// SetMemoryRecall installs the per-prompt memory recall hook. Nil
// removes it.
func (a *Agent) SetMemoryRecall(fn func(ctx context.Context, prompt string) string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg.MemoryRecall = fn
}

// Provider returns the provider currently in use.
func (a *Agent) Provider() llm.Provider {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg.Provider
}

// providerFor returns the provider for the current model: the resolver
// wins when configured (so a model switch can cross providers), otherwise
// the fixed provider.
func (a *Agent) providerFor() (llm.Provider, error) {
	a.mu.Lock()
	model := a.cfg.Model
	a.mu.Unlock()
	return a.providerForModel(model)
}

// providerForModel resolves a provider for a model other than the
// configured one, as routing fallbacks need. Without a resolver only the
// configured model can be served: a fixed provider has no way to know
// which endpoint a fallback model lives on.
func (a *Agent) providerForModel(model string) (llm.Provider, error) {
	a.mu.Lock()
	resolver := a.cfg.Resolver
	configured := a.cfg.Model
	provider := a.cfg.Provider
	a.mu.Unlock()

	if resolver != nil {
		return resolver(model)
	}
	if model != configured {
		return nil, fmt.Errorf("agent: no resolver for fallback model %q", model)
	}
	if provider == nil {
		return nil, fmt.Errorf("agent: no provider configured")
	}
	return provider, nil
}

// Submit hands the agent a message to process after the current turn.
//
// It is how a follow-up typed while the model is working gets in: the
// message is queued rather than rejected, and Run picks it up between
// turns so it lands where a user message belongs — after the assistant
// message and its tool results, never between a tool call and its
// result. When no run is in progress the message starts one.
//
// The bool result reports whether a run was already in progress, so a
// caller can tell "queued" from "started".
func (a *Agent) Submit(ctx context.Context, text string) (queued bool, err error) {
	return a.SubmitWithImages(ctx, text, nil)
}

// SubmitWithImages sends a message with optional image attachments,
// queuing it if a run is already active or starting a run otherwise.
func (a *Agent) SubmitWithImages(ctx context.Context, text string, images []llm.Image) (queued bool, err error) {
	text = strings.TrimSpace(text)
	if text == "" && len(images) == 0 {
		return false, fmt.Errorf("agent: an empty message cannot be submitted")
	}
	// Checking for a live run and claiming the run for this call happen in
	// one critical section. Two concurrent Submits on an idle agent would
	// otherwise both see it idle and start two runs over the same history.
	a.mu.Lock()
	if a.running {
		a.queued = append(a.queued, queuedInput{text: text, images: cloneImages(images)})
		a.mu.Unlock()
		return true, nil
	}
	a.running = true
	a.mu.Unlock()

	// The flag is already raised, so call the body directly; run lowers
	// it when the run ends.
	_, err = a.run(ctx, text, images)
	return false, err
}

// Enqueue queues a message for the next turn, without starting a run
// of its own.
//
// It is for callers that already know a run is active: the RPC server
// tracks that itself, and using Submit there would race with the
// goroutine that has not entered Run yet. A message queued just before
// a run starts is picked up by that run, so the small window between
// "a run was accepted" and "the run began" does not lose input.
func (a *Agent) Enqueue(text string) error {
	return a.EnqueueWithImages(text, nil)
}

// EnqueueWithImages queues a message with optional image attachments.
func (a *Agent) EnqueueWithImages(text string, images []llm.Image) error {
	text = strings.TrimSpace(text)
	if text == "" && len(images) == 0 {
		return fmt.Errorf("agent: an empty message cannot be queued")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.queued = append(a.queued, queuedInput{text: text, images: cloneImages(images)})
	return nil
}

// Queue returns the messages waiting to be processed.
func (a *Agent) Queue() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]string, len(a.queued))
	for i, q := range a.queued {
		if q.text != "" {
			out[i] = q.text
		} else if len(q.images) > 0 {
			out[i] = q.images[0].Placeholder()
		}
	}
	return out
}

// Running reports whether a run is in progress.
func (a *Agent) Running() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.running
}

// takeQueued removes and returns the queued messages.
func (a *Agent) takeQueued() []queuedInput {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := a.queued
	a.queued = nil
	return out
}

// History returns the current conversation history.
func (a *Agent) History() []llm.Message {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]llm.Message, len(a.history))
	copy(out, a.history)
	return out
}

// SetHistory replaces the conversation history (e.g. after resuming a
// session). It does not touch the session file.
func (a *Agent) SetHistory(msgs []llm.Message) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.history = append([]llm.Message(nil), msgs...)
}

// ReloadHistory replaces the history with the current branch of the
// session tree. It is called after a branch switch (/tree) so the
// model sees the branch the user selected.
func (a *Agent) ReloadHistory() {
	if a.Session == nil {
		return
	}
	a.SetHistory(a.Session.Tree().Messages())
}

// maxSettleRounds bounds how many times a settle handler may ask for
// another run. It is a safety net: a handler that always asks would
// keep the agent busy forever and never hand the prompt back.
const maxSettleRounds = 8

// Run executes one user turn: the input is appended to history, then the
// model is called repeatedly (with tool executions in between) until it
// stops requesting tools or MaxTurns is reached.
//
// A run does not end at the first quiet turn. Messages submitted while
// it was working are drained and run next, and a settle handler may
// ask for one more run; agent_settled fires only when none of that is
// left, so a consumer can treat it as "the agent is idle now".
func (a *Agent) Run(ctx context.Context, input string) (*Result, error) {
	return a.RunWithImages(ctx, input, nil)
}

// RunWithImages executes one user turn with optional image attachments.
func (a *Agent) RunWithImages(ctx context.Context, input string, images []llm.Image) (*Result, error) {
	a.mu.Lock()
	a.running = true
	a.mu.Unlock()
	return a.run(ctx, input, images)
}

// run is the body of Run.
//
// The running flag is raised by Run (or by Submit, under the same lock
// as its idle check) and lowered here, because only this
// function knows when the queue is empty: the check and the clear happen
// in one critical section, so a message queued concurrently is either
// drained by this run or seen by a caller that then starts the next one.
func (a *Agent) run(ctx context.Context, input string, images []llm.Image) (*Result, error) {
	// cleared reports that the normal exit already lowered the flag. A
	// run that started in the meantime must not have it lowered again.
	cleared := false
	defer func() {
		a.mu.Lock()
		if !cleared {
			a.running = false
		}
		a.mu.Unlock()
	}()

	// Every user run starts from the configured model. A fallback that
	// carried the previous run stays with that run; a model that is
	// still unhealthy is skipped by the health tracker, not remembered
	// here.
	a.mu.Lock()
	a.runModel = ""
	a.mu.Unlock()

	// input: extensions see the prompt before it becomes a message.
	// A handler may rewrite the text (add context, redact a secret,
	// expand an alias) or deal with it itself, in which case the agent
	// does not run.
	//
	// This is the one place every prompt passes through — the REPL,
	// one-shot, JSON, RPC, a skill and a prompt template all arrive
	// here — so the event cannot be skipped by an entry point that
	// forgets to fire it.
	inputEv := &ext.Event{Type: ext.EventInput, Text: input}
	a.emit(inputEv)
	if inputEv.Cancel {
		// An extension that blocked the prompt owes the user a reason;
		// the run produces no output, so this is the only place it can
		// surface.
		if inputEv.BlockReason != "" && a.Logf != nil {
			a.Logf("input blocked: %s", inputEv.BlockReason)
		}
		return &Result{Cancelled: true, StopReason: StopAborted}, nil
	}
	input = inputEv.Text

	userMsg := llm.Message{Role: llm.RoleUser, Content: input, Images: cloneImages(images)}

	// before_agent_start: extensions may rewrite the message or the
	// system prompt, or cancel the run entirely.
	ev := &ext.Event{
		Type:         ext.EventBeforeAgentStart,
		Message:      &userMsg,
		SystemPrompt: a.Config().SystemPrompt,
	}
	a.emit(ev)
	if ev.Cancel {
		return &Result{Cancelled: true, StopReason: StopAborted}, nil
	}
	a.mu.Lock()
	a.cfg.SystemPrompt = ev.SystemPrompt
	maxTurns := a.cfg.MaxTurns
	a.mu.Unlock()
	if ev.Message != nil {
		userMsg = *ev.Message
	}

	a.append(userMsg)

	// Recall happens against the prompt the user just sent, not against
	// the whole history. The block stays with the run: a queued message
	// or a continuation does not re-run the search.
	memoryBlock := ""
	if recall := a.Config().MemoryRecall; recall != nil && strings.TrimSpace(userMsg.Content) != "" {
		memoryBlock = strings.TrimSpace(recall(ctx, userMsg.Content))
	}
	a.mu.Lock()
	a.runMemory = memoryBlock
	a.mu.Unlock()

	// The initial plan is written before the first turn, so the model
	// sees <todo_state> from the start instead of planning only after
	// its first tool call. It is a one-time seed: a branch that already
	// has a plan is work in progress and is never overwritten here. A
	// failed plan call is a warning, not a reason to stop the run.
	if plan := a.Config().Plan; plan != nil && a.Tools != nil && a.Tools.IsActive("todo") &&
		a.Session != nil && strings.TrimSpace(userMsg.Content) != "" && len(a.Session.Todos()) == 0 {
		if err := plan(ctx, userMsg.Content); err != nil && a.Logf != nil {
			a.Logf("initial plan: %v", err)
		}
	}

	res := &Result{StopReason: StopCompleted}
	if a.guard != nil {
		a.guard.reset()
	}
	// A new run starts from full tool results: anything cached by the
	// previous run describes context the model may no longer hold.
	if a.Tools != nil {
		a.Tools.ResetRetained()
	}

	// A message queued just before this run began belongs to it: the
	// caller accepted it while a run was starting.
	for _, q := range a.takeQueued() {
		a.append(llm.Message{Role: llm.RoleUser, Content: q.text, Images: cloneImages(q.images)})
		res.Queued++
	}

	// One low-level run: the turns until the model stops asking for
	// tools. A queued message or a settle handler may start another.
	// The returned reason says why this low-level run ended.
	runTurns := func() (StopReason, error) {
		completed := false
		for turn := 0; turn < maxTurns; turn++ {
			if err := ctx.Err(); err != nil {
				return StopAborted, err
			}
			// The budget is checked before a turn, so a run that already
			// spent its allowance does not start a request it cannot
			// afford.
			if budget := a.Config().MaxRunTokens; budget > 0 && res.Usage.Total() >= budget {
				res.BudgetExceeded = true
				return StopBudget, fmt.Errorf("%w (spent %d of %d tokens over %d turns)",
					ErrBudgetExceeded, res.Usage.Total(), budget, res.Turns)
			}
			// The USD limit is checked on the same boundary. Only priced
			// turns count: an unpriced model cannot be stopped honestly,
			// so the run continues and the report says the cost is
			// unknown.
			if limit := a.Config().MaxRunUSD; limit > 0 && res.CostKnown && res.CostUSD >= limit {
				res.BudgetExceeded = true
				return StopBudget, fmt.Errorf("%w (estimated $%.4f of $%.2f over %d turns)",
					ErrBudgetExceeded, res.CostUSD, limit, res.Turns)
			}
			res.Turns++
			a.emit(&ext.Event{Type: ext.EventTurnStart})

			assistantMsg, usage, req, err := a.complete(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return StopAborted, err
				}
				return StopError, err
			}
			res.Usage.Add(usage)
			// Cost is accumulated whenever a price source exists, so the
			// budget check and the caller's report see the same number.
			// Enforcement still needs MaxRunUSD to be set.
			if costCfg := a.Config(); costCfg.CostOf != nil {
				if cost, known := costCfg.CostOf(req.Model, usage); known {
					res.CostUSD += cost
					res.CostKnown = true
				}
			}

			a.append(assistantMsg)
			if assistantMsg.Content != "" {
				res.Final = assistantMsg.Content
			}

			// Execute requested tool calls (if any).
			toolMessages := a.executeToolCalls(ctx, assistantMsg.ToolCalls)
			for _, toolMsg := range toolMessages {
				a.append(toolMsg)
			}

			// The guard sees the turn after all its tool results exist:
			// a reminder must never land between a call and its result.
			var outcome guardOutcome
			if a.guard != nil {
				outcome = a.guard.observeTurn(assistantMsg.ToolCalls, toolMessages, a.Tools)
			}

			// turn_end: extensions may append entries (e.g. reminders)
			// or force an extra turn. The queue is drained here too: a
			// message typed while the tools ran belongs after their
			// results, never between a call and its result.
			turnEv := &ext.Event{
				Type:     ext.EventTurnEnd,
				Continue: len(assistantMsg.ToolCalls) > 0,
				Request:  req,
				Ctx:      ctx,
			}
			guardReminder := outcome.Reminder != ""
			if guardReminder {
				turnEv.Messages = append(turnEv.Messages, llm.Message{
					Role: llm.RoleUser, Content: outcome.Reminder,
				})
			}
			if outcome.Report != nil {
				a.emit(&ext.Event{Type: ext.EventGuardTriggered, Guard: outcome.Report})
			}
			a.emit(turnEv)
			externalMessages := len(turnEv.Messages) > 0
			if guardReminder && len(turnEv.Messages) == 1 {
				externalMessages = false
			}
			for _, injected := range turnEv.Messages {
				a.append(injected)
			}
			if externalMessages && outcome.Stop == "" && a.guard != nil {
				// Every injected message except the guard's own reminder
				// is new information; give the run a fresh stall window.
				a.guard.noteExternalInput()
			}
			if outcome.Stop != "" {
				return outcome.Stop, nil
			}
			if queued := a.takeQueued(); len(queued) > 0 {
				for _, q := range queued {
					a.append(llm.Message{Role: llm.RoleUser, Content: q.text, Images: cloneImages(q.images)})
					res.Queued++
				}
				if a.guard != nil {
					a.guard.noteExternalInput()
				}
				continue
			}
			if turnEv.Continue {
				continue
			}
			completed = true
			break
		}
		if !completed {
			return StopMaxTurns, nil
		}
		return StopCompleted, nil
	}

	// The settle boundary is bounded: a handler that asks for another
	// run every time would otherwise keep the agent busy forever, and
	// the user would never get the prompt back.
	settleRounds := 0

	for {
		a.emit(&ext.Event{Type: ext.EventAgentStart})
		runReason, runErr := runTurns()
		res.StopReason = runReason
		a.emit(&ext.Event{Type: ext.EventAgentEnd, Usage: res.Usage})
		if runErr != nil {
			// An aborted run has no settle boundary to offer: it goes
			// straight to the notification. A run stopped by its budget
			// is not aborted — the user did not cancel it — so a status
			// integration can tell the two apart.
			a.emit(&ext.Event{
				Type:       ext.EventAgentSettled,
				Aborted:    ctx.Err() != nil,
				StopReason: string(res.StopReason),
			})
			return res, runErr
		}

		// A guard stop is terminal: no queued work and no settle handler
		// gets to restart a run that was just stopped for looping or
		// stalling.
		if runReason == StopLoop || runReason == StopStalled {
			a.emit(&ext.Event{Type: ext.EventAgentSettled, StopReason: string(res.StopReason)})
			return res, nil
		}

		// Queued messages start another run, so agent_end is not the
		// last word.
		if queued := a.takeQueued(); len(queued) > 0 {
			appendQueued(a, res, queued)
			if a.guard != nil {
				a.guard.noteExternalInput()
			}
			continue
		}

		// agent_before_settle: the last chance to add work. A handler
		// that appends messages or asks for a continuation gets another
		// run; otherwise the run is over.
		more := false
		if settleRounds < maxSettleRounds {
			settleEv := &ext.Event{Type: ext.EventAgentBeforeSettle, Ctx: ctx}
			a.emit(settleEv)
			added := len(settleEv.Messages) > 0
			for _, injected := range settleEv.Messages {
				a.append(injected)
			}
			if added && a.guard != nil {
				a.guard.noteExternalInput()
			}
			if settleEv.Continue || added {
				settleRounds++
				res.Continued = true
				more = true
			}
		} else {
			res.StopReason = StopLoop
			if a.Logf != nil {
				a.Logf("agent_before_settle: stopped after %d continuations", settleRounds)
			}
		}
		if more {
			continue
		}

		// The run is over when nothing is queued. Checking the queue and
		// clearing the running flag happen in one critical section, so a
		// message that arrives concurrently cannot be lost: Enqueue sees
		// either a live run (which drains it here) or a clear flag (and
		// its caller starts the next run).
		a.mu.Lock()
		if len(a.queued) == 0 {
			a.running = false
			cleared = true
			a.mu.Unlock()
			a.emit(&ext.Event{
				Type:       ext.EventAgentSettled,
				Aborted:    ctx.Err() != nil,
				StopReason: string(res.StopReason),
			})
			return res, nil
		}
		queued := a.queued
		a.queued = nil
		a.mu.Unlock()
		appendQueued(a, res, queued)
		if a.guard != nil {
			a.guard.noteExternalInput()
		}
	}
}

// appendQueued adds the queued messages to history as user messages.
func appendQueued(a *Agent, res *Result, queued []queuedInput) {
	for _, q := range queued {
		a.append(llm.Message{Role: llm.RoleUser, Content: q.text, Images: cloneImages(q.images)})
		res.Queued++
	}
}

// Drain runs whatever is queued, without a prompt of its own, until the
// queue is empty.
//
// It covers the moment a run ends: a message can be queued after the
// run's last drain and before it returns, and nothing else would pick it
// up. A caller that queues input from another goroutine (a REPL whose
// main loop keeps reading) calls this once its run returns.
func (a *Agent) Drain(ctx context.Context) error {
	for {
		a.mu.Lock()
		if len(a.queued) == 0 {
			a.mu.Unlock()
			return nil
		}
		first := a.queued[0]
		a.queued = a.queued[1:]
		a.mu.Unlock()

		if _, err := a.RunWithImages(ctx, first.text, first.images); err != nil {
			return err
		}
	}
}

// complete performs one model completion, streaming events as they
// arrive, and returns the assembled assistant message.
//
// The third result describes the request for the observers that need
// it: the provider, the model, the tool count, the stop reason, the
// token usage and the elapsed time. It carries no content.
func (a *Agent) complete(ctx context.Context) (llm.Message, llm.Usage, ext.Request, error) {
	// context hook: extensions may rewrite the outgoing context.
	rawHistory := a.History()
	ctxEv := &ext.Event{Type: ext.EventContext, Messages: rawHistory}
	a.emit(ctxEv)
	messages := ctxEv.Messages

	// The configuration is read as a snapshot: a model switch that
	// lands while the request is being built applies to the next turn,
	// not halfway through this one.
	cfg := a.Config()
	toolDefs := a.Tools.Definitions()
	window, maxOut := a.contextLimits(cfg)

	// Tool-specific rules are part of the static system prompt. They
	// follow the active set, so a profile that excludes the tool (or a
	// delegated agent, whose registry has it removed) does not get
	// instructions for a tool it cannot call.
	systemPrompt := cfg.SystemPrompt
	if a.Tools != nil && a.Tools.IsActive("todo") {
		systemPrompt += "\n\n" + tools.TodoPromptRules
	}
	if a.Tools != nil && (a.Tools.IsActive("webfetch") || a.Tools.IsActive("websearch")) {
		systemPrompt += "\n\n" + tools.WebPromptRules
	}
	if a.Tools != nil && (a.Tools.IsActive("memory_search") || a.Tools.IsActive("memory_write") ||
		a.Tools.IsActive("memory_forget")) {
		systemPrompt += "\n\n" + tools.MemoryPromptRules
	}
	if a.Tools != nil && (a.Tools.IsActive("knowledge_search") || a.Tools.IsActive("knowledge_ingest") ||
		a.Tools.IsActive("knowledge_list")) {
		systemPrompt += "\n\n" + tools.KnowledgePromptRules
	}
	if a.Tools != nil && (a.Tools.IsActive("grep") || a.Tools.IsActive("repo_map") ||
		a.Tools.IsActive("apply_patch")) {
		systemPrompt += "\n\n" + tools.CodePromptRules
	}
	if a.Tools != nil && a.Tools.IsActive("document") {
		systemPrompt += "\n\n" + tools.DocumentPromptRules
	}
	if a.Tools != nil && a.Tools.IsActive("tool_forge") {
		systemPrompt += "\n\n" + tools.ToolForgePromptRules
	}
	if cfg.Verification {
		systemPrompt += "\n\n" + verify.PromptRules
	}

	// The plan block is transient per-request context. It is shared by
	// the summarizer (so a capsule keeps the plan current at compaction
	// time) and the tail injection below (so the live state always
	// wins).
	todoBlock := ""
	if a.Tools != nil && a.Tools.IsActive("todo") && a.Session != nil {
		todoBlock = a.Session.TodoContext()
	}

	a.mu.Lock()
	contextBuilder := a.Context
	policy := a.ContextPolicy
	observer, _ := a.Context.(contextmgr.UsageObserver)
	memoryBlock := a.runMemory
	a.mu.Unlock()
	// The extension policies wrap the kernel's builder. A policy may
	// replace compaction entirely, so it is applied here rather than
	// baked in when the agent is built.
	if policy != nil {
		contextBuilder = policy(contextBuilder)
	}
	if contextBuilder != nil {
		result, err := contextBuilder.Build(ctx, contextmgr.Input{
			SystemPrompt:    systemPrompt,
			Messages:        messages,
			Tools:           toolDefs,
			Model:           cfg.Model,
			ContextWindow:   window,
			MaxOutputTokens: maxOut,
			State:           todoBlock,
		})
		if err != nil {
			if a.Logf != nil {
				a.Logf("context: %v", err)
			}
		} else {
			messages = result.Messages
			for _, warning := range result.Warnings {
				if a.Logf != nil {
					a.Logf("context: %s", warning)
				}
			}
			if result.Compacted || result.Trimmed || len(result.Artifacts) > 0 {
				// The outgoing request may no longer carry a tool result
				// the model read earlier. A repeated read must return
				// the content instead of "unchanged".
				if a.Tools != nil {
					a.Tools.ResetRetained()
				}
			}
			if result.Compacted && result.NewHistory != nil {
				// A context hook may have injected transient messages;
				// they must not be persisted into the session.
				if sameHistory(ctxEv.Messages, rawHistory) {
					a.SetHistory(result.NewHistory)
					a.recordContextCompaction(result)
					a.emit(&ext.Event{
						Type:     ext.EventSessionCompact,
						Messages: result.NewHistory,
						Data: map[string]any{
							"automatic":    true,
							"tokensBefore": result.TokensBefore,
							"tokensAfter":  result.TokensAfter,
							"promptBudget": result.PromptBudget,
							"summary":      result.Summary,
							"artifacts":    result.Artifacts,
							"warnings":     result.Warnings,
						},
					})
				} else if a.Logf != nil {
					a.Logf("context: compaction not persisted because a context hook rewrote the transcript")
				}
			}
		}
	}

	// The cache boundary is the history before any transient tail block.
	// Recalled memory and the todo state change between runs; putting a
	// breakpoint after them would write a fresh cache entry instead of
	// reading the old one.
	stableMessages := len(messages)

	// Recalled memory and the current plan are transient context: they
	// belong to this request, not to the transcript. Injecting them
	// after the context builder means a compaction cannot summarize
	// them away, and they are never persisted. Appending to a copy also
	// keeps the history slice of the context hook untouched.
	if memoryBlock != "" {
		messages = appendTailMessage(messages, memoryBlock)
	}
	if todoBlock != "" {
		messages = appendTailMessage(messages, todoBlock)
	}

	var promptCache *llm.PromptCacheOptions
	if cfg.PromptCache.IsEnabled() {
		options := *cfg.PromptCache
		options.StableMessages = stableMessages
		promptCache = &options
	}
	req := llm.ChatRequest{
		Model:       cfg.Model,
		System:      systemPrompt,
		Messages:    messages,
		Tools:       toolDefs,
		MaxTokens:   cfg.MaxTokens,
		Temperature: cfg.Temperature,
		Thinking:    cfg.Thinking,
		PromptCache: promptCache,
	}
	// The request tries the run's current model, then the routing
	// fallbacks. Transient failures are retried on the same model first
	// (see retry.go); only an error that will not heal there moves on.
	msg, usage, info, err := a.completeWithFallback(ctx, req, a.modelCandidates())
	if err != nil {
		return llm.Message{}, usage, info, err
	}
	// Calibrate the context estimate against what the provider says the
	// prompt actually cost. Cache reads and writes are part of the
	// prompt even though the neutral usage shape reports them apart from
	// InputTokens.
	if observer != nil {
		if promptTokens := usage.InputTokens + usage.CacheReadTokens + usage.CacheWriteTokens; promptTokens > 0 {
			observer.ObserveUsage(promptTokens)
		}
	}

	// message_end: extensions may replace the final message.
	endEv := &ext.Event{Type: ext.EventMessageEnd, Message: &msg}
	a.emit(endEv)
	if endEv.Message != nil {
		msg = *endEv.Message
	}
	return msg, usage, info, nil
}

// streamOnce performs one model request and streams it into msg.
//
// The second result reports whether any content reached the
// transcript: a failure after that point cannot be retried without
// showing the answer twice, so the caller must report it instead.
func (a *Agent) streamOnce(ctx context.Context, provider llm.Provider, req llm.ChatRequest, msg *llm.Message, usage *llm.Usage, info *ext.Request) (streamed bool, err error) {
	stream, err := provider.Chat(ctx, req)
	if err != nil {
		return false, fmt.Errorf("agent: provider chat: %w", err)
	}
	defer stream.Close()

	a.emit(&ext.Event{Type: ext.EventMessageStart})

	for {
		ev, err := stream.Recv()
		if err == io.EOF {
			return streamed, nil
		}
		if err != nil {
			return streamed, fmt.Errorf("agent: stream: %w", err)
		}
		switch ev.Type {
		case llm.EventTextDelta:
			streamed = true
			msg.Content += ev.Text
			a.emit(&ext.Event{Type: ext.EventMessageUpdate, Text: ev.Text})
		case llm.EventThinkingDelta:
			// Thinking output is surfaced to extensions but not kept in
			// the transcript (models do not expect it back).
			streamed = true
			a.emit(&ext.Event{Type: ext.EventMessageUpdate, Text: ev.Text, Data: map[string]any{"thinking": true}})
		case llm.EventToolCall:
			msg.ToolCalls = append(msg.ToolCalls, *ev.ToolCall)
		case llm.EventDone:
			if ev.Message != nil {
				*msg = *ev.Message
			}
			*usage = ev.Usage
			info.StopReason = ev.StopReason
		}
	}
}

// ContextStatus reports the active context budget and the last
// automatic compaction. The second result is false when no inspector
// is installed.
func (a *Agent) ContextStatus() (contextmgr.Status, bool) {
	cfg := a.Config()
	messages := a.History()
	tools := a.Tools.Definitions()
	window, maxOut := a.contextLimits(cfg)

	a.mu.Lock()
	builder := a.Context
	policy := a.ContextPolicy
	a.mu.Unlock()
	if policy != nil {
		builder = policy(builder)
	}
	inspector, ok := builder.(contextmgr.Inspector)
	if !ok {
		return contextmgr.Status{}, false
	}
	return inspector.Status(contextmgr.Input{
		SystemPrompt:    cfg.SystemPrompt,
		Messages:        messages,
		Tools:           tools,
		Model:           cfg.Model,
		ContextWindow:   window,
		MaxOutputTokens: maxOut,
	}), true
}

// contextLimits returns the effective window and output reservation. An
// explicit completion cap wins over the model metadata, because that is
// the amount the provider is actually allowed to generate.
func (a *Agent) contextLimits(cfg Config) (window, maxOut int) {
	window = cfg.ContextWindow
	maxOut = cfg.MaxTokens
	if cfg.ContextBudget == nil {
		return window, maxOut
	}
	modelWindow, modelMaxOut := cfg.ContextBudget(cfg.Model)
	if window <= 0 && modelWindow > 0 {
		window = modelWindow
	}
	if maxOut <= 0 && modelMaxOut > 0 {
		maxOut = modelMaxOut
	}
	return window, maxOut
}

// executeWithRetry runs a tool, trying again when it failed with an
// error and declared itself retryable.
//
// The retry is bounded and backed off, and it stops when the run is
// cancelled: a tool that is retried while the user is pressing Ctrl+C
// only delays the abort. Only the error return is retried — a Result
// with IsError set is the tool's answer, and re-running it would be
// second-guessing the tool rather than repairing a transient failure.
func (a *Agent) executeWithRetry(ctx context.Context, t *tools.Tool, call *llm.ToolCall, onUpdate func(tools.Update)) tools.Result {
	cfg := a.Config()
	attempts := cfg.ToolMaxRetries
	if attempts == 0 {
		attempts = DefaultToolMaxRetries
	}
	base := cfg.ToolRetryDelay
	if base <= 0 {
		base = DefaultToolRetryDelay
	}
	// The cap is the same one the model retries use: a user who set it
	// meant "no single backoff longer than this".
	ceiling := cfg.RetryMaxDelay
	if ceiling <= 0 {
		ceiling = DefaultRetryMaxDelay
	}

	var err error
	for attempt := 0; ; attempt++ {
		var result tools.Result
		result, err = a.callTool(ctx, t, call, onUpdate)
		if err == nil {
			return result
		}
		if !t.Retryable || attempt >= attempts || ctx.Err() != nil {
			break
		}
		delay := retryDelay(base, ceiling, attempt+1)
		a.emit(&ext.Event{
			Type:   ext.EventRetry,
			Reason: fmt.Sprintf("tool %s: %v", call.Name, err),
			Data: map[string]any{
				"tool":        call.Name,
				"attempt":     attempt + 1,
				"maxAttempts": attempts,
				"delayMs":     delay.Milliseconds(),
			},
		})
		if !sleepCtx(ctx, delay) {
			break
		}
	}
	return tools.Result{Content: fmt.Sprintf("tool %s failed: %v", call.Name, err), IsError: true}
}

// callTool runs one attempt with the tool's optional timeout.
//
// A timeout is the tool's answer for this call, not an infrastructure
// failure: it becomes an IsError result and is not retried. The parent
// context's cancellation still wins, so a user abort is not reported as
// a tool timeout.
func (a *Agent) callTool(ctx context.Context, t *tools.Tool, call *llm.ToolCall, onUpdate func(tools.Update)) (tools.Result, error) {
	if t.Timeout <= 0 {
		return t.Execute(ctx, call.ID, call.Arguments, onUpdate)
	}
	callCtx, cancel := context.WithTimeout(ctx, t.Timeout)
	defer cancel()

	result, err := t.Execute(callCtx, call.ID, call.Arguments, onUpdate)
	if callCtx.Err() != context.DeadlineExceeded || ctx.Err() != nil {
		return result, err
	}

	content := result.Content
	if content != "" {
		content += "\n\n"
	}
	content += fmt.Sprintf("[tool timed out after %s; the output above may be partial]", t.Timeout)
	return tools.Result{
		Content:    content,
		Images:     result.Images,
		IsError:    true,
		ExitCode:   result.ExitCode,
		Structured: result.Structured,
	}, nil
}

// executeTool runs one tool call and returns the tool-result message.
func (a *Agent) executeTool(ctx context.Context, call *llm.ToolCall) llm.Message {
	started := time.Now()
	a.emit(&ext.Event{Type: ext.EventToolExecutionStart, ToolCall: call})

	// tool_call: extensions may patch the arguments or block the call
	// (pi's permission gate lives here).
	callEv := &ext.Event{Type: ext.EventToolCall, ToolCall: call}
	a.emit(callEv)
	if callEv.Block {
		result := tools.Result{
			Content: fmt.Sprintf("tool call blocked: %s", callEv.BlockReason),
			IsError: true,
		}
		result.OriginalBytes = len(result.Content)
		result.DurationMS = time.Since(started).Milliseconds()
		resCopy := result
		a.emit(&ext.Event{Type: ext.EventToolResult, ToolCall: call, ToolResult: &resCopy})
		a.emit(&ext.Event{Type: ext.EventToolExecutionEnd, ToolCall: call, ToolResult: &result})
		return llm.Message{
			Role:       llm.RoleTool,
			Content:    result.Content,
			ToolCallID: call.ID,
			IsError:    true,
		}
	}
	// The arguments may have been patched by a handler.
	if callEv.ToolCall != nil {
		*call = *callEv.ToolCall
	}

	var result tools.Result
	t, ok := a.Tools.Get(call.Name)
	if !ok {
		result = tools.Result{
			Content: fmt.Sprintf("unknown tool %q", call.Name),
			IsError: true,
		}
	} else if err := tools.ValidateArguments(t.Parameters, call.Arguments); err != nil {
		result = tools.Result{
			Content: fmt.Sprintf("invalid arguments for %s: %v", call.Name, err),
			IsError: true,
		}
	} else {
		onUpdate := func(u tools.Update) {
			a.emit(&ext.Event{Type: ext.EventToolExecutionUpdate, ToolCall: call, Text: u.Content})
		}
		allowed := true
		if a.Checkpointer != nil && !t.ReadOnly {
			if err := a.Checkpointer.BeforeTool(ctx, call.Name, call.Arguments); err != nil {
				result = tools.Result{
					Content: fmt.Sprintf(
						"refusing to run mutating tool %s because the workspace checkpoint failed: %v",
						call.Name, err),
					IsError: true,
				}
				allowed = false
			}
		}
		if allowed {
			result = a.executeWithRetry(ctx, t, call, onUpdate)
		}
	}

	if t != nil {
		result = a.finalizeToolResult(ctx, t, call, result)
	} else {
		result.OriginalBytes = len(result.Content)
	}
	result.DurationMS = time.Since(started).Milliseconds()

	resCopy := result
	a.emit(&ext.Event{Type: ext.EventToolResult, ToolCall: call, ToolResult: &resCopy})
	a.emit(&ext.Event{Type: ext.EventToolExecutionEnd, ToolCall: call, ToolResult: &result})

	return llm.Message{
		Role:       llm.RoleTool,
		Content:    result.Content,
		Images:     cloneImages(result.Images),
		ToolCallID: call.ID,
		IsError:    result.IsError,
	}
}

// appendTailMessage returns a copy of messages with one transient
// user message at the end. The copy is deliberate: the input may be
// the agent's history slice, and appending in place could overwrite
// the next message the history grows into.
func appendTailMessage(messages []llm.Message, content string) []llm.Message {
	out := make([]llm.Message, len(messages), len(messages)+1)
	copy(out, messages)
	return append(out, llm.Message{Role: llm.RoleUser, Content: content})
}

func cloneImages(images []llm.Image) []llm.Image {
	if len(images) == 0 {
		return nil
	}
	out := make([]llm.Image, len(images))
	copy(out, images)
	return out
}

func hasMessageImages(msgs []llm.Message) bool {
	for _, m := range msgs {
		if len(m.Images) > 0 {
			return true
		}
	}
	return false
}

// modelInfo resolves metadata for any model, using the injected lookup
// first (the runtime's registry) and the built-in catalog second. An
// unknown model reports false; callers treat its capabilities as
// undeclared rather than unsupported.
func modelInfo(cfg Config, model string) (llm.Model, bool) {
	if model == "" {
		return llm.Model{}, false
	}
	if cfg.ModelLookup != nil {
		return cfg.ModelLookup(model)
	}
	if m, ok := llm.Lookup(model); ok && m != nil {
		return *m, true
	}
	return llm.Model{}, false
}

func modelSupportsImages(cfg Config, model string) bool {
	m, ok := modelInfo(cfg, model)
	if !ok {
		return true
	}
	return m.SupportsImage()
}

// Compact compresses the history (session_before_compact /
// session_compact). A hook handler may supply replacement messages via
// e.Messages; otherwise the built-in Compactor runs; without either it
// is an error.
//
// When a session is attached, the compaction is also recorded in the
// session tree, so a reloaded session rebuilds the same context: the
// summary stands in for the compacted messages.
func (a *Agent) Compact(ctx context.Context) error {
	ev := &ext.Event{Type: ext.EventSessionBeforeCompact, Messages: a.History()}
	a.emit(ev)
	if ev.Cancel {
		return nil
	}
	msgs := ev.Messages
	// A handler that leaves Messages untouched (same slice) is not a
	// replacement; only hook-provided changes or the Compactor apply.
	if sameHistory(msgs, a.history) {
		msgs = nil
	}
	if msgs == nil {
		if a.Compactor == nil {
			return fmt.Errorf("agent: no compaction provider (set Agent.Compactor or handle session_before_compact)")
		}
		compacted, err := a.Compactor(ctx, a.History())
		if err != nil {
			return err
		}
		msgs = compacted
	}
	a.SetHistory(msgs)
	a.recordCompaction(msgs)
	a.emit(&ext.Event{
		Type:     ext.EventSessionCompact,
		Messages: msgs,
		Data:     map[string]any{"automatic": false},
	})
	return nil
}

// recordCompaction writes a compaction entry to the session tree when
// the compacted history starts with a summary and the agent has a
// session.
//
// The retained range is the messages that follow the summary in the
// compacted history; the entry that follows them in the tree is the
// first kept one.
func (a *Agent) recordCompaction(msgs []llm.Message) {
	if a.Session == nil || len(msgs) == 0 {
		return
	}
	summary := stripCompactionPrefix(msgs[0].Content)
	firstKept := findKeptStart(a.Session.Tree().Branch(), msgs[1:])
	if firstKept == "" && len(msgs) > 1 {
		if a.Logf != nil {
			a.Logf("session compaction: retained messages could not be located on the current branch; compaction was not persisted")
		}
		return
	}
	if err := a.Session.Compaction(summary, firstKept, 0); err != nil && a.Logf != nil {
		a.Logf("session compaction: %v", err)
	}
}

// recordContextCompaction persists an automatic compaction. The
// summary is stored without its display prefix: the session tree adds
// the prefix back when it builds model context.
func (a *Agent) recordContextCompaction(result contextmgr.Result) {
	if a.Session == nil || len(result.NewHistory) == 0 {
		return
	}
	firstKept := findKeptStart(a.Session.Tree().Branch(), result.NewHistory[1:])
	if firstKept == "" && len(result.NewHistory) > 1 {
		if a.Logf != nil {
			a.Logf("session compaction: retained messages could not be located on the current branch; compaction was not persisted")
		}
		return
	}
	if err := a.Session.Compaction(result.Summary, firstKept, result.TokensBefore); err != nil && a.Logf != nil {
		a.Logf("session compaction: %v", err)
	}
}

// findKeptStart finds the session entry that begins the retained
// sequence. It matches a whole suffix, so repeated message text cannot
// make a compaction point point at the wrong entry.
func findKeptStart(entries []*session.Entry, kept []llm.Message) string {
	if len(kept) == 0 {
		return ""
	}
	var messages []*session.Entry
	for _, e := range entries {
		if e.Type == session.EntryMessage && e.Message != nil {
			messages = append(messages, e)
		}
	}
	if len(messages) < len(kept) {
		return ""
	}
	for start := len(messages) - len(kept); start >= 0; start-- {
		ok := true
		for i := range kept {
			if !sameMessage(*messages[start+i].Message, kept[i]) {
				ok = false
				break
			}
		}
		if ok {
			return messages[start].ID
		}
	}
	return ""
}

func sameMessage(a, b llm.Message) bool {
	da, _ := json.Marshal(a)
	db, _ := json.Marshal(b)
	return bytes.Equal(da, db)
}

func stripCompactionPrefix(s string) string {
	return contextmgr.StripSummaryPrefix(s)
}

// sameHistory reports whether two message slices hold identical content.
func sameHistory(a, b []llm.Message) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		da, _ := json.Marshal(a[i])
		db, _ := json.Marshal(b[i])
		if !bytes.Equal(da, db) {
			return false
		}
	}
	return true
}

// AppendMessage adds a message to the conversation.
//
// It is how a feature outside the agent — the "!" shell shortcut, an
// extension — puts something in front of the model without going
// through a tool call.
func (a *Agent) AppendMessage(msg llm.Message) {
	a.append(msg)
}

// append adds a message to history and mirrors it to the session.
//
// The history is guarded: a run appends to it while an outside caller
// — the RPC server, an extension — may read it.
func (a *Agent) append(msgs ...llm.Message) {
	a.mu.Lock()
	a.history = append(a.history, msgs...)
	a.mu.Unlock()
	if a.Session != nil {
		if err := a.Session.Append(msgs...); err != nil && a.Logf != nil {
			a.Logf("session append: %v", err)
		}
	}
}

// emit dispatches a hook event, logging handler errors without aborting
// the run (matching pi's fire-and-collect semantics).
func (a *Agent) emit(e *ext.Event) {
	if a.Bus == nil {
		return
	}
	cfg := a.Config()
	ext.SetDelegation(e, cfg.AgentID, cfg.ParentAgentID, cfg.Workspace)
	if err := a.Bus.Emit(e); err != nil && a.Logf != nil {
		a.Logf("hook %s: %v", e.Type, err)
	}
}

// maxParallelTools bounds how many read-only calls run at once.
//
// The cap is small on purpose: the point is to stop five independent
// reads from being serialized, not to saturate the machine. A model
// that asks for fifty reads should not open fifty file handles.
const maxParallelTools = 4

// executeToolCalls runs the calls of one assistant message and returns
// their result messages, in the order the model asked for them.
//
// Consecutive read-only calls run in parallel: they cannot observe each
// other's effects, so serializing them only costs time. Everything else
// runs in order, because a mutating call and whatever follows it are
// ordered — a write followed by a read of the same file must see the
// write, and two mutations of one file must not interleave.
//
// The result order is the call order, never the completion order: the
// tool messages answer specific call IDs, and a provider expects them
// in the order its calls appeared.
func (a *Agent) executeToolCalls(ctx context.Context, calls []llm.ToolCall) []llm.Message {
	out := make([]llm.Message, len(calls))

	for i := 0; i < len(calls); {
		if !a.canRunInParallel(&calls[i]) {
			out[i] = a.executeTool(ctx, &calls[i])
			i++
			continue
		}
		// Take the longest run of read-only calls starting here.
		end := i
		for end < len(calls) && a.canRunInParallel(&calls[end]) {
			end++
		}
		batch := calls[i:end]
		if len(batch) == 1 {
			out[i] = a.executeTool(ctx, &calls[i])
			i = end
			continue
		}

		results := make([]llm.Message, len(batch))
		limit := make(chan struct{}, maxParallelTools)
		var wg sync.WaitGroup
		for j := range batch {
			j := j
			wg.Add(1)
			limit <- struct{}{}
			go func() {
				defer wg.Done()
				defer func() { <-limit }()
				// &batch[j] is &calls[i+j], so an argument patched
				// by a hook is visible in the history entry, exactly
				// as in the serial path.
				results[j] = a.executeTool(ctx, &batch[j])
			}()
		}
		wg.Wait()
		for j := range results {
			out[i+j] = results[j]
		}
		i = end
	}
	return out
}

// canRunInParallel reports whether a call may run beside its neighbors.
//
// A tool is parallel-safe when it is registered and declared read-only.
// An unknown tool is not: it is cheap to answer and running it beside
// others would only make the error harder to reason about.
func (a *Agent) canRunInParallel(call *llm.ToolCall) bool {
	t, ok := a.Tools.Get(call.Name)
	return ok && t.ReadOnly && !t.Exclusive
}
