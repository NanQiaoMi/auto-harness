package tools

import (
	"encoding/json"
	"strings"
	"testing"
)

func objectSchema(properties map[string]any, required ...string) map[string]any {
	schema := map[string]any{
		"type":       "object",
		"properties": properties,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func TestValidateArgumentsAcceptsValidCall(t *testing.T) {
	schema := objectSchema(map[string]any{
		"path":  map[string]any{"type": "string"},
		"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 10},
		"mode":  map[string]any{"type": "string", "enum": []string{"fast", "safe"}},
		"tags":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"options": map[string]any{
			"type":                 "object",
			"properties":           map[string]any{"force": map[string]any{"type": "boolean"}},
			"additionalProperties": false,
		},
	}, "path")

	args := json.RawMessage(`{"path":"a.txt","limit":3,"mode":"fast","tags":["x"],"options":{"force":true}}`)
	if err := ValidateArguments(schema, args); err != nil {
		t.Fatalf("ValidateArguments: %v", err)
	}
}

func TestValidateArgumentsMissingOrMalformed(t *testing.T) {
	schema := objectSchema(map[string]any{"path": map[string]any{"type": "string"}}, "path")
	for _, tc := range []struct {
		name string
		args string
		want string
	}{
		{"missing", ``, "arguments.path: required"},
		{"invalid", `{"path":`, "invalid JSON"},
		{"trailing", `{"path":"x"} {}`, "trailing data"},
		{"not object", `[]`, "expected object"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateArguments(schema, json.RawMessage(tc.args))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestValidateArgumentsRequiredAndTypePaths(t *testing.T) {
	schema := objectSchema(map[string]any{
		"path":  map[string]any{"type": "string"},
		"limit": map[string]any{"type": "integer"},
	}, "path")

	err := ValidateArguments(schema, json.RawMessage(`{"limit":"many"}`))
	if err == nil {
		t.Fatal("want an error")
	}
	message := err.Error()
	for _, want := range []string{
		"arguments.path: required",
		`arguments.limit: expected integer, got string "many"`,
	} {
		if !strings.Contains(message, want) {
			t.Errorf("error %q does not contain %q", message, want)
		}
	}
}

func TestValidateArgumentsEnumBoundsAndPattern(t *testing.T) {
	schema := objectSchema(map[string]any{
		"mode":  map[string]any{"type": "string", "enum": []string{"fast", "safe"}},
		"count": map[string]any{"type": "integer", "minimum": 1, "maximum": 3},
		"name":  map[string]any{"type": "string", "pattern": "^[a-z]+$"},
	})
	for _, tc := range []struct {
		name string
		args string
		want string
	}{
		{"enum", `{"mode":"slow"}`, `arguments.mode: value string "slow" is not one of`},
		{"minimum", `{"count":0}`, "arguments.count: must be >= 1, got 0"},
		{"maximum", `{"count":4}`, "arguments.count: must be <= 3, got 4"},
		{"pattern", `{"name":"ABC"}`, `arguments.name: value "ABC" does not match pattern`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateArguments(schema, json.RawMessage(tc.args))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestValidateArgumentsIntegerAcceptsWholeNumbers(t *testing.T) {
	schema := objectSchema(map[string]any{"n": map[string]any{"type": "integer"}})
	for _, args := range []string{`{"n":1}`, `{"n":1.0}`, `{"n":1e3}`, `{"n":-2.0}`} {
		if err := ValidateArguments(schema, json.RawMessage(args)); err != nil {
			t.Errorf("%s: %v", args, err)
		}
	}
	err := ValidateArguments(schema, json.RawMessage(`{"n":1.5}`))
	if err == nil || !strings.Contains(err.Error(), "expected integer") {
		t.Fatalf("error = %v, want an integer type error", err)
	}
}

func TestValidateArgumentsNestedItems(t *testing.T) {
	schema := objectSchema(map[string]any{
		"items": map[string]any{
			"type": "array",
			"items": objectSchema(map[string]any{
				"content": map[string]any{"type": "string"},
			}, "content"),
		},
	})
	err := ValidateArguments(schema, json.RawMessage(`{"items":[{"content":"ok"},{}]}`))
	if err == nil || !strings.Contains(err.Error(), "arguments.items[1].content: required") {
		t.Fatalf("error = %v", err)
	}
}

func TestValidateArgumentsAdditionalProperties(t *testing.T) {
	properties := map[string]any{"path": map[string]any{"type": "string"}}

	open := objectSchema(properties)
	if err := ValidateArguments(open, json.RawMessage(`{"path":"x","extra":1}`)); err != nil {
		t.Fatalf("an undeclared additionalProperties should allow extra fields: %v", err)
	}

	closed := objectSchema(properties)
	closed["additionalProperties"] = false
	err := ValidateArguments(closed, json.RawMessage(`{"path":"x","extra":1}`))
	if err == nil || !strings.Contains(err.Error(), `arguments.extra: unexpected property`) {
		t.Fatalf("error = %v", err)
	}

	typed := objectSchema(properties)
	typed["additionalProperties"] = map[string]any{"type": "string"}
	err = ValidateArguments(typed, json.RawMessage(`{"path":"x","extra":1}`))
	if err == nil || !strings.Contains(err.Error(), "arguments.extra: expected string") {
		t.Fatalf("error = %v", err)
	}
}

func TestValidateArgumentsPatternPropertiesIsNotGuessed(t *testing.T) {
	schema := objectSchema(map[string]any{"path": map[string]any{"type": "string"}})
	schema["additionalProperties"] = false
	schema["patternProperties"] = map[string]any{"^x-": map[string]any{"type": "string"}}
	if err := ValidateArguments(schema, json.RawMessage(`{"path":"x","x-trace":"1"}`)); err != nil {
		t.Fatalf("a schema using patternProperties should not be rejected: %v", err)
	}
}

func TestValidateArgumentsIgnoresUnsupportedKeywords(t *testing.T) {
	schema := map[string]any{
		"oneOf": []any{
			map[string]any{"type": "string"},
			map[string]any{"type": "integer"},
		},
		"type": "custom-unknown-type",
	}
	if err := ValidateArguments(schema, json.RawMessage(`{"anything":true}`)); err != nil {
		t.Fatalf("unsupported keywords should be ignored: %v", err)
	}
}

func TestValidateArgumentsNilSchemaSkips(t *testing.T) {
	if err := ValidateArguments(nil, json.RawMessage(`not even json`)); err != nil {
		t.Fatalf("nil schema should skip validation: %v", err)
	}
}

func TestValidateArgumentsBrokenPatternIsReported(t *testing.T) {
	schema := objectSchema(map[string]any{
		"name": map[string]any{"type": "string", "pattern": "["},
	})
	err := ValidateArguments(schema, json.RawMessage(`{"name":"x"}`))
	if err == nil || !strings.Contains(err.Error(), "schema pattern is invalid") {
		t.Fatalf("error = %v", err)
	}
}

func TestValidateArgumentsCapsReportedErrors(t *testing.T) {
	schema := objectSchema(nil, "a", "b", "c", "d", "e", "f")
	err := ValidateArguments(schema, json.RawMessage(`{}`))
	if err == nil {
		t.Fatal("want an error")
	}
	if got := strings.Count(err.Error(), ": required"); got != maxArgumentErrors {
		t.Errorf("reported %d errors, want %d", got, maxArgumentErrors)
	}
}

func TestValidateArgumentsEnumNumberNormalization(t *testing.T) {
	schema := objectSchema(map[string]any{
		"n": map[string]any{"type": "integer", "enum": []any{1, 2}},
	})
	if err := ValidateArguments(schema, json.RawMessage(`{"n":1.0}`)); err != nil {
		t.Fatalf("1.0 should match enum 1: %v", err)
	}
	err := ValidateArguments(schema, json.RawMessage(`{"n":3}`))
	if err == nil || !strings.Contains(err.Error(), "is not one of") {
		t.Fatalf("error = %v", err)
	}
}
