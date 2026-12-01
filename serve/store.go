package serve

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"
)

// runMeta is what the journal records about a run that the Run interface does
// not expose: what the run was asked to do, and which surface started it.
type runMeta struct {
	// prompt is the truncated prompt the run started with.
	prompt string
	// kind is the surface: "run", "workflow" or "a2a".
	kind string
}

// runState is one run plus everything the HTTP surface needs about it: the
// records for replay, the live subscribers, and the result.
type runState struct {
	run     Run
	created time.Time
	meta    runMeta
	// history marks a run adopted from the journal. It has no backend behind
	// it: it can be read, but not driven.
	history bool
	// store owns this state; a finished run releases its session claim
	// through it.
	store *runStore

	mu      sync.Mutex
	records []string
	subs    map[chan string]struct{}
	dropped int
	// events counts every record the run produced, including the ones the
	// replay buffer had to drop. It is the number the journal keeps.
	events   int
	finished bool
	result   Result
	// status is the journal vocabulary: running, finished, failed or
	// interrupted.
	status  string
	endedAt time.Time
	// done is closed when the run has finished and every record was
	// published, so a streaming client can drain and stop.
	done chan struct{}
	// closing guards done against a double close.
	closing sync.Once
}

// newRunState builds the state of one run.
func newRunState(run Run, meta runMeta, created time.Time) *runState {
	if meta.kind == "" {
		meta.kind = "run"
	}
	return &runState{
		run:     run,
		created: created,
		meta:    meta,
		subs:    map[chan string]struct{}{},
		status:  StatusRunning,
		done:    make(chan struct{}),
	}
}

// add journals a run as running and then registers it.
//
// The journal line is written outside the store lock: the index stays as
// cheap to read as it was, and no handler waits on a disk flush.
func (s *runStore) add(run Run, meta runMeta) *runState {
	state := newRunState(run, meta, time.Now())
	state.store = s
	s.mu.Lock()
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
	s.mu.Unlock()
	s.persist(state.entry())
	return state
}

// publish appends a record and hands it to every live subscriber.
func (s *runState) publish(record string) {
	s.mu.Lock()
	s.events++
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

// isFinished reports whether the run reached a terminal state.
func (s *runState) isFinished() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.finished
}

// isHistory reports whether the run was adopted from the journal.
func (s *runState) isHistory() bool { return s.history }

// setResult stores the outcome and closes the journal's view of the run.
func (s *runState) setResult(result Result, at time.Time) {
	s.mu.Lock()
	s.result = result
	s.status = statusForResult(result)
	s.endedAt = at
	s.mu.Unlock()
}

// markInterrupted records a run that stopped without an ending.
//
// It is the same judgement restore makes about a stale running line, applied
// while the process is still alive: a run whose backend never reported back
// did not finish either.
func (s *runState) markInterrupted(at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status != StatusRunning {
		return
	}
	s.status = StatusInterrupted
	s.endedAt = at
	s.finished = true
	s.result = Result{Finished: true, StopReason: StatusInterrupted}
}

// entry is the journal snapshot of this run.
//
// It never contains records: the event stream belongs to the session, and
// copying it here would be the second, weaker copy of a durable file.
func (s *runState) entry() runEntry {
	s.mu.Lock()
	status := s.status
	ended := s.endedAt
	result := s.result
	events := s.events
	s.mu.Unlock()
	entry := runEntry{
		Version:    runLogVersion,
		RunID:      s.run.ID(),
		SessionID:  s.run.SessionID(),
		Kind:       s.meta.kind,
		Prompt:     s.meta.prompt,
		Status:     status,
		StartedAt:  s.created.UTC(),
		StopReason: result.StopReason,
		Error:      result.Error,
		Records:    events,
	}
	if !ended.IsZero() {
		utc := ended.UTC()
		entry.EndedAt = &utc
	}
	return entry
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
	events := s.events
	status := s.status
	ended := s.endedAt
	s.mu.Unlock()
	out := map[string]any{
		"id":         s.run.ID(),
		"session_id": s.run.SessionID(),
		"created_at": s.created.UTC().Format(time.RFC3339),
		"finished":   finished,
		"status":     status,
		"history":    s.history,
		"result":     result,
		"records":    events,
	}
	if s.meta.kind != "" {
		out["kind"] = s.meta.kind
	}
	if s.meta.prompt != "" {
		out["prompt"] = s.meta.prompt
	}
	if !ended.IsZero() {
		out["ended_at"] = ended.UTC().Format(time.RFC3339)
	}
	return out
}

// historicRun is a run restored from the journal.
//
// The backend that drove it died with the previous process, so there is
// nothing to abort, nothing to prompt, and no records to replay: the event
// stream lives in the session transcript, which outlives the server. The type
// exists so the read paths keep one shape — a restored run is a run, just not
// a live one.
type historicRun struct {
	entry   runEntry
	records chan string
	done    chan struct{}
}

// newHistoricRun builds a closed run: every channel is already done.
func newHistoricRun(entry runEntry) *historicRun {
	run := &historicRun{
		entry:   entry,
		records: make(chan string),
		done:    make(chan struct{}),
	}
	close(run.records)
	close(run.done)
	return run
}

func (h *historicRun) ID() string             { return h.entry.RunID }
func (h *historicRun) SessionID() string      { return h.entry.SessionID }
func (h *historicRun) Records() <-chan string { return h.records }
func (h *historicRun) Done() <-chan struct{}  { return h.done }

// Result is the persisted outcome. The answer text is not journalled: it is in
// the session, which is where a reader should look for it.
func (h *historicRun) Result() Result {
	return Result{Finished: true, StopReason: h.entry.StopReason, Error: h.entry.Error}
}

// Prompt refuses: the process that could queue work into this session is gone.
func (h *historicRun) Prompt(context.Context, string) error { return ErrRunHistory }

// Abort does nothing: a restored run is already over. The HTTP handler answers
// 410 before it gets here.
func (h *historicRun) Abort(string) {}

// Close does nothing: a restored run holds no resources.
func (h *historicRun) Close() error { return nil }

// runStore indexes runs by id and by the session they write to.
type runStore struct {
	mu    sync.Mutex
	byID  map[string]*runState
	order []string
	// journal is the append-only metadata log. A nil journal means
	// persistence is off, which is the library default: an embedding program
	// should not write into someone's home directory unasked.
	journal *runLog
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

// persist appends one metadata snapshot.
//
// The store lock is not held here: the journal has a lock of its own, and an
// fsync under the index lock would put every handler behind the slowest disk
// write.
func (s *runStore) persist(entry runEntry) {
	if s.journal == nil {
		return
	}
	// A failed write is counted inside the journal and shown on /metrics: a
	// run must not fail because its metadata could not be filed.
	_ = s.journal.append(entry)
}

// restore adopts journal entries as read-only runs and returns how many it
// took.
//
// A line that still says "running" was written by a process that never wrote
// its ending: the run did not finish, the process died. Such a run is
// rewritten as interrupted, and the repair is appended — the journal is
// append-only, and a repair is only one more fact about the run.
func (s *runStore) restore(entries []runEntry, now func() time.Time) int {
	restored := 0
	for _, entry := range entries {
		repaired := entry.Status == StatusRunning
		if repaired {
			entry.Status = StatusInterrupted
			entry.StopReason = StatusInterrupted
			ended := now().UTC()
			entry.EndedAt = &ended
		}
		created := entry.StartedAt
		if created.IsZero() {
			created = now()
		}
		run := newHistoricRun(entry)
		state := newRunState(run, runMeta{prompt: entry.Prompt, kind: entry.Kind}, created)
		state.history = true
		state.finished = true
		state.status = entry.Status
		state.events = entry.Records
		state.result = run.Result()
		if entry.EndedAt != nil {
			state.endedAt = *entry.EndedAt
		}
		// A restored run is over: close its done channel so nothing that waits
		// on it can hang, whatever path reaches it.
		state.finish()
		s.mu.Lock()
		if _, exists := s.byID[entry.RunID]; !exists {
			s.byID[entry.RunID] = state
			s.order = append(s.order, entry.RunID)
			restored++
		}
		s.mu.Unlock()
		if repaired {
			s.persist(entry)
		}
	}
	return restored
}

// settle gives the run pumps a moment to journal their ending, then records
// whatever is still running as interrupted.
//
// Server.Close aborts the runs it owns, but the terminal line is written by the
// pump; without the wait a clean shutdown would race the journal and a finished
// run could be recovered as interrupted. The timeout bounds what a backend that
// ignores Abort costs: the journal then says what it can — the run did not
// finish.
func (s *runStore) settle(timeout time.Duration, now func() time.Time) {
	if s.journal == nil {
		// Nothing to write: a server without persistence keeps the shutdown
		// path exactly as it was before the journal existed.
		return
	}
	states := s.states()
	deadline := time.Now().Add(timeout)
	for _, state := range states {
		if state.isFinished() {
			continue
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			break
		}
		timer := time.NewTimer(remaining)
		select {
		case <-state.done:
			timer.Stop()
		case <-timer.C:
		}
	}
	for _, state := range states {
		if state.isFinished() {
			continue
		}
		state.markInterrupted(now())
		s.persist(state.entry())
		// A stream still attached to a run that will never report deserves
		// an end frame, not a connection that hangs until the socket dies.
		state.finish()
	}
}

// closeJournal stops accepting journal writes.
func (s *runStore) closeJournal() {
	if s.journal == nil {
		return
	}
	_ = s.journal.close()
}

// skippedLines is how many journal lines the last load could not use.
func (s *runStore) skippedLines() int { return s.journal.skippedCount() }

// logErrors is how many journal appends failed.
func (s *runStore) logErrors() int { return s.journal.failureCount() }

// historyCount is the number of runs adopted from the journal.
func (s *runStore) historyCount() int {
	count := 0
	for _, state := range s.states() {
		if state.isHistory() {
			count++
		}
	}
	return count
}

// get returns one run.
func (s *runStore) get(id string) (*runState, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, ok := s.byID[id]
	return state, ok
}

// states returns the runs in creation order.
func (s *runStore) states() []*runState {
	s.mu.Lock()
	defer s.mu.Unlock()
	states := make([]*runState, 0, len(s.order))
	for _, id := range s.order {
		if state, ok := s.byID[id]; ok {
			states = append(states, state)
		}
	}
	return states
}

// all returns the runs in creation order.
func (s *runStore) all() []Run {
	states := s.states()
	runs := make([]Run, 0, len(states))
	for _, state := range states {
		runs = append(runs, state.run)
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
// The store keeps finished and restored runs for their state, so "how many
// runs do I know" and "how many are running" are different questions; the
// metrics endpoint asks the second one.
func (s *runStore) liveCount() int {
	live := 0
	for _, state := range s.states() {
		if !state.isFinished() {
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
