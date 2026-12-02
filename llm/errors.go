package llm

import (
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// HTTPError reports a non-2xx response from a provider.
//
// It keeps the provider, status and body so the error text reads like
// the plain fmt.Errorf it replaces, and it carries the Retry-After hint
// so the retry policy can honour the server's own schedule instead of
// guessing.
type HTTPError struct {
	Provider   string
	StatusCode int
	Status     string
	Body       string
	// RetryAfter is the parsed Retry-After header. Zero means the
	// server sent no usable hint.
	RetryAfter time.Duration
}

// Error renders the same message the providers produced before the
// typed error existed.
func (e *HTTPError) Error() string {
	provider := e.Provider
	if provider == "" {
		provider = "provider"
	}
	if e.Body == "" {
		return fmt.Sprintf("%s: %s", provider, e.Status)
	}
	return fmt.Sprintf("%s: %s: %s", provider, e.Status, e.Body)
}

// IsRateLimit reports whether the response was HTTP 429.
func (e *HTTPError) IsRateLimit() bool {
	return e.StatusCode == http.StatusTooManyRequests
}

// newHTTPError builds the error for a non-2xx provider response. body is
// the already-read (and bounded) response body.
func newHTTPError(provider string, resp *http.Response, body []byte) *HTTPError {
	return &HTTPError{
		Provider:   provider,
		StatusCode: resp.StatusCode,
		Status:     resp.Status,
		Body:       strings.TrimSpace(string(body)),
		RetryAfter: ParseRetryAfter(resp.Header.Get("Retry-After"), time.Now()),
	}
}

// ParseRetryAfter parses a Retry-After header value.
//
// Both forms from RFC 9110 are accepted: delay-seconds ("120", including
// a fractional value some gateways send) and an HTTP date ("Wed, 21 Oct
// 2015 07:28:00 GMT"). An empty, malformed, negative or already-past
// value returns 0, which means "no usable hint".
//
// The result is not clamped: the caller decides how much of it to honour
// (the agent caps one wait by RetryMaxDelay and the whole request by its
// rate-limit budget).
func ParseRetryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.ParseFloat(value, 64); err == nil {
		if seconds <= 0 {
			return 0
		}
		// Guard the float-to-duration conversion; values this large
		// are noise and the caller clamps them anyway.
		if seconds > float64(math.MaxInt64)/float64(time.Second) {
			return time.Duration(math.MaxInt64)
		}
		return time.Duration(seconds * float64(time.Second))
	}
	if when, err := http.ParseTime(value); err == nil {
		delay := when.Sub(now)
		if delay <= 0 {
			return 0
		}
		return delay
	}
	return 0
}
