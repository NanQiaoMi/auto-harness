package agent

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/NanQiaoMi/auto-harness/llm"
)

// concurrencyProvider holds every request until the test releases it and
// records how many requests were in flight at once. Two runs of one agent
// must never be in flight together.
type concurrencyProvider struct {
	release chan struct{}
	mu      sync.Mutex
	active  int
	peak    int
}

func (p *concurrencyProvider) Name() string { return "concurrency" }

func (p *concurrencyProvider) Chat(ctx context.Context, req llm.ChatRequest) (llm.Stream, error) {
	p.mu.Lock()
	p.active++
	if p.active > p.peak {
		p.peak = p.active
	}
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.active--
		p.mu.Unlock()
	}()
	select {
	case <-p.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return newFakeStream(llm.Message{Role: llm.RoleAssistant, Content: "ok"}), nil
}

// TestConcurrentSubmitsStartOneRun races many Submit calls on an idle
// agent. Exactly one may start a run; every other one must be queued
// into it. Before the fix the idle check and raising the running flag
// were two critical sections, so several callers saw an idle agent and
// started parallel runs over the same history.
func TestConcurrentSubmitsStartOneRun(t *testing.T) {
	const trials = 20
	const callers = 16
	for trial := 0; trial < trials; trial++ {
		provider := &concurrencyProvider{release: make(chan struct{})}
		ag, _ := newQueueAgent(provider)

		start := make(chan struct{})
		var wg sync.WaitGroup
		var mu sync.Mutex
		started := 0
		queuedCount := 0
		for i := 0; i < callers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				queued, err := ag.Submit(context.Background(), "hello")
				if err != nil {
					t.Errorf("Submit: %v", err)
					return
				}
				mu.Lock()
				if queued {
					queuedCount++
				} else {
					started++
				}
				mu.Unlock()
			}()
		}
		close(start)

		// Wait until every caller but the runner has been queued, or give
		// the extra runs time to reach the provider.
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			q := queuedCount
			mu.Unlock()
			if q == callers-1 {
				break
			}
			time.Sleep(time.Millisecond)
		}
		// Let any extra run that slipped through reach the provider.
		time.Sleep(10 * time.Millisecond)
		close(provider.release)
		wg.Wait()

		provider.mu.Lock()
		peak := provider.peak
		provider.mu.Unlock()
		if started != 1 || peak != 1 {
			t.Fatalf("trial %d: %d Submit calls started a run and %d requests were in flight at once; want 1 and 1",
				trial, started, peak)
		}
		if ag.Running() {
			t.Fatalf("trial %d: Running() = true after every Submit returned", trial)
		}
	}
}
