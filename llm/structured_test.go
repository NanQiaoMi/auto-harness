package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// scriptedReply is one queued provider answer.
type scriptedReply struct {
	content   string
	toolCalls []ToolCall
	err       error
}

// scriptedProvider answers each request with the next queued reply and
// records the request it saw.
type scriptedProvider struct {
	name    string
	replies []scriptedReply
	reqs    []ChatRequest
}

func (p *scriptedProvider) Name() string { return p.name }

func (p *scriptedProvider) Chat(ctx context.Context, req ChatRequest) (Stream, error) {
	index := len(p.reqs)
	p.reqs = append(p.reqs, req)
	if index >= len(p.replies) {
		return nil, errors.New("scripted provider: unexpected request")
	}
	reply := p.replies[index]
	if reply.err != nil {
		return nil, reply.err
	}
	out := &Message{Role: RoleAssistant, Content: reply.content, ToolCalls: reply.toolCalls}
	return &fakeStream{events: []StreamEvent{{
		Type:    EventDone,
		Message: out,
		Usage:   Usage{InputTokens: 10, OutputTokens: 4},
	}}}, nil
}

func verdictSchema() *ResponseSchema {
	return &ResponseSchema{
		Name: "verdict",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"pass":   map[string]any{"type": "boolean"},
				"reason": map[string]any{"type": "string"},
			},
			"required":             []string{"pass", "reason"},
			"additionalProperties": false,
		},
	}
}

type verdict struct {
	Pass   bool   `json:"pass"`
	Reason string `json:"reason"`
}

func TestCompleteJSONAcceptsValidAnswer(t *testing.T) {
	provider := &scriptedProvider{replies: []scriptedReply{
		{content: `{"pass":true,"reason":"looks right"}`},
	}}
	var got verdict
	usage, err := CompleteJSON(context.Background(), provider, ChatRequest{
		Model:    "m",
		Messages: []Message{{Role: RoleUser, Content: "grade it"}},
	}, verdictSchema(), &got)
	if err != nil {
		t.Fatalf("CompleteJSON: %v", err)
	}
	if !got.Pass || got.Reason != "looks right" {
		t.Fatalf("verdict = %+v", got)
	}
	if usage.InputTokens != 10 || usage.OutputTokens != 4 {
		t.Fatalf("usage = %+v", usage)
	}
	if len(provider.reqs) != 1 {
		t.Fatalf("requests = %d, want 1", len(provider.reqs))
	}
	req := provider.reqs[0]
	if req.ResponseSchema == nil || req.ResponseSchema.Name != "verdict" {
		t.Fatalf("request schema = %+v", req.ResponseSchema)
	}
	if len(req.Messages) != 2 || !strings.Contains(req.Messages[1].Content, "JSON Schema") {
		t.Fatalf("request messages = %+v", req.Messages)
	}
}

func TestCompleteJSONRepairsOnce(t *testing.T) {
	provider := &scriptedProvider{replies: []scriptedReply{
		{content: `{"pass":"yes","reason":"wrong type"}`},
		{content: `{"pass":false,"reason":"fixed"}`},
	}}
	var got verdict
	usage, err := CompleteJSON(context.Background(), provider, ChatRequest{
		Model:    "m",
		Messages: []Message{{Role: RoleUser, Content: "grade it"}},
	}, verdictSchema(), &got)
	if err != nil {
		t.Fatalf("CompleteJSON: %v", err)
	}
	if got.Pass || got.Reason != "fixed" {
		t.Fatalf("verdict = %+v", got)
	}
	if usage.InputTokens != 20 || usage.OutputTokens != 8 {
		t.Fatalf("usage = %+v, want both attempts accumulated", usage)
	}
	if len(provider.reqs) != 2 {
		t.Fatalf("requests = %d, want 2", len(provider.reqs))
	}
	repair := provider.reqs[1].Messages
	if len(repair) != 4 {
		t.Fatalf("repair messages = %d, want 4: %+v", len(repair), repair)
	}
	if repair[2].Role != RoleAssistant || repair[2].Content != `{"pass":"yes","reason":"wrong type"}` {
		t.Fatalf("repair assistant message = %+v", repair[2])
	}
	if repair[3].Role != RoleUser || !strings.Contains(repair[3].Content, "rejected") {
		t.Fatalf("repair user message = %+v", repair[3])
	}
}

func TestCompleteJSONFailsAfterOneRepair(t *testing.T) {
	provider := &scriptedProvider{replies: []scriptedReply{
		{content: "not json at all"},
		{content: `{"pass":true}`},
	}}
	var got verdict
	_, err := CompleteJSON(context.Background(), provider, ChatRequest{
		Model:    "m",
		Messages: []Message{{Role: RoleUser, Content: "grade it"}},
	}, verdictSchema(), &got)
	if err == nil || !errors.Is(err, ErrStructuredOutput) {
		t.Fatalf("error = %v, want ErrStructuredOutput", err)
	}
	if !strings.Contains(err.Error(), "no valid JSON after one repair") {
		t.Fatalf("error = %v", err)
	}
	if len(provider.reqs) != 2 {
		t.Fatalf("requests = %d, want exactly one repair", len(provider.reqs))
	}
}

func TestCompleteJSONReadsToolCallAnswer(t *testing.T) {
	provider := &scriptedProvider{replies: []scriptedReply{
		{toolCalls: []ToolCall{{ID: "toolu_1", Name: "verdict", Arguments: json.RawMessage(`{"pass":true,"reason":"from tool"}`)}}},
	}}
	var got verdict
	if _, err := CompleteJSON(context.Background(), provider, ChatRequest{
		Model:    "m",
		Messages: []Message{{Role: RoleUser, Content: "grade it"}},
	}, verdictSchema(), &got); err != nil {
		t.Fatalf("CompleteJSON: %v", err)
	}
	if !got.Pass || got.Reason != "from tool" {
		t.Fatalf("verdict = %+v", got)
	}
}

func TestCompleteJSONExtractsFencedJSON(t *testing.T) {
	provider := &scriptedProvider{replies: []scriptedReply{
		{content: "Here is the result:\n```json\n{\"pass\":true,\"reason\":\"fenced\"}\n```\nThanks."},
	}}
	var got verdict
	if _, err := CompleteJSON(context.Background(), provider, ChatRequest{
		Model:    "m",
		Messages: []Message{{Role: RoleUser, Content: "grade it"}},
	}, verdictSchema(), &got); err != nil {
		t.Fatalf("CompleteJSON: %v", err)
	}
	if got.Reason != "fenced" {
		t.Fatalf("verdict = %+v", got)
	}
}

func TestCompleteJSONDegradesWhenSchemaIsRejected(t *testing.T) {
	provider := &scriptedProvider{replies: []scriptedReply{
		{err: errors.New(`openai: 400 Bad Request: {"error":{"message":"response_format is not supported"}}`)},
		{content: `{"pass":true,"reason":"prompt only"}`},
	}}
	var got verdict
	if _, err := CompleteJSON(context.Background(), provider, ChatRequest{
		Model:    "m",
		Messages: []Message{{Role: RoleUser, Content: "grade it"}},
	}, verdictSchema(), &got); err != nil {
		t.Fatalf("CompleteJSON: %v", err)
	}
	if got.Reason != "prompt only" {
		t.Fatalf("verdict = %+v", got)
	}
	if len(provider.reqs) != 2 {
		t.Fatalf("requests = %d, want 2", len(provider.reqs))
	}
	if provider.reqs[0].ResponseSchema == nil {
		t.Fatal("first request should carry the native schema")
	}
	if provider.reqs[1].ResponseSchema != nil {
		t.Fatal("retry after a rejection should drop the native schema")
	}
}

func TestCompleteJSONDoesNotRepairTransportErrors(t *testing.T) {
	provider := &scriptedProvider{replies: []scriptedReply{
		{err: errors.New("dial tcp: connection refused")},
		{content: `{"pass":true,"reason":"should not run"}`},
	}}
	var got verdict
	_, err := CompleteJSON(context.Background(), provider, ChatRequest{
		Model:    "m",
		Messages: []Message{{Role: RoleUser, Content: "grade it"}},
	}, verdictSchema(), &got)
	if err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("error = %v", err)
	}
	if len(provider.reqs) != 1 {
		t.Fatalf("requests = %d, want 1", len(provider.reqs))
	}
}

func TestOpenAIResponseSchemaWire(t *testing.T) {
	var got openAIRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, `data: {"choices":[{"delta":{"content":"{\"pass\":true,\"reason\":\"ok\"}"}}]}`+"\n\n")
		io.WriteString(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\n")
		io.WriteString(w, `data: [DONE]`+"\n\n")
	}))
	defer srv.Close()

	provider := NewOpenAIProvider("key", srv.URL)
	var answer answerFixture
	if _, err := CompleteJSON(context.Background(), provider, ChatRequest{
		Model:    "gpt-test",
		Messages: []Message{{Role: RoleUser, Content: "grade"}},
	}, verdictSchema(), &answer); err != nil {
		t.Fatalf("CompleteJSON: %v", err)
	}
	if got.ResponseFormat == nil || got.ResponseFormat.Type != "json_schema" {
		t.Fatalf("response_format = %+v", got.ResponseFormat)
	}
	if got.ResponseFormat.JSONSchema == nil || got.ResponseFormat.JSONSchema.Name != "verdict" {
		t.Fatalf("json_schema = %+v", got.ResponseFormat.JSONSchema)
	}
	if got.ResponseFormat.JSONSchema.Schema["type"] != "object" {
		t.Fatalf("schema = %+v", got.ResponseFormat.JSONSchema.Schema)
	}
}

type answerFixture struct {
	Pass   bool   `json:"pass"`
	Reason string `json:"reason"`
}

func TestGeminiResponseSchemaWire(t *testing.T) {
	var got geminiRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, `data: {"candidates":[{"content":{"role":"model","parts":[{"text":"{\"pass\":true,\"reason\":\"ok\"}"}]},"finishReason":"STOP"}]}`+"\n\n")
	}))
	defer srv.Close()

	provider := NewGeminiProvider("key", srv.URL)
	var answer answerFixture
	if _, err := CompleteJSON(context.Background(), provider, ChatRequest{
		Model:    "gemini-test",
		Messages: []Message{{Role: RoleUser, Content: "grade"}},
	}, verdictSchema(), &answer); err != nil {
		t.Fatalf("CompleteJSON: %v", err)
	}
	config := got.GenerationConfig
	if config == nil || config.ResponseMimeType != "application/json" {
		t.Fatalf("generationConfig = %+v", config)
	}
	if config.ResponseSchema["type"] != "OBJECT" {
		t.Fatalf("responseSchema type = %v", config.ResponseSchema["type"])
	}
	properties, _ := config.ResponseSchema["properties"].(map[string]any)
	pass, _ := properties["pass"].(map[string]any)
	if pass["type"] != "BOOLEAN" {
		t.Fatalf("responseSchema pass = %+v", pass)
	}
	if _, hasAdditional := config.ResponseSchema["additionalProperties"]; hasAdditional {
		t.Fatalf("Gemini must not see additionalProperties: %+v", config.ResponseSchema)
	}
}

func TestGeminiResponseSchemaDropsUnsupportedKeys(t *testing.T) {
	converted := geminiResponseSchema(map[string]any{
		"type":        "string",
		"pattern":     "^[a-z]+$",
		"description": "a name",
		"enum":        []any{"a", 2},
	})
	if _, ok := converted["pattern"]; ok {
		t.Fatalf("pattern must be dropped: %+v", converted)
	}
	if _, ok := converted["enum"]; ok {
		t.Fatalf("a mixed enum must be dropped rather than truncated: %+v", converted)
	}
	if converted["type"] != "STRING" || converted["description"] != "a name" {
		t.Fatalf("converted = %+v", converted)
	}
}

func TestAnthropicResponseSchemaForcesTool(t *testing.T) {
	var got anthropicRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		events := []string{
			`event: message_start`,
			`data: {"type":"message_start","message":{"usage":{"input_tokens":9,"output_tokens":0}}}`,
			`event: content_block_start`,
			`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"verdict","input":{}}}`,
			`event: content_block_delta`,
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"pass\":true,"}}`,
			`event: content_block_delta`,
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"\"reason\":\"tool\"}"}}`,
			`event: content_block_stop`,
			`data: {"type":"content_block_stop","index":0}`,
			`event: message_delta`,
			`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":4}}`,
			`event: message_stop`,
			`data: {"type":"message_stop"}`,
		}
		for _, e := range events {
			io.WriteString(w, e+"\n")
			if strings.HasPrefix(e, "data:") {
				io.WriteString(w, "\n")
				flusher.Flush()
			}
		}
	}))
	defer srv.Close()

	provider := NewAnthropicProvider("key", srv.URL)
	var answer answerFixture
	if _, err := CompleteJSON(context.Background(), provider, ChatRequest{
		Model:    "claude-test",
		Messages: []Message{{Role: RoleUser, Content: "grade"}},
	}, verdictSchema(), &answer); err != nil {
		t.Fatalf("CompleteJSON: %v", err)
	}
	if !answer.Pass || answer.Reason != "tool" {
		t.Fatalf("answer = %+v", answer)
	}
	if got.ToolChoice == nil || got.ToolChoice.Type != "tool" || got.ToolChoice.Name != "verdict" {
		t.Fatalf("tool_choice = %+v", got.ToolChoice)
	}
	last := got.Tools[len(got.Tools)-1]
	if last.Name != "verdict" || last.InputSchema["type"] != "object" {
		t.Fatalf("synthetic tool = %+v", last)
	}
	if got.Thinking != nil {
		t.Fatalf("forced tool use must disable thinking: %+v", got.Thinking)
	}
}
