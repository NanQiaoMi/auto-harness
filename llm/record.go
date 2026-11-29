package llm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// RecordSchemaVersion identifies the recorded-exchange format.
const RecordSchemaVersion = "1.0"

// RecordedEvent is one stream event in a recorded exchange.
//
// It is the wire shape of StreamEvent: the replay side reconstructs the
// original event from it, so the fields must stay in sync with the
// stream contract (deltas, tool calls, the final message and usage).
type RecordedEvent struct {
	Type       EventType `json:"type"`
	Text       string    `json:"text,omitempty"`
	ToolCall   *ToolCall `json:"tool_call,omitempty"`
	Message    *Message  `json:"message,omitempty"`
	StopReason string    `json:"stop_reason,omitempty"`
	Usage      Usage     `json:"usage,omitempty"`
}

// RecordedExchange is one request and the stream it produced.
//
// Hash is derived from the request. It is the replay key: the same
// model, system prompt, messages and tools produce the same hash, so a
// run that is repeated identically can be replayed without a network.
type RecordedExchange struct {
	SchemaVersion   string          `json:"schema_version"`
	Hash            string          `json:"hash"`
	Model           string          `json:"model"`
	RequestMessages int             `json:"request_messages"`
	RequestTools    int             `json:"request_tools"`
	Events          []RecordedEvent `json:"events,omitempty"`
	Usage           Usage           `json:"usage,omitempty"`
	// Incomplete marks a stream that was closed before it ended. It is
	// still recorded so a cancelled run can be diagnosed.
	Incomplete bool `json:"incomplete,omitempty"`
	// Error is a transport error that ended the stream.
	Error      string `json:"error,omitempty"`
	RecordedAt string `json:"recorded_at"`
}

// HashRequest returns the stable replay key for a chat request.
//
// encoding/json sorts map keys, so the tool parameter schemas do not
// make the hash depend on Go map iteration order.
func HashRequest(req ChatRequest) string {
	encoded, err := json.Marshal(req)
	if err != nil {
		// The request only contains marshalable types; a failure here
		// means a provider returned something malformed. Hashing the
		// error text keeps recording honest instead of panicking.
		encoded = []byte(fmt.Sprintf("marshal-error: %v", err))
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

// Recorder writes provider exchanges to a JSONL file.
//
// A Recorder is shared by every provider the registry builds during one
// run, so a multi-provider session records into one file. The file
// contains prompts and completions: callers should treat it like a
// session transcript (0600, never committed).
type Recorder struct {
	mu   sync.Mutex
	file *os.File
	enc  *json.Encoder
}

// NewRecorder creates (or truncates) a recording file.
func NewRecorder(path string) (*Recorder, error) {
	if path == "" {
		return nil, fmt.Errorf("llm: recorder needs a path")
	}
	dir := filepath.Dir(path)
	if dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("llm: create recording dir: %w", err)
		}
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("llm: open recording: %w", err)
	}
	return &Recorder{file: file, enc: json.NewEncoder(file)}, nil
}

// Wrap returns a provider that records every exchange through r.
func (r *Recorder) Wrap(provider Provider) Provider {
	if provider == nil {
		return nil
	}
	return &recordingProvider{Provider: provider, recorder: r}
}

// Close flushes and closes the recording file.
func (r *Recorder) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.file == nil {
		return nil
	}
	err := r.file.Close()
	r.file = nil
	return err
}

func (r *Recorder) write(exchange *RecordedExchange) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.file == nil || r.enc == nil {
		return
	}
	_ = r.enc.Encode(exchange)
}

type recordingProvider struct {
	Provider
	recorder *Recorder
}

func (p *recordingProvider) Chat(ctx context.Context, req ChatRequest) (Stream, error) {
	hash := HashRequest(req)
	stream, err := p.Provider.Chat(ctx, req)
	if err != nil {
		p.recorder.write(&RecordedExchange{
			SchemaVersion:   RecordSchemaVersion,
			Hash:            hash,
			Model:           req.Model,
			RequestMessages: len(req.Messages),
			RequestTools:    len(req.Tools),
			Error:           err.Error(),
			RecordedAt:      time.Now().UTC().Format(time.RFC3339Nano),
		})
		return nil, err
	}
	return &recordingStream{
		Stream:   stream,
		recorder: p.recorder,
		hash:     hash,
		req:      req,
	}, nil
}

type recordingStream struct {
	Stream
	recorder *Recorder
	hash     string
	req      ChatRequest

	mu         sync.Mutex
	events     []RecordedEvent
	usage      Usage
	finished   bool
	incomplete bool
}

func (s *recordingStream) Recv() (StreamEvent, error) {
	event, err := s.Stream.Recv()

	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		if err == io.EOF {
			s.finishLocked(nil, false)
		} else {
			s.finishLocked(err, true)
		}
		return event, err
	}
	s.events = append(s.events, recordEvent(event))
	if event.Type == EventDone {
		s.usage = event.Usage
	}
	return event, nil
}

func (s *recordingStream) Close() error {
	err := s.Stream.Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finishLocked(nil, true)
	return err
}

func (s *recordingStream) finishLocked(streamErr error, incomplete bool) {
	if s.finished {
		return
	}
	s.finished = true
	if streamErr == nil && incomplete && len(s.events) > 0 {
		// A clean Close still leaves a partial stream; that is what
		// Incomplete is for.
		s.incomplete = true
	}
	exchange := &RecordedExchange{
		SchemaVersion:   RecordSchemaVersion,
		Hash:            s.hash,
		Model:           s.req.Model,
		RequestMessages: len(s.req.Messages),
		RequestTools:    len(s.req.Tools),
		Events:          append([]RecordedEvent(nil), s.events...),
		Usage:           s.usage,
		Incomplete:      s.incomplete,
		RecordedAt:      time.Now().UTC().Format(time.RFC3339Nano),
	}
	if streamErr != nil {
		exchange.Error = streamErr.Error()
	}
	s.recorder.write(exchange)
}

// ReplayProvider serves recorded exchanges instead of calling a model.
//
// It implements Provider so it can be wrapped around every provider the
// registry builds: a run recorded once can be repeated offline, which
// is what makes deterministic regression tests possible.
type ReplayProvider struct {
	mu        sync.Mutex
	exchanges map[string][]*RecordedExchange
	next      map[string]int
	path      string
	records   int
}

// LoadReplay reads a JSONL recording.
func LoadReplay(path string) (*ReplayProvider, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("llm: open replay: %w", err)
	}
	defer file.Close()

	provider := &ReplayProvider{
		exchanges: map[string][]*RecordedExchange{},
		next:      map[string]int{},
		path:      path,
	}
	decoder := json.NewDecoder(file)
	for {
		var exchange RecordedExchange
		if err := decoder.Decode(&exchange); err != nil {
			if err == io.EOF {
				break
			}
			return nil, fmt.Errorf("llm: replay %s: %w", path, err)
		}
		if exchange.SchemaVersion != "" && exchange.SchemaVersion != RecordSchemaVersion {
			return nil, fmt.Errorf("llm: replay %s: unsupported schema version %q", path, exchange.SchemaVersion)
		}
		if exchange.Hash == "" {
			return nil, fmt.Errorf("llm: replay %s: exchange without a request hash", path)
		}
		copy := exchange
		provider.exchanges[exchange.Hash] = append(provider.exchanges[exchange.Hash], &copy)
		provider.records++
	}
	if provider.records == 0 {
		return nil, fmt.Errorf("llm: replay %s: no recorded exchanges", path)
	}
	return provider, nil
}

// Name identifies the replay provider in events.
func (r *ReplayProvider) Name() string { return "replay" }

// Records reports how many exchanges were loaded.
func (r *ReplayProvider) Records() int { return r.records }

// Chat returns the next recorded stream for the request.
func (r *ReplayProvider) Chat(ctx context.Context, req ChatRequest) (Stream, error) {
	hash := HashRequest(req)
	r.mu.Lock()
	list := r.exchanges[hash]
	index := r.next[hash]
	if index >= len(list) {
		r.mu.Unlock()
		return nil, fmt.Errorf(
			"replay: no recorded response for request %s (model %q, %d messages, %d tools); %d exchange(s) for this hash",
			shortHash(hash), req.Model, len(req.Messages), len(req.Tools), len(list))
	}
	exchange := list[index]
	r.next[hash] = index + 1
	r.mu.Unlock()

	events := make([]StreamEvent, 0, len(exchange.Events))
	for _, event := range exchange.Events {
		events = append(events, streamEventFromRecord(event))
	}
	var streamErr error
	if exchange.Error != "" {
		streamErr = fmt.Errorf("replayed stream error: %s", exchange.Error)
	}
	return &replayStream{events: events, err: streamErr}, nil
}

func shortHash(hash string) string {
	if len(hash) > 12 {
		return hash[:12]
	}
	return hash
}

type replayStream struct {
	mu     sync.Mutex
	events []StreamEvent
	err    error
}

func (s *replayStream) Recv() (StreamEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.events) == 0 {
		if s.err != nil {
			err := s.err
			s.err = nil
			return StreamEvent{}, err
		}
		return StreamEvent{}, io.EOF
	}
	event := s.events[0]
	s.events = s.events[1:]
	return event, nil
}

func (s *replayStream) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = nil
	s.err = nil
	return nil
}

func recordEvent(event StreamEvent) RecordedEvent {
	out := RecordedEvent{
		Type:       event.Type,
		Text:       event.Text,
		StopReason: event.StopReason,
		Usage:      event.Usage,
	}
	out.ToolCall = cloneToolCall(event.ToolCall)
	out.Message = cloneMessage(event.Message)
	return out
}

func streamEventFromRecord(event RecordedEvent) StreamEvent {
	return StreamEvent{
		Type:       event.Type,
		Text:       event.Text,
		ToolCall:   cloneToolCall(event.ToolCall),
		Message:    cloneMessage(event.Message),
		StopReason: event.StopReason,
		Usage:      event.Usage,
	}
}

func cloneToolCall(call *ToolCall) *ToolCall {
	if call == nil {
		return nil
	}
	copy := *call
	copy.Arguments = append(json.RawMessage(nil), call.Arguments...)
	return &copy
}

func cloneMessage(message *Message) *Message {
	if message == nil {
		return nil
	}
	copy := *message
	if message.Images != nil {
		copy.Images = make([]Image, len(message.Images))
		for i, image := range message.Images {
			copy.Images[i] = image
			if image.Data != nil {
				copy.Images[i].Data = append([]byte(nil), image.Data...)
			}
		}
	}
	if message.ToolCalls != nil {
		copy.ToolCalls = make([]ToolCall, len(message.ToolCalls))
		for i, call := range message.ToolCalls {
			copy.ToolCalls[i] = call
			copy.ToolCalls[i].Arguments = append(json.RawMessage(nil), call.Arguments...)
		}
	}
	return &copy
}
