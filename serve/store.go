package serve

import (
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"
)

// runState is one run plus everything the HTTP surface needs about it: the
// records for replay, the live subscribers, and the result.
type runState struct {
	run     Run
	created time.Time
	// store owns this state; a finished run releases its session claim
	// through it.
	store *runStore

	mu       sync.Mutex
	records  []string
	subs     map[chan string]struct{}
	dropped  int
	finished bool
	result   Result
	// done is closed when the run has finished and every record was
	// published, so a streaming client can drain and stop.
	done chan struct{}
	// closing guards done against a double close.
	closing sync.Once
}

// add registers a run.
func (s *runStore) add(run Run) *runState {
	state := &runState{
		run:     run,
		created: time.Now(),
		store:   s,
		subs:    map[chan string]struct{}{},
		done:    make(chan struct{}),
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.byID[run.ID()] = state
	s.order = append(s.order, run.ID())
	// Register the run as its session's owner. A session another live run
	// already holds is left alone: the claim is what the resume endpoint
	// answers 409 from, so it must not be stolen by a late starter.
	if session := run.SessionID(); session != "" {
		if owner, ok := s.sessions[session]; !ok || owner == run.ID() {
			s.sessions[session] = run.ID()
		}
	}
	return state
}

// publish appends a record and hands it to every live subscriber.
func (s *runState) publish(record string) {
	s.mu.Lock()
	s.records = append(s.records, record)
	if len(s.records) > recordBuffer {
		trim := len(s.records) - recordBuffer
		s.records = append([]string(nil), s.records[trim:]...)
		s.dropped += trim
	}
	subs := make([]chan string, 0, len(s.subs))
	for channel := range s.subs {
		subs = append(subs, channel)
	}
	s.mu.Unlock()
	for _, channel := range subs {
		select {
		case channel <- record:
		default:
			// A slow client must not stall the run: its channel is
			// buffered and the replay endpoint can fill the gap.
		}
	}
}

// subscribe registers a live channel and returns the replay from an index.
//
// The index is absolute: records are numbered from zero for the whole run,
// and the ring buffer may have dropped the oldest ones. A subscriber asking
// for a dropped index gets what is left, which the caller can see from the
// first returned index.
func (s *runState) subscribe(from int) ([]string, chan string, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	start := from - s.dropped
	if start < 0 {
		start = 0
	}
	if start > len(s.records) {
		start = len(s.records)
	}
	replay := append([]string(nil), s.records[start:]...)
	channel := make(chan string, 256)
	if s.finished {
		close(channel)
		return replay, channel, func() {}
	}
	s.subs[channel] = struct{}{}
	return replay, channel, func() {
		s.mu.Lock()
		delete(s.subs, channel)
		s.mu.Unlock()
	}
}

// count is the number of retained records.
func (s *runState) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.records)
}

// setResult stores the outcome.
func (s *runState) setResult(result Result) {
	s.mu.Lock()
	s.result = result
	s.mu.Unlock()
}

// finish closes the done channel and every subscriber, exactly once.
//
// The session claim is dropped first: a client that observes the end of a run
// (through the result endpoint or the stream's end frame) must be able to
// resume that session immediately, and a claim released after those signals
// would race it.
func (s *runState) finish() {
	s.closing.Do(func() {
		if s.store != nil {
			s.store.releaseSession(s.run.SessionID(), s.run.ID())
		}
		s.mu.Lock()
		s.finished = true
		subs := make([]chan string, 0, len(s.subs))
		for channel := range s.subs {
			subs = append(subs, channel)
		}
		s.subs = map[chan string]struct{}{}
		s.mu.Unlock()
		for _, channel := range subs {
			close(channel)
		}
		close(s.done)
	})
}

// summary is the JSON form of a run.
func (s *runState) summary() map[string]any {
	s.mu.Lock()
	result := s.result
	finished := s.finished
	records := len(s.records)
	s.mu.Unlock()
	return map[string]any{
		"id":         s.run.ID(),
		"session_id": s.run.SessionID(),
		"created_at": s.created.UTC().Format(time.RFC3339),
		"finished":   finished,
		"result":     result,
		"records":    records,
	}
}

// runStore indexes runs by id and by the session they write to.
type runStore struct {
	mu    sync.Mutex
	byID  map[string]*runState
	order []string
	// sessions maps a session id to the live run that owns it. A resumed
	// run claims its session before it starts and drops the claim when it
	// finishes, so two runs never append to one conversation at once.
	// Reservations that never became a run are dropped by the handler.
	sessions map[string]string
}

func newRunStore() *runStore {
	return &runStore{byID: map[string]*runState{}, sessions: map[string]string{}}
}

// reserveSession claims a session for a run that is about to start.
//
// It reports false when a live run already owns the session. The claim is
// taken before the backend is asked to start, because checking and starting
// cannot be one step: the store's lock is what makes the decision atomic.
func (s *runStore) reserveSession(sessionID, runID string) bool {
	if sessionID == "" {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if owner, ok := s.sessions[sessionID]; ok && owner != runID {
		return false
	}
	s.sessions[sessionID] = runID
	return true
}

// releaseSession drops a claim.
//
// A claim owned by another run is left alone: a run that finishes late must
// not free the session its successor is using.
func (s *runStore) releaseSession(sessionID, runID string) {
	if sessionID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessions[sessionID] == runID {
		delete(s.sessions, sessionID)
	}
}

// liveSession reports the run that currently owns a session.
func (s *runStore) liveSession(sessionID string) (string, bool) {
	if sessionID == "" {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	owner, ok := s.sessions[sessionID]
	return owner, ok
}

// get returns one run.
func (s *runStore) get(id string) (*runState, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, ok := s.byID[id]
	return state, ok
}

// all returns the runs in creation order.
func (s *runStore) all() []Run {
	s.mu.Lock()
	defer s.mu.Unlock()
	runs := make([]Run, 0, len(s.order))
	for _, id := range s.order {
		if state, ok := s.byID[id]; ok {
			runs = append(runs, state.run)
		}
	}
	return runs
}

// count is the number of runs the server knows.
func (s *runStore) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.order)
}

// liveCount is the number of runs that have not finished.
//
// The store keeps finished runs for their replay buffer and their state, so
// "how many runs do I know" and "how many are running" are different
// questions; the metrics endpoint asks the second one.
func (s *runStore) liveCount() int {
	s.mu.Lock()
	states := make([]*runState, 0, len(s.order))
	for _, id := range s.order {
		if state, ok := s.byID[id]; ok {
			states = append(states, state)
		}
	}
	s.mu.Unlock()
	live := 0
	for _, state := range states {
		state.mu.Lock()
		finished := state.finished
		state.mu.Unlock()
		if !finished {
			live++
		}
	}
	return live
}

// randomID returns n random bytes as hex.
func randomID(n int) string {
	buffer := make([]byte, n)
	if _, err := rand.Read(buffer); err != nil {
		return hex.EncodeToString([]byte(time.Now().Format(time.RFC3339Nano)))[:n*2]
	}
	return hex.EncodeToString(buffer)
}
