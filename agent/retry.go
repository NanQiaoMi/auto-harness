package agent

import (
	"context"
	"errors"
	"math/rand/v2"
	"regexp"
	"strings"
	"time"

	"github.com/NanQiaoMi/auto-harness/llm"
)

// Retry defaults. They mirror pi's policy: a few attempts, exponential
// backoff, and a cap on the delay so a run does not sleep for minutes.
const (
	// DefaultMaxRetries is how many times a failed request is retried.
	// The first attempt does not count.
	DefaultMaxRetries = 3
	// DefaultRetryBaseDelay is the first backoff delay.
	DefaultRetryBaseDelay = time.Second
	// DefaultRetryMaxDelay caps one backoff delay.
	DefaultRetryMaxDelay = 60 * time.Second
	// DefaultRateLimitRetries is how many times a throttled (HTTP 429)
	// request is retried. A rate limit clears in seconds or minutes,
	// unlike a transient server error, so it gets a longer budget than
	// DefaultMaxRetries.
	DefaultRateLimitRetries = 6
	// DefaultRateLimitBaseDelay is the first backoff for a throttled
	// request that carried no Retry-After header. It is longer than the
	// ordinary base delay so a per-minute limit has time to reset.
	DefaultRateLimitBaseDelay = 5 * time.Second
	// DefaultRateLimitRetryBudget caps the total time one request may
	// spend sleeping between rate-limited attempts. Together with the
	// context it keeps a hopeless run from sleeping for minutes.
	DefaultRateLimitRetryBudget = 2 * time.Minute
	// DefaultToolMaxRetries is how many times a failed tool execution
	// is retried. One retry covers a dropped connection or a momentary
	// "resource busy" without hiding a tool that is broken.
	DefaultToolMaxRetries = 1
	// DefaultToolRetryDelay is the first backoff before a tool retry.
	DefaultToolRetryDelay = 500 * time.Millisecond
)

// ErrBudgetExceeded is returned by Run when the run's token budget
// (Config.MaxRunTokens) is spent. The history holds everything the run
// did before the limit.
var ErrBudgetExceeded = errors.New("agent: run token budget exceeded")

// nonRetryablePattern matches errors that will fail the same way every
// time. Retrying them only wastes the user's time and money.
//
// The list is pi's, trimmed to what the harness's providers can
// actually produce: quota and billing exhaustion, authentication and
// authorization failures, malformed requests, and the model-not-found
// family.
var nonRetryablePattern = regexp.MustCompile(`(?i)` + strings.Join([]string{
	// Account and subscription limits. These reset in hours or on a
	// billing change, not in seconds.
	"GoUsageLimitError",
	"FreeUsageLimitError",
	"usage limit reached",
	"available balance",
	"insufficient_quota",
	"out of budget",
	"quota exceeded",
	"billing",
	"subscription_sharing_usage",
	// Credentials and permissions.
	"invalid.?api.?key",
	"incorrect api key",
	"unauthorized",
	"authentication",
	"permission.?denied",
	"forbidden",
	"no such model",
	"model.?not.?found",
	"does not exist",
	"context length", // overflow is handled by compaction, not retry
	// Malformed requests.
	"invalid.?request",
	"bad.?request",
}, "|"))

// retryablePattern matches failures that are worth another attempt:
// throttling, server-side trouble, and transport failures.
var retryablePattern = regexp.MustCompile(`(?i)` + strings.Join([]string{
	"overloaded",
	"server_busy",
	"servers are currently busy",
	"currently experiencing high demand",
	"model is at capacity",
	"rate.?limit",
	"too many requests",
	`\b(?:429|500|502|503|504|520|524)\b`,
	"service.?(?:is.?)?(?:temporarily.?)?unavailable",
	"server.?error",
	"internal.?error",
	"provider.?returned.?(?:an.?)?error",
	"stream was interrupted",
	"unable to forward upstream",
	"upstream.?request.?failed",
	"network.?error",
	"connection.?(?:error|refused|lost|reset|closed)",
	"other side closed",
	"broken pipe",
	"fetch failed",
	"getaddrinfo",
	`\b(?:ECONNRESET|ECONNABORTED|ECONNREFUSED|ETIMEDOUT|EPIPE)\b`,
	"connection reset by peer",
	"ENOTFOUND",
	"EAI_AGAIN",
	"socket hang up",
	"timed? out",
	"timeout",
	"terminated",
	"ended without",
	"stream ended before",
	"unexpected EOF",
	// A bare EOF is the connection closing before a response arrived
	// (net/http reports it as `Post "…": EOF`). The normal end of a
	// stream never reaches the classifier: streamOnce treats io.EOF as
	// success.
	`\bEOF\b`,
	"http2",
	"try your request again",
	"please retry",
}, "|"))

// rateLimitPattern matches throttling that arrives without a typed
// provider error (a gateway in front of the API, a transport that lost
// the status line). The observed gateways say "rate limit exceeded" or
// "reached the concurrency limit for this model".
var rateLimitPattern = regexp.MustCompile(`(?i)` + strings.Join([]string{
	`\b429\b`,
	"rate.?limit",
	"too many requests",
	"concurrency limit",
	"requests? per (?:minute|second)",
	"tokens? per (?:minute|second)",
	"retry.?after",
}, "|"))

// isRetryable reports whether a failed request is worth retrying.
//
// The non-retryable list wins: a message that looks like a transport
// failure but says "insufficient_quota" is a quota error, not a
// flaky connection.
func isRetryable(err error) bool {
	if err == nil {
		return false
	}
	// A cancelled or expired context is the caller's decision, not a
	// transient failure.
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	msg := err.Error()
	if nonRetryablePattern.MatchString(msg) {
		return false
	}
	return retryablePattern.MatchString(msg)
}

// isRateLimit reports whether a failure is provider throttling.
// Throttling gets its own, more patient policy.
//
// The check does not simply ride on isRetryable: a gateway can report
// only "Your workspace has reached the concurrency limit for this
// model" without a 429 status line, and that is still throttling. The
// non-retryable list stays authoritative, so a permanent quota error
// that happens to say "429" is not treated as a temporary limit.
func isRateLimit(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if nonRetryablePattern.MatchString(err.Error()) {
		return false
	}
	var httpErr *llm.HTTPError
	if errors.As(err, &httpErr) && httpErr.IsRateLimit() {
		return true
	}
	return rateLimitPattern.MatchString(err.Error())
}

// retryAfterHint returns the server's suggested wait, or zero when the
// provider did not send a usable Retry-After header.
func retryAfterHint(err error) time.Duration {
	var httpErr *llm.HTTPError
	if errors.As(err, &httpErr) && httpErr.RetryAfter > 0 {
		return httpErr.RetryAfter
	}
	return 0
}

// jitterDelay spreads a delay over the second half of its value, so
// runs that were throttled together do not retry in lockstep and
// re-trigger the same limit.
func jitterDelay(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	half := d / 2
	return half + time.Duration(rand.Int64N(int64(half)+1))
}

// retryDelay returns the backoff before the given attempt (1-based).
//
// It doubles each time and is capped, so a long outage settles into a
// steady retry rhythm instead of sleeping for minutes.
func retryDelay(base, max time.Duration, attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	delay := base
	for i := 1; i < attempt; i++ {
		if delay >= max {
			return max
		}
		delay *= 2
	}
	if delay > max {
		return max
	}
	return delay
}

// sleepCtx waits for d, returning false when the context ends first.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}
