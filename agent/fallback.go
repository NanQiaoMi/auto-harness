package agent

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/NanQiaoMi/auto-harness/contextmgr"
	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/llm"
)

// fallbackPattern matches failures that another model can plausibly
// serve: an exhausted account, a retired model, or a key that this
// endpoint rejects. Anything else is a request problem that would fail
// the same way everywhere, so routing retries or reports it instead.
var fallbackPattern = regexp.MustCompile(`(?i)` + strings.Join([]string{
	// Quota, billing and account limits.
	"usage limit",
	"insufficient_quota",
	"quota exceeded",
	"available balance",
	"out of budget",
	"billing",
	"subscription_sharing_usage",
	// The model is retired, renamed or not served by this endpoint.
	"no such model",
	"model.?not.?found",
	"does not exist",
	"decommission",
	"deprecated",
	// Credentials and permissions are per endpoint; another provider
	// may accept the same request.
	"invalid.?api.?key",
	"incorrect api key",
	"unauthorized",
	"authentication",
	"permission.?denied",
	"forbidden",
}, "|"))

// fallbackWorthy reports whether a failed request should move to the
// next routing candidate. Context cancellation is never a model
// problem, and a mid-stream failure is handled by the caller before it
// gets here.
func fallbackWorthy(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	return fallbackPattern.MatchString(err.Error())
}

// modelCandidates returns the ordered models this run may use.
//
// The configured model comes first, then the fallbacks in declared
// order. After a fallback succeeds the run sticks to that model, so the
// next turn starts where the previous one ended instead of probing a
// model that just failed.
func (a *Agent) modelCandidates() []string {
	a.mu.Lock()
	cfg := a.cfg
	runModel := a.runModel
	a.mu.Unlock()

	all := make([]string, 0, 1+len(cfg.Fallbacks))
	seen := map[string]bool{}
	add := func(model string) {
		model = strings.TrimSpace(model)
		if model == "" || seen[model] {
			return
		}
		seen[model] = true
		all = append(all, model)
	}
	add(cfg.Model)
	for _, model := range cfg.Fallbacks {
		add(model)
	}
	if runModel == "" {
		return all
	}
	for i, model := range all {
		if model == runModel {
			return all[i:]
		}
	}
	return []string{runModel}
}

// completeWithFallback sends req to the first candidate that can serve
// it. Each model gets the normal retry policy; fallback happens only
// after those retries are exhausted or when the error cannot heal on
// the same endpoint.
func (a *Agent) completeWithFallback(ctx context.Context, req llm.ChatRequest, candidates []string) (llm.Message, llm.Usage, ext.Request, error) {
	if len(candidates) == 0 {
		return llm.Message{}, llm.Usage{}, ext.Request{}, fmt.Errorf("agent: no model configured")
	}
	cfg := a.Config()

	// Cooldowns are advisory: when every candidate is cooling down,
	// trying one is better than refusing the user's request without a
	// single network call.
	available := make([]bool, len(candidates))
	anyAvailable := false
	for i, model := range candidates {
		available[i] = cfg.Health.Available(model)
		anyAvailable = anyAvailable || available[i]
	}

	var (
		lastErr  error
		lastInfo ext.Request
	)
	for i, model := range candidates {
		next := ""
		if i+1 < len(candidates) {
			next = candidates[i+1]
		}
		if anyAvailable && !available[i] {
			lastErr = fmt.Errorf("agent: model %q is cooling down after repeated failures", model)
			a.recordFallback(model, next, lastErr.Error(), true)
			continue
		}
		if problem := candidateProblem(cfg, model, req); problem != "" {
			lastErr = fmt.Errorf("agent: %s", problem)
			a.recordFallback(model, next, lastErr.Error(), true)
			continue
		}
		provider, err := a.providerForModel(model)
		if err != nil {
			lastErr = err
			a.recordFallback(model, next, err.Error(), true)
			continue
		}
		req.Model = model
		msg, usage, info, streamed, err := a.requestWithRetry(ctx, provider, req)
		if err == nil {
			cfg.Health.Success(model)
			a.noteServedModel(model)
			return msg, usage, info, nil
		}
		lastInfo = info
		lastErr = err
		// A response that already reached the transcript cannot be
		// repeated: a second model would show a second answer.
		if streamed || ctx.Err() != nil {
			return llm.Message{}, usage, info, err
		}
		// A retryable error that exhausted its retries is exactly the
		// case fallback exists for. A non-retryable request error would
		// fail the same way on every candidate, so it is reported.
		if !fallbackWorthy(err) && !isRetryable(err) && !isRateLimit(err) {
			return llm.Message{}, usage, info, err
		}
		cfg.Health.Failure(model)
		a.recordFallback(model, next, err.Error(), false)
	}
	return llm.Message{}, llm.Usage{}, lastInfo, lastErr
}

// requestWithRetry performs the retry loop for one model. It reports
// whether content reached the transcript, which tells the caller that
// neither a retry nor a fallback is safe.
//
// Throttling (HTTP 429) is retried more patiently than a transient
// server error: the server's Retry-After is honoured when present, a
// missing hint starts at RateLimitRetryBaseDelay with jitter, and the
// total time one request may spend waiting is bounded by
// RateLimitRetryBudget as well as by the context.
func (a *Agent) requestWithRetry(ctx context.Context, provider llm.Provider, req llm.ChatRequest) (llm.Message, llm.Usage, ext.Request, bool, error) {
	// The facts about the request that are safe to record.
	info := ext.Request{
		Provider: provider.Name(),
		Model:    req.Model,
		Tools:    len(req.Tools),
	}

	// The request is retried on transient failures (see retry.go).
	//
	// Only a failure that arrives before any content has been streamed
	// is retried: once deltas are on their way to the transcript, a
	// second attempt would show the answer twice. A mid-stream failure
	// is reported instead.
	var msg llm.Message
	var usage llm.Usage
	started := time.Now()
	// rateLimitSpent is the total time this request has waited out
	// throttling; RateLimitRetryBudget bounds it.
	var rateLimitSpent time.Duration
	for attempt := 0; ; attempt++ {
		a.emit(&ext.Event{Type: ext.EventRequestStart, Request: info})
		started = time.Now()

		streamed, err := a.streamOnce(ctx, provider, req, &msg, &usage, &info)
		if err == nil {
			break
		}
		info.Duration = time.Since(started)

		cfg := a.Config()
		throttled := isRateLimit(err)
		if streamed || (!isRetryable(err) && !throttled) {
			return llm.Message{}, usage, info, streamed, err
		}
		maxRetries := cfg.MaxRetries
		if throttled {
			maxRetries = cfg.RateLimitRetries
		}
		if attempt >= maxRetries {
			if throttled {
				// Keep the attempt count in the message: when a run does
				// die of throttling, the log must say how hard it tried.
				return llm.Message{}, usage, info, streamed,
					fmt.Errorf("agent: rate limit: gave up after %d attempts: %w", attempt+1, err)
			}
			return llm.Message{}, usage, info, streamed, err
		}

		kind := "transient"
		delay := retryDelay(cfg.RetryBaseDelay, cfg.RetryMaxDelay, attempt+1)
		hint := time.Duration(0)
		if throttled {
			kind = "rate_limit"
			hint = retryAfterHint(err)
			if hint > 0 {
				// The server's schedule beats our guess. One wait is
				// still capped so a bogus header cannot stall the run.
				delay = hint
				if delay > cfg.RetryMaxDelay {
					delay = cfg.RetryMaxDelay
				}
			} else {
				delay = jitterDelay(retryDelay(cfg.RateLimitRetryBaseDelay, cfg.RetryMaxDelay, attempt+1))
			}
			remaining := cfg.RateLimitRetryBudget - rateLimitSpent
			if remaining <= 0 {
				return llm.Message{}, usage, info, streamed,
					fmt.Errorf("agent: rate limit: retry budget of %s spent after %d attempts: %w",
						cfg.RateLimitRetryBudget, attempt+1, err)
			}
			if delay > remaining {
				delay = remaining
			}
			rateLimitSpent += delay
		}
		data := map[string]any{
			"attempt":     attempt + 1,
			"maxAttempts": maxRetries,
			"delayMs":     delay.Milliseconds(),
			"kind":        kind,
		}
		if hint > 0 {
			data["retryAfterMs"] = hint.Milliseconds()
		}
		a.emit(&ext.Event{
			Type:   ext.EventRetry,
			Reason: err.Error(),
			Data:   data,
		})
		if !sleepCtx(ctx, delay) {
			return llm.Message{}, usage, info, streamed, ctx.Err()
		}
		// The retried request starts from a clean message: the failed
		// attempt may have collected tool calls it never returned.
		msg = llm.Message{}
		usage = llm.Usage{}
		info.StopReason = ""
		info.Usage = llm.Usage{}
		info.Duration = 0
	}
	msg.Role = llm.RoleAssistant
	info.Usage = usage
	info.Duration = time.Since(started)
	return msg, usage, info, false, nil
}

// candidateProblem explains why a model cannot serve this request, or
// returns an empty string when it can. Undeclared capabilities are
// treated as supported; only an explicit "no" or a window that cannot
// hold the request excludes a candidate.
func candidateProblem(cfg Config, model string, req llm.ChatRequest) string {
	info, ok := modelInfo(cfg, model)
	if !ok {
		return ""
	}
	if hasMessageImages(req.Messages) && !info.SupportsImage() {
		return fmt.Sprintf("model %q does not support image inputs", model)
	}
	if req.Thinking && !info.Reasoning {
		return fmt.Sprintf("model %q does not support thinking", model)
	}
	if len(req.Tools) > 0 && !info.SupportsTools() {
		return fmt.Sprintf("model %q does not support tool calling", model)
	}
	if req.ResponseSchema != nil && !info.SupportsStructuredOutput() {
		return fmt.Sprintf("model %q does not support structured output", model)
	}
	if info.ContextWindow > 0 {
		estimator := contextmgr.HeuristicEstimator{}
		need := estimator.EstimateText(req.System) +
			estimator.EstimateMessages(req.Messages) +
			estimator.EstimateTools(req.Tools) + req.MaxTokens
		if need > info.ContextWindow {
			return fmt.Sprintf("model %q has a %d-token window but the request needs about %d",
				model, info.ContextWindow, need)
		}
	}
	return ""
}

// noteServedModel remembers a fallback for the rest of the run. A
// success on the configured model clears it.
func (a *Agent) noteServedModel(model string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if model == a.cfg.Model {
		a.runModel = ""
		return
	}
	a.runModel = model
}

// recordFallback emits the routing decision. Skipped candidates were
// never tried (cooldown, capability, no provider); exhausted means no
// candidate was left.
func (a *Agent) recordFallback(from, to, reason string, skipped bool) {
	a.emit(&ext.Event{
		Type:   ext.EventFallback,
		Reason: reason,
		Data: map[string]any{
			"from":      from,
			"to":        to,
			"skipped":   skipped,
			"exhausted": to == "",
		},
	})
}
