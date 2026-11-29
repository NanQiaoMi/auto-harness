package llm

import (
	"sync"
	"time"
)

// Health defaults. A model that fails twice in a row is likely to fail
// again for a while — quota exhaustion, a decommissioned model, a bad
// key — so routing stops choosing it until the cooldown expires.
const (
	// DefaultHealthThreshold is the number of consecutive failures that
	// puts a model into cooldown.
	DefaultHealthThreshold = 2
	// DefaultHealthCooldown is how long a model is skipped after the
	// threshold is reached.
	DefaultHealthCooldown = time.Minute
)

// Health tracks consecutive model failures and short cooldowns.
//
// It is shared by the agents a runtime builds, so a model that just
// failed for the main agent is not immediately retried by a delegated
// agent or the next turn. The zero value is not usable; NewHealth sets
// the defaults. A nil *Health is valid and reports every model as
// available, which is what a harness without routing needs.
type Health struct {
	mu        sync.Mutex
	entries   map[string]*healthEntry
	threshold int
	cooldown  time.Duration
	now       func() time.Time
}

type healthEntry struct {
	failures int
	until    time.Time
}

// NewHealth returns a tracker with the default threshold and cooldown.
func NewHealth() *Health {
	return &Health{
		entries:   map[string]*healthEntry{},
		threshold: DefaultHealthThreshold,
		cooldown:  DefaultHealthCooldown,
		now:       time.Now,
	}
}

// SetThreshold changes how many consecutive failures trigger a cooldown.
func (h *Health) SetThreshold(failures int) {
	if h == nil || failures <= 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.threshold = failures
}

// SetCooldown changes how long a cooled model is skipped.
func (h *Health) SetCooldown(d time.Duration) {
	if h == nil || d <= 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.cooldown = d
}

// SetClock replaces the time source. It exists for tests; nil restores
// the wall clock.
func (h *Health) SetClock(now func() time.Time) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if now == nil {
		now = time.Now
	}
	h.now = now
}

// Available reports whether a model may be tried now. A model in
// cooldown is skipped until the deadline passes. The deadline expiring
// makes it available again; one more failure restarts the cooldown.
func (h *Health) Available(model string) bool {
	if h == nil || model == "" {
		return true
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	entry := h.entries[model]
	if entry == nil || entry.until.IsZero() {
		return true
	}
	return !h.clock().Before(entry.until)
}

// Success clears a model's failure count.
func (h *Health) Success(model string) {
	if h == nil || model == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.entries, model)
}

// Failure records one failed request. Reaching the threshold starts (or
// restarts) the cooldown.
func (h *Health) Failure(model string) {
	if h == nil || model == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	entry := h.entries[model]
	if entry == nil {
		entry = &healthEntry{}
		h.entries[model] = entry
	}
	entry.failures++
	if entry.failures >= h.thresholdValue() {
		entry.until = h.clock().Add(h.cooldownValue())
	}
}

// Failures reports a model's consecutive failure count.
func (h *Health) Failures(model string) int {
	if h == nil {
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if entry := h.entries[model]; entry != nil {
		return entry.failures
	}
	return 0
}

// Reset forgets every model's state. A new user run starts from a clean
// slate; only failures within a run or a shared runtime persist.
func (h *Health) Reset() {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.entries = map[string]*healthEntry{}
}

func (h *Health) clock() time.Time {
	if h.now == nil {
		return time.Now()
	}
	return h.now()
}

func (h *Health) thresholdValue() int {
	if h.threshold <= 0 {
		return DefaultHealthThreshold
	}
	return h.threshold
}

func (h *Health) cooldownValue() time.Duration {
	if h.cooldown <= 0 {
		return DefaultHealthCooldown
	}
	return h.cooldown
}
