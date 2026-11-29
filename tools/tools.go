// Package tools defines the harness tool system, modeled after pi's
// registerTool: a tool is a name, a JSON Schema parameter description and
// an execute function. Built-in tools live alongside user tools in a
// Registry that controls which are exposed to the model.
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/NanQiaoMi/auto-harness/llm"
)

// Update is streamed progress from a long-running tool execution.
type Update struct {
	Content string
}

// Result is the outcome of a tool execution. Content is returned to the
// model verbatim.
type Result struct {
	Content string
	Images  []llm.Image
	IsError bool
	// ExitCode is the command's exit status, for the tools that run
	// commands. It is zero for the tools that do not.
	ExitCode int

	// Structured is the machine-readable form of the result. It is not
	// sent to the model; event consumers and SDK clients can use it
	// without parsing Content.
	Structured json.RawMessage

	// DurationMS is the wall-clock time the whole call took, including
	// retries. The agent fills it in; a tool does not need to set it.
	DurationMS int64
	// Truncated reports that Content was cut to the tool's result limit.
	Truncated bool
	// OriginalBytes is the byte length of Content before truncation. It
	// is set even when the result was not truncated.
	OriginalBytes int
	// ArtifactPath is where the full output was saved when Content was
	// truncated. It is empty when no artifact store was available.
	ArtifactPath string
}

// Tool is a callable tool definition (pi's ToolDefinition + execute).
type Tool struct {
	Name        string
	Label       string
	Description string
	// PromptSnippet is an optional one-liner surfaced in the system prompt.
	PromptSnippet string
	// PromptGuidelines are optional usage rules surfaced to the model.
	PromptGuidelines []string
	// Parameters is a JSON Schema object describing the arguments.
	Parameters map[string]any
	// ReadOnly declares that execution cannot mutate workspace state.
	// The agent skips rollback checkpoints for read-only tools. Unknown
	// extension tools default to false for safety.
	ReadOnly bool
	// Exclusive declares that a call must not run in parallel with its
	// neighbors even when ReadOnly is true. It is for tools that mutate
	// session state rather than the workspace: they can skip a workspace
	// checkpoint, but two calls in one turn must not race.
	Exclusive bool
	// Retryable declares that a failed execution is worth another
	// attempt: the tool talks to something remote, or reads something
	// that may briefly be unavailable.
	//
	// Only the error return triggers a retry. A result with IsError set
	// is the tool's answer (a command exited non-zero, a file is not
	// there) and is returned to the model as it is.
	//
	// Opt in only for tools whose failure is transient and whose effect
	// is idempotent: the agent re-runs the call with the same arguments,
	// so a half-applied mutation would be applied twice.
	Retryable bool
	// Timeout bounds one execution attempt. Zero disables the generic
	// timeout; tools with their own timeout (bash, git, MCP) keep it.
	// A timeout becomes an error result for the model, not a run-level
	// error, and is not retried.
	Timeout time.Duration
	// MaxResultBytes caps the textual Content returned to the model.
	// Zero uses DefaultMaxResultBytes; a negative value disables the
	// cap. The full output is saved to the session artifact store when
	// it is available.
	MaxResultBytes int
	// Execute runs the tool. args is the raw JSON arguments object.
	// onUpdate may be called to stream progress; it may be nil.
	Execute func(ctx context.Context, callID string, args json.RawMessage, onUpdate func(Update)) (Result, error)
	// ResetRetained, when set, discards state the tool keeps between
	// calls, such as a read cache. The agent calls it whenever the
	// earlier result may no longer be in the model's context: at the
	// start of a run, after compaction, and when a request had to be
	// trimmed. A tool without retained state leaves it nil.
	ResetRetained func()
	// Renderers present the call and its result. They are optional:
	// a tool without them is shown with the generic rendering.
	Renderers *Renderers
}

// RenderersOf returns the tool's renderers, merged with the built-in
// ones for its name.
//
// A tool that brings its own renderer keeps it; the built-in one only
// fills the gap. It mirrors pi's withBuiltInRenderers.
func (t *Tool) RenderersOf() *Renderers {
	if t == nil {
		return nil
	}
	return t.Renderers.WithBuiltIn(BuiltInRenderer(t.Name))
}

// Definition converts the tool to its LLM-facing form.
func (t *Tool) Definition() llm.ToolDefinition {
	params := t.Parameters
	if params == nil {
		params = map[string]any{"type": "object", "properties": map[string]any{}}
	}
	return llm.ToolDefinition{
		Name:        t.Name,
		Description: t.Description,
		Parameters:  params,
	}
}

// Registry holds registered tools and the active-tool subset, mirroring
// pi.setActiveTools / getAllTools / getActiveTools.
type Registry struct {
	mu     sync.RWMutex
	tools  map[string]*Tool
	active map[string]bool // nil means "all active"
	// renderers are the renderer resolvers, tried in registration
	// order. They are how an extension takes over the presentation of
	// a tool it does not own.
	renderers []rendererEntry
	// nextRendererID identifies the resolvers, so one can be removed
	// again on a hot reload.
	nextRendererID int
}

// rendererEntry is one registered resolver. The id lets the registry
// remove it again on a hot reload, where a function value cannot be
// compared.
type rendererEntry struct {
	id       int
	resolver RendererResolver
}

func NewRegistry() *Registry {
	return &Registry{tools: map[string]*Tool{}}
}

// Clone returns an independent registry over the same immutable tool
// definitions. The active-tool selection and renderer chain are copied,
// so a delegated agent can replace its workspace-bound tools without
// changing the parent agent.
func (r *Registry) Clone() *Registry {
	if r == nil {
		return NewRegistry()
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	clone := &Registry{
		tools:          make(map[string]*Tool, len(r.tools)),
		nextRendererID: r.nextRendererID,
	}
	for name, tool := range r.tools {
		clone.tools[name] = tool
	}
	if r.active != nil {
		clone.active = make(map[string]bool, len(r.active))
		for name, active := range r.active {
			clone.active[name] = active
		}
	}
	clone.renderers = append([]rendererEntry(nil), r.renderers...)
	return clone
}

// AddRenderer adds a renderer resolver.
//
// The resolvers are chained in registration order, the way pi's
// extension runner chains them: each one may return its own renderers
// or defer to the next, and the registered tool's own renderers are
// the fallback at the end of the chain.
//
// It returns a function that removes the resolver again, so a hot
// reload can undo what the old extension registered.
func (r *Registry) AddRenderer(resolver RendererResolver) func() {
	if resolver == nil {
		return func() {}
	}
	r.mu.Lock()
	r.nextRendererID++
	entry := rendererEntry{id: r.nextRendererID, resolver: resolver}
	r.renderers = append(r.renderers, entry)
	r.mu.Unlock()

	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		for i, e := range r.renderers {
			if e.id == entry.id {
				r.renderers = append(r.renderers[:i], r.renderers[i+1:]...)
				return
			}
		}
	}
}

// ResolveRenderers resolves the renderers of a tool.
//
// The chain runs the registered resolvers in order and ends with the
// tool's own renderers. A resolver that returns nil passes the
// question on.
func (r *Registry) ResolveRenderers(name string) *Renderers {
	r.mu.RLock()
	resolvers := make([]RendererResolver, 0, len(r.renderers))
	for _, e := range r.renderers {
		resolvers = append(resolvers, e.resolver)
	}
	r.mu.RUnlock()

	base := func() *Renderers {
		t, ok := r.Get(name)
		if !ok {
			return nil
		}
		return t.RenderersOf()
	}
	return ResolveRenderers(name, resolvers, base)
}

// Register adds a tool. Duplicate names are rejected.
func (r *Registry) Register(t *Tool) error {
	if t == nil || t.Name == "" {
		return fmt.Errorf("tools: tool must have a name")
	}
	if t.Execute == nil {
		return fmt.Errorf("tools: tool %q has no execute function", t.Name)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.tools[t.Name]; exists {
		return fmt.Errorf("tools: tool %q already registered", t.Name)
	}
	r.tools[t.Name] = t
	return nil
}

// Replace swaps an existing tool definition while preserving its place
// in the active set. It is how a delegated agent installs tools rooted
// at its own worktree without rebuilding extension-provided tools.
func (r *Registry) Replace(t *Tool) error {
	if t == nil || t.Name == "" {
		return fmt.Errorf("tools: tool must have a name")
	}
	if t.Execute == nil {
		return fmt.Errorf("tools: tool %q has no execute function", t.Name)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.tools[t.Name]; !exists {
		return fmt.Errorf("tools: cannot replace unknown tool %q", t.Name)
	}
	r.tools[t.Name] = t
	return nil
}

// Get returns a tool by name.
func (r *Registry) Get(name string) (*Tool, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tools[name]
	return t, ok
}

// Unregister removes a tool by name. It is used when an extension is
// unloaded (hot reload) so its tools disappear from the model's tool
// list. Returns an error if the tool is unknown.
func (r *Registry) Unregister(name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.tools[name]; !ok {
		return fmt.Errorf("tools: no such tool %q", name)
	}
	delete(r.tools, name)
	// The tool may have been pinned as active; drop it from that set so
	// the active subset never names a missing tool. An empty (but
	// non-nil) set means "no tools active" — it must not degrade to
	// "all tools active", which is what a nil set means.
	if r.active != nil {
		delete(r.active, name)
	}
	return nil
}

// SetActiveTools restricts exposure to the named tools. Empty input
// exposes all registered tools.
func (r *Registry) SetActiveTools(names []string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(names) == 0 {
		r.active = nil
		return nil
	}
	active := map[string]bool{}
	for _, n := range names {
		if _, ok := r.tools[n]; !ok {
			return fmt.Errorf("tools: cannot activate unknown tool %q", n)
		}
		active[n] = true
	}
	r.active = active
	return nil
}

// SetActiveToolsExact restricts exposure to exactly the named tools.
// Unlike SetActiveTools, an empty list means no tools, which lets an
// environment profile expose a deliberately tool-free agent.
func (r *Registry) SetActiveToolsExact(names []string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	active := map[string]bool{}
	for _, n := range names {
		if _, ok := r.tools[n]; !ok {
			return fmt.Errorf("tools: cannot activate unknown tool %q", n)
		}
		active[n] = true
	}
	r.active = active
	return nil
}

// GetAllTools returns every registered tool, sorted by name.
func (r *Registry) GetAllTools() []*Tool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*Tool, 0, len(r.tools))
	for _, t := range r.tools {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// ResetRetained clears the per-call state every registered tool keeps,
// such as the read cache. It is a conservative signal: the agent calls
// it when the context that justified the state may no longer exist, so
// a later call must not answer "unchanged" from a result the model can
// no longer see.
func (r *Registry) ResetRetained() {
	if r == nil {
		return
	}
	for _, t := range r.GetAllTools() {
		if t.ResetRetained != nil {
			t.ResetRetained()
		}
	}
}

// IsActive reports whether the named tool is currently exposed to the
// model. It is how the agent decides which tool-specific system-prompt
// rules apply.
func (r *Registry) IsActive(name string) bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if _, ok := r.tools[name]; !ok {
		return false
	}
	if r.active == nil {
		return true
	}
	return r.active[name]
}

// GetActiveTools returns the tools currently exposed to the model.
func (r *Registry) GetActiveTools() []*Tool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.active == nil {
		out := make([]*Tool, 0, len(r.tools))
		for _, t := range r.tools {
			out = append(out, t)
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
		return out
	}
	out := make([]*Tool, 0, len(r.active))
	for name := range r.active {
		out = append(out, r.tools[name])
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Definitions returns the LLM-facing definitions of active tools.
func (r *Registry) Definitions() []llm.ToolDefinition {
	active := r.GetActiveTools()
	defs := make([]llm.ToolDefinition, 0, len(active))
	for _, t := range active {
		defs = append(defs, t.Definition())
	}
	return defs
}
