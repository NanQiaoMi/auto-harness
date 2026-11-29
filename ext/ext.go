// Package ext is the extension system, modeled after pi's ExtensionAPI:
// extensions subscribe to lifecycle/agent hooks via an event bus and
// register tools and slash commands. Everything the harness does emits
// events here, so extensions can observe and shape behavior without
// patching the core.
package ext

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/NanQiaoMi/auto-harness/contextmgr"
	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/tools"
)

// ContextBuilder is the request-level context policy the agent runs
// before every provider call (budgeting, compaction, artifact
// externalization). It is contextmgr.Builder under a name the extension
// API can use without dragging the whole package into extension code.
type ContextBuilder = contextmgr.Builder

// EventType identifies a hook. Names mirror pi's event names where the
// concepts match.
type EventType string

const (
	// Session lifecycle
	EventSessionStart    EventType = "session_start"
	EventSessionShutdown EventType = "session_shutdown"

	// Agent lifecycle
	EventBeforeAgentStart EventType = "before_agent_start" // may modify Message / SystemPrompt
	EventAgentStart       EventType = "agent_start"
	EventAgentEnd         EventType = "agent_end"

	// EventAgentBeforeSettle is the last actionable boundary of a run:
	// the turns are over, but more work may still follow. A handler may
	// append Messages and set Continue to run again. Retries and queued
	// messages have already been dealt with, so this sees the repaired
	// conversation.
	EventAgentBeforeSettle EventType = "agent_before_settle"

	// EventAgentSettled is final and notification-only: no automatic
	// work is left, so a status integration can report idle. A run that
	// was aborted goes straight from agent_end to here, skipping
	// agent_before_settle.
	EventAgentSettled EventType = "agent_settled"

	// EventRetry fires when a failed model request or tool call is about
	// to be tried again. Reason is the error; Data carries "attempt",
	// "maxAttempts" and "delayMs", plus "tool" for a tool retry.
	EventRetry EventType = "retry"

	// EventFallback fires when routing moves a request from one model to
	// the next candidate, or skips a candidate it cannot use. Reason says
	// why; Data carries "from", "to", "skipped" (true when the next
	// candidate was never tried) and "exhausted" (true when no candidate
	// is left).
	EventFallback EventType = "fallback"

	// Turn lifecycle (a turn is one model completion + its tool executions)
	EventTurnStart EventType = "turn_start"
	EventTurnEnd   EventType = "turn_end" // may set Continue / append Messages

	// EventRequestStart fires when a model request begins. It carries
	// the request's facts — provider, model, tool count — so an
	// observer can measure one request without patching the provider.
	EventRequestStart EventType = "request_start"

	// Message streaming
	EventMessageStart  EventType = "message_start"
	EventMessageUpdate EventType = "message_update"
	EventMessageEnd    EventType = "message_end" // may replace Message

	// Tool execution
	EventToolExecutionStart  EventType = "tool_execution_start"
	EventToolExecutionUpdate EventType = "tool_execution_update"
	EventToolResult          EventType = "tool_result"
	EventToolExecutionEnd    EventType = "tool_execution_end"
	// EventToolCall fires before a tool runs. It may modify the tool
	// arguments in place and block the call (pi's tool_call hook).
	EventToolCall EventType = "tool_call"

	// EventTodoUpdate fires after the agent changes its task plan. Data
	// carries a todo.State under the "todo" key. It is a notification,
	// not a veto: by the time it fires the snapshot is already saved.
	EventTodoUpdate EventType = "todo_update"

	// EventVerification fires when the verification loop starts and
	// finishes a round of project checks. Data carries a verify.Report
	// under the "verification" key; the report's Phase says which
	// boundary it marks. It is a notification, not a veto.
	EventVerification EventType = "verification"

	// EventGuardTriggered fires when the run guard warns about a
	// repeated tool call or a stalled run, or stops the run. The Guard
	// field carries the reason and the action.
	EventGuardTriggered EventType = "guard_triggered"

	// Context assembly (may replace Messages before a provider call)
	EventContext EventType = "context"

	// Compaction lifecycle
	EventSessionBeforeCompact EventType = "session_before_compact"
	EventSessionCompact       EventType = "session_compact"

	// EventSessionBeforeSwitch fires before the runtime replaces the
	// session with a new one. Reason carries what asked for it ("new").
	// A handler may cancel it with Cancel.
	EventSessionBeforeSwitch EventType = "session_before_switch"

	// EventSessionBeforeFork fires before /fork or /clone writes a new
	// session file. Reason is "fork" or "clone"; EntryID is the entry
	// the new session branches from. A handler may cancel it with
	// Cancel.
	EventSessionBeforeFork EventType = "session_before_fork"

	// EventSessionBeforeTree fires before /tree moves the session to
	// another branch. EntryID is the target entry, and Data["from"] is
	// the branch being left. A handler may cancel the move with Cancel.
	EventSessionBeforeTree EventType = "session_before_tree"

	// EventProjectTrust fires before a project's own resources load:
	// its extensions, MCP servers, permission rules, prompt templates
	// and skills.
	//
	// Only extensions from the trusted scope participate (the built-ins,
	// the config's extension command and directories, and
	// ~/.harness/extensions): a project's own extensions have not
	// loaded yet, and must not, until the decision is made. A handler
	// sets Trusted to "yes" or "no" to own the decision; leaving it
	// empty lets the built-in resolution continue (saved decision,
	// config, prompt). Remember persists the decision.
	EventProjectTrust EventType = "project_trust"

	// EventInput fires at the start of every run, with the prompt the
	// agent is about to receive.
	//
	// A handler may rewrite the prompt by setting Text, or deal with
	// it itself by setting Cancel — the agent then does not run. The
	// event fires inside Agent.Run, so every prompt passes through it,
	// including the ones a skill or a prompt template produced. It is
	// therefore the prompt as the model would see it, not the raw line
	// the user typed: the "/" command registry and the "!" shortcut
	// are handled before a run starts.
	EventInput EventType = "input"

	// EventUserBash fires when the user runs a shell command through
	// the "!" shortcut. A handler may block the command.
	EventUserBash EventType = "user_bash"
)

// GuardReport describes a guard_triggered event.
type GuardReport struct {
	// Reason is "repeat" for a duplicate call or "stall" for a run
	// without progress.
	Reason string `json:"reason"`
	// Action is "remind" for a warning or "stop" for the end of the run.
	Action string `json:"action"`
	// Tool is the repeated tool on a repeat event.
	Tool string `json:"tool,omitempty"`
	// Count is how often the repeated call appeared in the window.
	Count int `json:"count,omitempty"`
	// Turns is the number of consecutive unproductive turns on a stall
	// event.
	Turns int `json:"turns,omitempty"`
	// StopReason is the run's stop reason on a stop event.
	StopReason string `json:"stopReason,omitempty"`
	// Message is a short human-readable explanation.
	Message string `json:"message,omitempty"`
}

// Event is a hook payload. Handlers mutate fields in place; which fields
// are meaningful for each event type is documented on the EventType.
type Event struct {
	Type   EventType
	Reason string // session_start/shutdown reason: startup/new/resume/reload...

	// Message is the message being produced/consumed (mutable on
	// before_agent_start, message_end, input).
	Message *llm.Message

	// SystemPrompt is mutable on before_agent_start.
	SystemPrompt string

	// Text carries delta content for message_update /
	// tool_execution_update, and the prompt for input (mutable: a
	// handler may rewrite it).
	Text string

	// ToolCall / ToolResult are set on tool execution events.
	ToolCall   *llm.ToolCall
	ToolResult *tools.Result

	// Messages is the context slice for EventContext (mutable) and the
	// entries appended for EventTurnEnd.
	Messages []llm.Message

	// Cancel asks the caller to abort the guarded operation. On input it
	// means the handler dealt with the prompt itself, so the agent must
	// not run it.
	Cancel bool

	// Block stops the guarded operation from running (tool_call). The
	// BlockReason explains why, and is reported back to the model.
	Block bool
	// BlockReason is the message shown when a call is blocked.
	BlockReason string

	// Continue asks the agent loop to run another turn (turn_end) or
	// another low-level run (agent_before_settle).
	Continue bool

	// Aborted reports that a run ended because it was cancelled
	// (agent_settled).
	Aborted bool
	// StopReason is the run-level stop reason on agent_settled:
	// completed, max_turns, budget, loop, stalled, aborted or error.
	StopReason string
	// Guard is set on guard_triggered.
	Guard *GuardReport

	// Usage accumulates token accounting on agent_end.
	Usage llm.Usage

	// Request describes the model request a turn made. It is set on
	// request_start and turn_end, so an observer can measure one request
	// without patching the provider.
	Request Request

	// Data is an escape hatch for extension-specific payloads.
	Data map[string]any

	// Ctx is the run context for the boundary events that may run work
	// of their own (turn_end, agent_before_settle). It lets a handler
	// stop that work when the run is cancelled. It is nil on
	// notification-only events and is never serialized.
	Ctx context.Context `json:"-"`

	// SessionID is the session a switch moves to
	// (session_before_switch). It is empty when the switch starts a
	// fresh session.
	SessionID string
	// EntryID is the entry a fork or a tree move is anchored at
	// (session_before_fork, session_before_tree).
	EntryID string

	// BashCommand is the command the user ran through the "!"
	// shortcut (user_bash).
	BashCommand string
	// ExcludeFromContext reports that the command's output must not
	// reach the model (the "!!" shortcut).
	ExcludeFromContext bool

	// Cwd is the project directory a trust decision is about
	// (project_trust).
	Cwd string
	// Trusted is a project_trust handler's decision: "yes", "no", or
	// empty for undecided. An undecided handler leaves the built-in
	// resolution to continue.
	Trusted string
	// Remember asks the runtime to persist a trust decision, so the
	// project is not asked about again.
	Remember bool
}

// Request describes one model request.
//
// The fields are the facts about a request that are safe to record:
// names and counts, never the prompt, the completion or the tool
// arguments.
type Request struct {
	// Provider is the provider that served the request.
	Provider string
	// Model is the requested model.
	Model string
	// Tools is the number of tools offered to the model.
	Tools int
	// StopReason is the provider's normalized stop reason.
	StopReason string
	// Usage is the request's token accounting.
	Usage llm.Usage
	// Duration is how long the request took.
	Duration time.Duration
}

// Handler processes an event. Returning an error does not stop dispatch;
// errors are collected and returned by Emit.
//
// Handlers are not necessarily called from one goroutine. Tool events
// (tool_call, tool_execution_*, tool_result) can arrive concurrently
// when the model asks for several read-only calls in one message, so a
// handler that keeps state must guard it. Events that mark a boundary
// (agent_*, turn_*, message_*, request_*, session_*) are sequential
// with the run that emitted them.
type Handler func(e *Event) error

type subscription struct {
	id      int
	handler Handler
}

// Bus dispatches events to handlers in subscription order (pi runs
// handlers in load order then registration order).
type Bus struct {
	mu       sync.RWMutex
	handlers map[EventType][]subscription
	nextID   int
}

func NewBus() *Bus {
	return &Bus{handlers: map[EventType][]subscription{}}
}

// On subscribes a handler and returns an unsubscribe function.
func (b *Bus) On(t EventType, h Handler) (unsubscribe func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextID++
	id := b.nextID
	b.handlers[t] = append(b.handlers[t], subscription{id: id, handler: h})
	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		subs := b.handlers[t]
		for i, s := range subs {
			if s.id == id {
				b.handlers[t] = append(subs[:i], subs[i+1:]...)
				return
			}
		}
	}
}

// Emit dispatches an event to all handlers of its type in order. Dispatch
// continues past handler errors so one bad extension cannot starve the
// others; the joined error is returned to the caller.
func (b *Bus) Emit(e *Event) error {
	b.mu.RLock()
	subs := append([]subscription(nil), b.handlers[e.Type]...)
	b.mu.RUnlock()
	var errs []error
	for _, s := range subs {
		if err := s.handler(e); err != nil {
			errs = append(errs, fmt.Errorf("ext: handler for %s: %w", e.Type, err))
		}
	}
	return errors.Join(errs...)
}

// EmitGate dispatches an event that gates an operation and reports
// whether the operation may proceed.
//
// Unlike Emit, a handler error does not veto: only an explicit Cancel
// does. A handler that failed to decide has not said "no", and the
// caller decides whether to surface the error.
func (b *Bus) EmitGate(e *Event) (proceed bool, err error) {
	err = b.Emit(e)
	return !e.Cancel, err
}

// HandlerCount returns the number of handlers for an event type.
func (b *Bus) HandlerCount(t EventType) int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.handlers[t])
}

// Command is a REPL slash command (pi.registerCommand).
type Command struct {
	Description string
	Handler     func(ctx context.Context, args string) error
}

// CommandRegistry holds slash commands.
type CommandRegistry struct {
	mu   sync.RWMutex
	cmds map[string]*Command
}

func NewCommandRegistry() *CommandRegistry {
	return &CommandRegistry{cmds: map[string]*Command{}}
}

// Register adds a command. Duplicate names get a numeric suffix
// ("review" -> "review:1"), matching pi's behavior. Returns the final name.
func (r *CommandRegistry) Register(name string, c *Command) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	final := name
	for i := 1; ; i++ {
		if _, exists := r.cmds[final]; !exists {
			break
		}
		final = fmt.Sprintf("%s:%d", name, i)
	}
	r.cmds[final] = c
	return final
}

// Get returns a command by name.
func (r *CommandRegistry) Get(name string) (*Command, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.cmds[name]
	return c, ok
}

// Unregister removes a command by name. It is used when an extension is
// unloaded (hot reload). Returns an error if the command is unknown.
func (r *CommandRegistry) Unregister(name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.cmds[name]; !ok {
		return fmt.Errorf("ext: no such command %q", name)
	}
	delete(r.cmds, name)
	return nil
}

// List returns command names sorted alphabetically.
func (r *CommandRegistry) List() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.cmds))
	for n := range r.cmds {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// API is the object extensions receive (pi.ExtensionAPI equivalent).
// It exposes exactly the surfaces extensions should build on.
type API struct {
	Bus      *Bus
	Tools    *tools.Registry
	Commands *CommandRegistry
	// Models is the provider registry. It is optional: an API built
	// without one cannot register protocols.
	Models *llm.Registry

	// scopes tracks what each extension registered, so the manager can
	// undo it on reload.
	scopes scopeStack
	// scopeSeq numbers the scopes, so each one has an identity.
	scopeSeq int

	mu       sync.Mutex
	model    string
	thinking bool
	// contextPolicies are the context builders extensions registered,
	// in registration order.
	contextPolicies []contextPolicy
}

// contextPolicy is one registered request-level context policy.
type contextPolicy struct {
	// owner identifies the registering extension, so a reload can drop
	// exactly its entries.
	owner string
	// build wraps the kernel's builder. It receives the builder the
	// layers below it produced and returns the one to use.
	build func(next ContextBuilder) ContextBuilder
}

// NewAPI creates an extension API wired to the given registries.
func NewAPI(bus *Bus, reg *tools.Registry, cmds *CommandRegistry) *API {
	return &API{Bus: bus, Tools: reg, Commands: cmds}
}

// On subscribes to a hook event. The subscription is recorded in the
// current extension scope, so it is removed automatically on reload.
func (a *API) On(t EventType, h Handler) (unsubscribe func()) {
	unsub := a.Bus.On(t, h)
	if sc := a.currentScope(); sc != nil {
		sc.recordUnsubscribe(unsub)
	}
	return unsub
}

// RegisterTool adds a tool (pi.registerTool). The tool is recorded in
// the current extension scope, so it is removed automatically on reload.
func (a *API) RegisterTool(t *tools.Tool) error {
	if err := a.Tools.Register(t); err != nil {
		return err
	}
	if sc := a.currentScope(); sc != nil {
		sc.recordTool(a.toolName(t))
	}
	return nil
}

// RegisterToolRenderer adds a renderer resolver (pi's
// registerToolRenderer).
//
// The resolver decides how a tool's calls and results are shown. It
// may return its own renderers, or call next to get the ones the
// remaining resolvers — and finally the registered tool — would use.
// The resolvers run in registration order.
//
// The resolver is recorded in the current extension scope, so it is
// removed automatically on reload: a reloaded extension must not end
// up with its renderer registered twice.
func (a *API) RegisterToolRenderer(resolver tools.RendererResolver) {
	remove := a.Tools.AddRenderer(resolver)
	if sc := a.currentScope(); sc != nil {
		sc.recordUnsubscribe(remove)
	}
}

// RegisterCommand adds a slash command (pi.registerCommand). Returns the
// final name (possibly suffixed on collision). The command is recorded in
// the current extension scope, so it is removed automatically on reload.
func (a *API) RegisterCommand(name string, c *Command) string {
	final := a.Commands.Register(name, c)
	if sc := a.currentScope(); sc != nil {
		sc.recordCommand(final)
	}
	return final
}

// SetModel switches the active model (pi.setModel).
func (a *API) SetModel(model string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.model = model
}

// Model returns the active model set via SetModel, if any.
func (a *API) Model() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.model
}

// SetThinking toggles extended thinking (pi.setThinkingLevel minimal).
func (a *API) SetThinking(on bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.thinking = on
}

// Thinking reports whether extended thinking is requested.
func (a *API) Thinking() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.thinking
}

// RegisterProtocol adds a wire protocol the model registry can build
// (llm.Registry.RegisterProtocol).
//
// It is how an extension serves an API shape the kernel does not
// compile in: register the protocol, register the models that use it,
// and a model switch routes to it like any built-in one. The
// registration is removed automatically on reload.
func (a *API) RegisterProtocol(name string, build func(llm.ProviderConfig) (llm.Provider, error)) error {
	if a.Models == nil {
		return fmt.Errorf("ext: this harness has no model registry to register protocol %q on", name)
	}
	unregister, err := a.Models.RegisterProtocol(name, build)
	if err != nil {
		return err
	}
	if sc := a.currentScope(); sc != nil {
		sc.recordUnsubscribe(unregister)
	}
	return nil
}

// RegisterModel adds model metadata (context window, output limit,
// protocol) so the model can be selected and budgeted.
func (a *API) RegisterModel(m llm.Model) {
	if a.Models != nil {
		a.Models.RegisterModel(m)
	}
}

// UseContextPolicy registers a request-level context policy.
//
// The kernel's own builder (budgeting, automatic compaction, artifact
// externalization) is the innermost layer. Each registered policy wraps
// it: the policy may rewrite the messages before the kernel sees them,
// replace the result afterwards, or skip the kernel entirely. The
// policies run in registration order — the first registered is the
// outermost and sees the request first.
//
// A policy is how an extension replaces compaction without patching the
// agent: return a builder that ignores next and does its own thing.
func (a *API) UseContextPolicy(build func(next ContextBuilder) ContextBuilder) error {
	if build == nil {
		return fmt.Errorf("ext: a context policy needs a builder")
	}
	owner := ""
	if sc := a.currentScope(); sc != nil {
		owner = sc.id
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.contextPolicies = append(a.contextPolicies, contextPolicy{owner: owner, build: build})
	return nil
}

// ContextBuilder wraps the kernel's builder with every registered
// policy. It returns next unchanged when no policy is registered, so the
// agent keeps its default path.
func (a *API) ContextBuilder(next ContextBuilder) ContextBuilder {
	a.mu.Lock()
	policies := append([]contextPolicy(nil), a.contextPolicies...)
	a.mu.Unlock()
	if len(policies) == 0 {
		return next
	}
	for i := len(policies) - 1; i >= 0; i-- {
		next = policies[i].build(next)
	}
	return next
}

// dropContextPolicies removes the policies an extension registered. It
// is what a reload needs: a reloaded extension must not stack its
// policy twice.
func (a *API) dropContextPolicies(owner string) {
	if owner == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	kept := a.contextPolicies[:0]
	for _, p := range a.contextPolicies {
		if p.owner != owner {
			kept = append(kept, p)
		}
	}
	a.contextPolicies = kept
}
