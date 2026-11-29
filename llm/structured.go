package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/NanQiaoMi/auto-harness/jsonschema"
)

// DefaultResponseSchemaName labels a schema that did not provide a name.
const DefaultResponseSchemaName = "structured_output"

// ErrStructuredOutput marks a completion that never produced a valid
// JSON answer, even after the repair retry. Callers can test for it
// with errors.Is.
var ErrStructuredOutput = errors.New("structured output")

// schemaRejectPattern matches endpoint errors that mean "this request
// field is not supported here". Only those degrade to prompt-only
// output; a quota or auth error must stay visible to the caller.
var schemaRejectPattern = regexp.MustCompile(`(?i)response_format|json_schema|json schema|responseschema|structured[ _-]?output`)

func responseSchemaName(schema *ResponseSchema) string {
	if schema == nil || strings.TrimSpace(schema.Name) == "" {
		return DefaultResponseSchemaName
	}
	return strings.TrimSpace(schema.Name)
}

// schemaRejected reports whether a provider error is about the native
// schema field rather than about the account or the request content.
func schemaRejected(err error) bool {
	return err != nil && schemaRejectPattern.MatchString(err.Error())
}

// CompleteJSON asks provider for one JSON value that conforms to
// schema, then decodes it into out.
//
// The schema is sent twice on purpose: natively for providers that
// support constrained decoding, and as an instruction message so a
// gateway that silently ignores the native field — or a repair retry
// after the fact — still knows the target. A parse or validation
// failure gets exactly one repair attempt: the model's previous answer
// and the concrete error are sent back, and it must answer again.
// Transport errors are not repaired; the model cannot fix them.
//
// An endpoint that rejects the native field (an OpenAI-compatible
// gateway without json_schema support, for example) is retried once
// without it, leaving the prompt instruction and local validation to
// carry the contract.
func CompleteJSON(ctx context.Context, provider Provider, req ChatRequest, schema *ResponseSchema, out any) (Usage, error) {
	if provider == nil {
		return Usage{}, fmt.Errorf("%w: no provider", ErrStructuredOutput)
	}
	if schema == nil || schema.Schema == nil {
		return Usage{}, fmt.Errorf("%w: a schema is required", ErrStructuredOutput)
	}
	if out == nil {
		return Usage{}, fmt.Errorf("%w: an output value is required", ErrStructuredOutput)
	}

	work := req
	work.Messages = make([]Message, 0, len(req.Messages)+1)
	work.Messages = append(work.Messages, req.Messages...)
	work.Messages = append(work.Messages, Message{
		Role:    RoleUser,
		Content: schemaInstruction(responseSchemaName(schema), schema.Schema),
	})
	work.ResponseSchema = schema
	// Forced JSON and extended reasoning do not mix on every provider.
	// The answer matters more than the reasoning for a structured call.
	work.Thinking = false

	var usage Usage
	native := true

	call := func() (*Message, error) {
		stream, err := provider.Chat(ctx, work)
		if err != nil {
			if !native || !schemaRejected(err) {
				return nil, err
			}
			// The endpoint does not understand the native constraint.
			// Keep the promise through the prompt instead of failing the
			// caller; local validation and repair still apply.
			native = false
			work.ResponseSchema = nil
			stream, err = provider.Chat(ctx, work)
			if err != nil {
				return nil, err
			}
		}
		msg, used, err := Collect(stream, nil)
		usage.Add(used)
		return msg, err
	}

	answer := func() error {
		msg, err := call()
		if err != nil {
			return err
		}
		if msg == nil {
			return &answerError{reason: "provider returned no message"}
		}
		raw, err := structuredPayload(msg)
		if err != nil {
			return err
		}
		if err := decodeStructured(schema.Schema, raw, out); err != nil {
			return &answerError{raw: raw, reason: err.Error()}
		}
		return nil
	}

	err := answer()
	if err == nil {
		return usage, nil
	}
	var first *answerError
	if !errors.As(err, &first) || ctx.Err() != nil {
		return usage, err
	}
	// One repair: show the model its own answer and the concrete
	// problem. The schema instruction is already the last message from
	// the first attempt.
	if first.raw != "" {
		work.Messages = append(work.Messages, Message{Role: RoleAssistant, Content: first.raw})
	}
	work.Messages = append(work.Messages, Message{
		Role:    RoleUser,
		Content: repairInstruction(first.reason),
	})
	if repairErr := answer(); repairErr != nil {
		return usage, fmt.Errorf("%w: no valid JSON after one repair (first attempt: %v; repair: %v)",
			ErrStructuredOutput, first.reason, repairErr)
	}
	return usage, nil
}

// answerError marks a model answer that arrived but did not satisfy the
// schema. It is the only error kind the repair retry acts on.
type answerError struct {
	raw    string
	reason string
}

func (e *answerError) Error() string { return e.reason }

// structuredPayload returns the JSON text of an answer. Anthropic's
// forced tool call carries it as tool arguments; every other provider
// returns it as text, possibly wrapped in prose or a code fence.
func structuredPayload(msg *Message) (string, error) {
	if len(msg.ToolCalls) == 1 && len(msg.ToolCalls[0].Arguments) > 0 {
		return string(msg.ToolCalls[0].Arguments), nil
	}
	raw, ok := extractJSONValue(msg.Content)
	if !ok {
		return "", &answerError{raw: msg.Content, reason: "the answer contains no JSON value"}
	}
	return raw, nil
}

// extractJSONValue returns the first complete JSON value in text. A
// model that wraps the value in a sentence or a code fence still gets
// through: scanning for the first brace or bracket that starts a
// complete value tolerates both without guessing at the fence syntax.
func extractJSONValue(text string) (string, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", false
	}
	if json.Valid([]byte(text)) {
		return text, true
	}
	for i := 0; i < len(text); i++ {
		if text[i] != '{' && text[i] != '[' {
			continue
		}
		decoder := json.NewDecoder(strings.NewReader(text[i:]))
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err == nil {
			return string(raw), true
		}
	}
	return "", false
}

// decodeStructured validates the JSON against the schema before it is
// decoded into the caller's type, so a wrong field name or type is
// reported as a schema error the model can act on rather than as an
// opaque Go unmarshal failure.
func decodeStructured(schema map[string]any, raw string, out any) error {
	value, err := jsonschema.Decode(json.RawMessage(raw))
	if err != nil {
		return err
	}
	if err := jsonschema.Validate(schema, value, "$"); err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(raw), out); err != nil {
		return fmt.Errorf("decode: %w", err)
	}
	return nil
}

func schemaInstruction(name string, schema map[string]any) string {
	data, err := json.MarshalIndent(schema, "", "  ")
	if err != nil {
		data = []byte(fmt.Sprintf("%v", schema))
	}
	return fmt.Sprintf("Respond with a single JSON value named %q that conforms to this JSON Schema:\n```json\n%s\n```\nOutput JSON only: no prose and no code fences.", name, data)
}

func repairInstruction(reason string) string {
	return fmt.Sprintf("Your previous answer was rejected: %s\nReturn the corrected JSON value only, conforming to the schema above.", reason)
}

// stringSlice reads a schema's required list, accepting both the
// []string a Go-built schema holds and the []any decoded JSON holds.
func stringSlice(raw any) []string {
	switch typed := raw.(type) {
	case []string:
		out := make([]string, len(typed))
		copy(out, typed)
		return out
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if name, ok := item.(string); ok {
				out = append(out, name)
			}
		}
		return out
	default:
		return nil
	}
}
