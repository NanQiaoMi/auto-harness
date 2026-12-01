package serve

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"
)

// decision is one answer to a permission question.
type decision struct {
	allow  bool
	reason string
}

// pending is one question waiting for an answer.
type pending struct {
	id      string
	request AskRequest
	askedAt time.Time
	answer  chan decision
	once    sync.Once
}

// resolve delivers an answer exactly once.
func (p *pending) resolve(value decision) bool {
	delivered := false
	p.once.Do(func() {
		p.answer <- value
		close(p.answer)
		delivered = true
	})
	return delivered
}

// approvalStore holds the questions a run is waiting on.
//
// It is the HTTP counterpart of the terminal prompt: the permission guard asks
// through an Approver, the question lands here, and a POST answers it. When
// nobody answers in time the question is denied, which keeps the fail-closed
// rule the non-interactive modes already use.
type approvalStore struct {
	mu      sync.Mutex
	timeout time.Duration
	now     func() time.Time
	pending map[string]*pending
	order   []string
	counter int64
}

func newApprovalStore(timeout time.Duration, now func() time.Time) *approvalStore {
	return &approvalStore{timeout: timeout, now: now, pending: map[string]*pending{}}
}

// ask registers a question and waits for its answer.
func (s *approvalStore) ask(ctx context.Context, request AskRequest) (bool, error) {
	item := &pending{
		id:      "ap-" + randomID(8),
		request: request,
		askedAt: s.now(),
		answer:  make(chan decision, 1),
	}
	s.mu.Lock()
	s.pending[item.id] = item
	s.order = append(s.order, item.id)
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.pending, item.id)
		for index, id := range s.order {
			if id == item.id {
				s.order = append(s.order[:index], s.order[index+1:]...)
				break
			}
		}
		s.mu.Unlock()
	}()

	timer := time.NewTimer(s.timeout)
	defer timer.Stop()
	select {
	case value := <-item.answer:
		return value.allow, nil
	case <-ctx.Done():
		return false, ctx.Err()
	case <-timer.C:
		return false, fmt.Errorf("no answer within %s; denied", s.timeout)
	}
}

// decide answers one question by id.
func (s *approvalStore) decide(id string, allow bool, reason string) bool {
	s.mu.Lock()
	item, ok := s.pending[id]
	s.mu.Unlock()
	if !ok {
		return false
	}
	return item.resolve(decision{allow: allow, reason: reason})
}

// cancelRun denies everything a run asked and never got answered.
func (s *approvalStore) cancelRun(runID, reason string) int {
	s.mu.Lock()
	var targets []*pending
	for _, item := range s.pending {
		if item.request.RunID == runID {
			targets = append(targets, item)
		}
	}
	s.mu.Unlock()
	count := 0
	for _, item := range targets {
		if item.resolve(decision{allow: false, reason: reason}) {
			count++
		}
	}
	return count
}

// cancelAll denies every pending question.
func (s *approvalStore) cancelAll(reason string) int {
	s.mu.Lock()
	targets := make([]*pending, 0, len(s.pending))
	for _, item := range s.pending {
		targets = append(targets, item)
	}
	s.mu.Unlock()
	count := 0
	for _, item := range targets {
		if item.resolve(decision{allow: false, reason: reason}) {
			count++
		}
	}
	return count
}

// pendingList returns the questions in the order they were asked.
func (s *approvalStore) pendingList() []*pending {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*pending, 0, len(s.order))
	for _, id := range s.order {
		if item, ok := s.pending[id]; ok {
			out = append(out, item)
		}
	}
	// Stable order for tests and clients: oldest question first.
	sort.SliceStable(out, func(i, j int) bool { return out[i].askedAt.Before(out[j].askedAt) })
	return out
}

// pendingCount is the number of open questions.
func (s *approvalStore) pendingCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.pending)
}

// runApprover is the Approver handed to one run.
type runApprover struct {
	runID   string
	store   *approvalStore
	metrics *metrics
}

// Ask implements Approver.
func (a *runApprover) Ask(ctx context.Context, req AskRequest) (bool, error) {
	req.RunID = a.runID
	return a.store.ask(ctx, req)
}
