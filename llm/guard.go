package llm

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// ErrModelNotAllowed marks a request a guarded provider refused because
// its model id is not in the allowlist. No request was sent: the error
// comes from the decorator, not from the endpoint. Callers can test for
// it with errors.Is.
var ErrModelNotAllowed = errors.New("llm: model not allowed")

// ModelNotAllowedError reports a request a guarded provider refused.
//
// It is a distinct type so a caller can read the model and the list back
// without parsing the message, while errors.Is(err, ErrModelNotAllowed)
// stays the cheap check.
type ModelNotAllowedError struct {
	// Model is the model id the request named; empty means the request
	// named none.
	Model string
	// Allowed is the normalized allowlist, in configuration order.
	Allowed []string
}

// Error renders the refusal.
//
// An empty model id is a refusal of its own kind: a provider that falls
// back to its own default model would otherwise turn one unchecked
// request into a call to whatever the endpoint picks.
func (e *ModelNotAllowedError) Error() string {
	allowed := strings.Join(e.Allowed, ", ")
	if e.Model == "" {
		return fmt.Sprintf("llm: request names no model and the allowlist is set (allowed: %s); refusing to use a provider default", allowed)
	}
	return fmt.Sprintf("llm: model %q is not in the allowlist (allowed: %s)", e.Model, allowed)
}

// Unwrap exposes the sentinel for errors.Is.
func (e *ModelNotAllowedError) Unwrap() error { return ErrModelNotAllowed }

// NewGuarded wraps provider so that every request it starts must name a
// model from allowlist.
//
// The allowlist is the deployment's hard constraint ("this installation
// may only call these models"), not a routing preference: a request for
// any other model is refused before it reaches the provider, so nothing
// is sent and no money is spent. The check lives here, in the one method
// the Provider interface defines, because every path — plain chat,
// streaming, structured output through CompleteJSON, background
// compaction and the judge — goes through Chat.
//
// Rules:
//   - An empty (or all-blank) allowlist means "no restriction": the
//     provider is returned unchanged, so a deployment that does not set
//     an allowlist behaves exactly as before.
//   - Entries are compared exactly, after trimming surrounding
//     whitespace from the list entries at construction. Model ids are
//     case-sensitive on every endpoint the harness speaks, so an entry
//     is not matched case-insensitively.
//   - A request with an empty model id is refused. A provider that
//     would substitute its own default model would otherwise bypass the
//     allowlist with one unchecked request.
//   - A nil provider returns nil: there is nothing to guard, and callers
//     that build providers lazily keep their existing nil handling.
func NewGuarded(provider Provider, allowlist []string) Provider {
	if provider == nil {
		return nil
	}
	allowed := normalizeAllowlist(allowlist)
	if len(allowed) == 0 {
		return provider
	}
	return &guardedProvider{provider: provider, allowed: allowed}
}

// normalizeAllowlist trims entries and drops blanks, preserving order so
// an error message matches the configuration.
func normalizeAllowlist(allowlist []string) []string {
	out := make([]string, 0, len(allowlist))
	for _, model := range allowlist {
		model = strings.TrimSpace(model)
		if model == "" {
			continue
		}
		out = append(out, model)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// AllowsModel reports whether model may be requested under allowlist.
//
// It is the predicate NewGuarded enforces, exported so a caller that
// builds a provider outside a registry (the eval judge, for one) can
// report a clear refusal instead of a wrapped request error. An empty
// allowlist allows everything; a non-empty one never allows an empty
// model id.
func AllowsModel(allowlist []string, model string) bool {
	allowed := normalizeAllowlist(allowlist)
	if len(allowed) == 0 {
		return true
	}
	if model == "" {
		return false
	}
	for _, entry := range allowed {
		if model == entry {
			return true
		}
	}
	return false
}

// guardedProvider refuses requests for models outside the allowlist and
// forwards everything else to the wrapped provider.
type guardedProvider struct {
	provider Provider
	allowed  []string
}

// Name forwards the wrapped provider's identifier, so telemetry, the
// event stream and /model keep reporting the endpoint that served the
// request rather than the decorator.
func (p *guardedProvider) Name() string { return p.provider.Name() }

// Chat checks the requested model, then delegates. A refusal never
// touches the wrapped provider.
func (p *guardedProvider) Chat(ctx context.Context, req ChatRequest) (Stream, error) {
	if !p.permits(req.Model) {
		return nil, &ModelNotAllowedError{Model: req.Model, Allowed: append([]string(nil), p.allowed...)}
	}
	return p.provider.Chat(ctx, req)
}

// permits reports whether model is in the allowlist.
func (p *guardedProvider) permits(model string) bool {
	if model == "" {
		return false
	}
	for _, allowed := range p.allowed {
		if model == allowed {
			return true
		}
	}
	return false
}
