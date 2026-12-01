package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// The ask tool exposes a whole agent run as one MCP call. A run can take
// minutes, while the client wants a bounded answer, so the call carries an
// optional per-invocation budget on top of the caller's own context.

const (
	// DefaultAskTimeout is the fallback budget when an embedder leaves both
	// AskToolOptions.DefaultTimeout and AskToolOptions.MaxTimeout unset.
	DefaultAskTimeout = 2 * time.Minute

	// DefaultAskToolName is the tool name used when AskToolOptions.Name is
	// empty.
	DefaultAskToolName = "ask_harness"
)

// AskToolOptions configures an ask tool: one prompt in, one final answer out.
type AskToolOptions struct {
	// Name is the tool name. Empty means DefaultAskToolName.
	Name string
	// Title and Description are the protocol metadata. Empty values use
	// defaults that describe an agent run.
	Title       string
	Description string
	// DefaultTimeout is the budget used when timeout_seconds is omitted,
	// zero or negative. A non-positive value means DefaultAskTimeout.
	DefaultTimeout time.Duration
	// MaxTimeout caps timeout_seconds. A larger request is clamped to this
	// value and the result says so. A non-positive value means
	// DefaultTimeout. The default never exceeds the maximum after
	// normalization.
	MaxTimeout time.Duration
	// Ask runs one prompt with the supplied context and returns the final
	// answer. It should stop when ctx is done; the tool bounds the context
	// with its per-call timeout.
	Ask func(ctx context.Context, prompt string) (string, error)
}

// askReport is the structuredContent of an ask call that was clamped, timed
// out or rejected before it ran. Successful unclamped calls keep the plain
// text result they had before this tool grew a timeout argument.
type askReport struct {
	Error            string  `json:"error,omitempty"`
	Message          string  `json:"message,omitempty"`
	TimeoutSeconds   float64 `json:"timeout_seconds,omitempty"`
	RequestedSeconds float64 `json:"requested_timeout_seconds,omitempty"`
	DefaultSeconds   float64 `json:"default_timeout_seconds"`
	MaxSeconds       float64 `json:"max_timeout_seconds"`
	Clamped          bool    `json:"clamped,omitempty"`
}

// askBudget is the result of interpreting timeout_seconds.
type askBudget struct {
	// budget is the duration actually given to context.WithTimeout.
	budget time.Duration
	// requestedSeconds is the explicit value from timeout_seconds. It is
	// zero for an omitted, zero or negative argument. It stays a float so
	// an absurd request can be reported without overflowing a Duration.
	requestedSeconds float64
	// explicit says the caller passed a positive timeout_seconds.
	explicit bool
	// clamped says the requested value exceeded the server maximum.
	clamped bool
}

// NewAskTool builds a tool that runs one prompt to completion under a
// per-call deadline.
//
// timeout_seconds is optional. Omitted, zero and negative values use the
// server default; a value above MaxTimeout is clamped to MaxTimeout and the
// result carries a note. Non-integer values are tool-level errors, not
// panics. The call runs in a child goroutine so the tool can answer at the
// deadline even when the agent has not returned yet; the derived context is
// cancelled on the way out so a context-aware run unwinds.
func NewAskTool(opts AskToolOptions) ServerTool {
	if opts.Name == "" {
		opts.Name = DefaultAskToolName
	}
	if opts.Title == "" {
		opts.Title = "Run the harness agent"
	}
	if opts.DefaultTimeout <= 0 {
		opts.DefaultTimeout = DefaultAskTimeout
	}
	if opts.MaxTimeout <= 0 {
		opts.MaxTimeout = opts.DefaultTimeout
	}
	if opts.DefaultTimeout > opts.MaxTimeout {
		// The default is advertised as the value an omitted argument gets,
		// so it cannot be larger than the cap.
		opts.DefaultTimeout = opts.MaxTimeout
	}
	if opts.Description == "" {
		opts.Description = "Run this coding agent with a prompt and return its final answer. " +
			"Use it for multi-step work; single tool calls are cheaper. " +
			"An optional timeout_seconds bounds this call to the server maximum."
	}
	ask := opts.Ask
	def := opts.DefaultTimeout
	max := opts.MaxTimeout

	return ServerTool{
		Name:        opts.Name,
		Title:       opts.Title,
		Description: opts.Description,
		InputSchema: askInputSchema(def, max),
		Call: func(ctx context.Context, args map[string]any) (ServerToolResult, error) {
			prompt, _ := args["prompt"].(string)
			if strings.TrimSpace(prompt) == "" {
				// Keep the pre-timeout shape: a tool-level error with no
				// structured payload.
				return ServerToolResult{
					Content: []Content{{Type: "text", Text: "prompt is required"}},
					IsError: true,
				}, nil
			}
			budget, err := parseAskBudget(args, def, max)
			if err != nil {
				return askInvalidTimeoutResult(err, def, max), nil
			}
			if ask == nil {
				// A misconfigured server should hear about it as a protocol
				// error, not as a bad timeout argument.
				return ServerToolResult{}, fmt.Errorf("%s has no run function configured", opts.Name)
			}

			answer, timedOut := runAskWithBudget(ctx, ask, prompt, budget.budget)
			if timedOut {
				return askTimeoutResult(budget, def, max), nil
			}
			if answer.err != nil {
				// A run failure keeps the old protocol-error behavior.
				return ServerToolResult{}, answer.err
			}
			if budget.clamped {
				return askClampedResult(answer.text, budget, def, max), nil
			}
			return TextResult(answer.text), nil
		},
	}
}

// askInputSchema declares prompt and the optional per-call budget.
func askInputSchema(def, max time.Duration) map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"prompt": map[string]any{
				"type":        "string",
				"description": "What to do.",
			},
			"timeout_seconds": map[string]any{
				"type": "integer",
				"description": fmt.Sprintf(
					"Optional budget for this call in seconds. Omitted, zero or negative values use the server default (%s). "+
						"Values above the server maximum (%s) are clamped to the maximum and the result says they were clamped.",
					formatAskDuration(def), formatAskDuration(max),
				),
			},
		},
		"required": []any{"prompt"},
	}
}

// parseAskBudget interprets timeout_seconds. Absent means default; a
// non-integer value is an error; a value above max is clamped rather than
// rejected so a client asking for a long run still gets a bounded one.
func parseAskBudget(args map[string]any, def, max time.Duration) (askBudget, error) {
	budget := askBudget{budget: def}
	raw, ok := args["timeout_seconds"]
	if !ok || raw == nil {
		return budget, nil
	}
	seconds, err := askTimeoutSeconds(raw)
	if err != nil {
		return budget, err
	}
	if seconds <= 0 {
		// Zero and negative values are documented as "use the default".
		return budget, nil
	}
	budget.explicit = true
	budget.requestedSeconds = seconds
	if seconds > max.Seconds() {
		budget.budget = max
		budget.clamped = true
		return budget, nil
	}
	budget.budget = time.Duration(seconds) * time.Second
	return budget, nil
}

// askTimeoutSeconds accepts every numeric representation JSON decoders and
// direct Go callers can produce. Fractions and non-finite values are
// rejected: the schema says integer seconds.
func askTimeoutSeconds(raw any) (float64, error) {
	var seconds float64
	switch value := raw.(type) {
	case json.Number:
		parsed, err := value.Float64()
		if err != nil {
			return 0, fmt.Errorf("timeout_seconds must be an integer number of seconds: %q is out of range", value.String())
		}
		seconds = parsed
	case float64:
		seconds = value
	case float32:
		seconds = float64(value)
	case int:
		seconds = float64(value)
	case int8:
		seconds = float64(value)
	case int16:
		seconds = float64(value)
	case int32:
		seconds = float64(value)
	case int64:
		seconds = float64(value)
	case uint:
		seconds = float64(value)
	case uint8:
		seconds = float64(value)
	case uint16:
		seconds = float64(value)
	case uint32:
		seconds = float64(value)
	case uint64:
		seconds = float64(value)
	case uintptr:
		seconds = float64(value)
	default:
		return 0, fmt.Errorf("timeout_seconds must be an integer number of seconds, got %T", raw)
	}
	if math.IsNaN(seconds) || math.IsInf(seconds, 0) {
		return 0, errors.New("timeout_seconds must be a finite number of seconds")
	}
	if seconds != math.Trunc(seconds) {
		return 0, fmt.Errorf("timeout_seconds must be a whole number of seconds, got %v", seconds)
	}
	return seconds, nil
}

// askRunResult is what the worker reports back.
type askRunResult struct {
	text string
	err  error
}

// runAskWithBudget runs ask under a child deadline and stops waiting when
// that deadline fires. The worker sends on a buffered channel, so it can
// never be stranded on a send after the caller has returned; it exits as
// soon as ask observes the cancelled context.
func runAskWithBudget(ctx context.Context, ask func(context.Context, string) (string, error), prompt string, budget time.Duration) (askRunResult, bool) {
	runCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	done := make(chan askRunResult, 1)
	go func() {
		// The server's safeCall recover only covers the caller's goroutine;
		// a panic in the run goroutine must not take the process down.
		text, err := askWithoutPanic(runCtx, ask, prompt)
		done <- askRunResult{text: text, err: err}
	}()

	select {
	case result := <-done:
		if runCtx.Err() != nil {
			if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
				return askRunResult{}, true
			}
			return askRunResult{err: runCtx.Err()}, false
		}
		return result, false
	case <-runCtx.Done():
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return askRunResult{}, true
		}
		return askRunResult{err: runCtx.Err()}, false
	}
}

// askWithoutPanic keeps a panic inside the agent run from escaping the
// worker goroutine, where the server's recover cannot see it.
func askWithoutPanic(ctx context.Context, ask func(context.Context, string) (string, error), prompt string) (text string, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("ask_harness panicked: %v", recovered)
		}
	}()
	return ask(ctx, prompt)
}

// askTimeoutResult is the structured timeout failure. It names both the
// budget that fired and the server maximum, and says whether the request was
// clamped first.
func askTimeoutResult(budget askBudget, def, max time.Duration) ServerToolResult {
	var message string
	switch {
	case budget.clamped:
		message = fmt.Sprintf(
			"ask_harness timed out after %s (requested %s; clamped to the server maximum of %s)",
			formatAskDuration(budget.budget), formatAskSeconds(budget.requestedSeconds), formatAskDuration(max),
		)
	case budget.explicit:
		message = fmt.Sprintf(
			"ask_harness timed out after %s (requested %s; server maximum %s)",
			formatAskDuration(budget.budget), formatAskSeconds(budget.requestedSeconds), formatAskDuration(max),
		)
	default:
		message = fmt.Sprintf(
			"ask_harness timed out after %s (server default; server maximum %s)",
			formatAskDuration(budget.budget), formatAskDuration(max),
		)
	}
	report := askReport{
		Error:          "timeout",
		Message:        message,
		TimeoutSeconds: budget.budget.Seconds(),
		DefaultSeconds: def.Seconds(),
		MaxSeconds:     max.Seconds(),
		Clamped:        budget.clamped,
	}
	if budget.explicit {
		report.RequestedSeconds = budget.requestedSeconds
	}
	return askReportResult(message, report, true)
}

// askClampedResult keeps the answer but prepends a visible note, so a caller
// that ignores structuredContent still learns its budget was reduced.
func askClampedResult(answer string, budget askBudget, def, max time.Duration) ServerToolResult {
	note := fmt.Sprintf(
		"note: timeout_seconds=%s was clamped to the server maximum of %s.",
		formatAskSeconds(budget.requestedSeconds), formatAskDuration(max),
	)
	report := askReport{
		Message:          note,
		TimeoutSeconds:   budget.budget.Seconds(),
		RequestedSeconds: budget.requestedSeconds,
		DefaultSeconds:   def.Seconds(),
		MaxSeconds:       max.Seconds(),
		Clamped:          true,
	}
	result := askReportResult(note+"\n\n"+answer, report, false)
	return result
}

// askInvalidTimeoutResult turns a bad argument into a tool-level error. The
// caller sees IsError and a structured error instead of a JSON-RPC protocol
// failure, matching how prompt validation reports problems.
func askInvalidTimeoutResult(err error, def, max time.Duration) ServerToolResult {
	message := fmt.Sprintf("%s (server default %s, maximum %s)", err.Error(), formatAskDuration(def), formatAskDuration(max))
	report := askReport{
		Error:          "invalid_timeout",
		Message:        message,
		DefaultSeconds: def.Seconds(),
		MaxSeconds:     max.Seconds(),
	}
	return askReportResult(message, report, true)
}

// askReportResult builds a text-plus-structured tool result.
func askReportResult(text string, report askReport, isError bool) ServerToolResult {
	encoded, err := json.Marshal(report)
	if err != nil {
		// The report has fixed scalar fields; a marshal failure is not
		// reachable, but never lose the text if it happens.
		encoded = nil
	}
	return ServerToolResult{
		Content:    []Content{{Type: "text", Text: text}},
		Structured: encoded,
		IsError:    isError,
	}
}

// formatAskDuration renders a budget without the noisy second precision
// time.Duration uses for whole minutes. Sub-second values keep their exact
// form for embedders that configure one.
func formatAskDuration(d time.Duration) string {
	if d%time.Second == 0 {
		return fmt.Sprintf("%ds", int64(d/time.Second))
	}
	return d.String()
}

// formatAskSeconds renders a caller-supplied value. It does not convert to a
// Duration: a request far above the maximum must still be printable.
func formatAskSeconds(seconds float64) string {
	return strconv.FormatFloat(seconds, 'f', -1, 64) + "s"
}
