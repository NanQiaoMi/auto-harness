package jsonschema

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestValidateUsesTheGivenRoot(t *testing.T) {
	schema := map[string]any{
		"type":       "object",
		"properties": map[string]any{"pass": map[string]any{"type": "boolean"}},
		"required":   []string{"pass"},
	}
	value, err := Decode(json.RawMessage(`{"pass":"yes"}`))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	err = Validate(schema, value, "$")
	if err == nil || !strings.Contains(err.Error(), `$.pass: expected boolean, got string "yes"`) {
		t.Fatalf("error = %v", err)
	}
}

func TestDecodeRejectsTrailingData(t *testing.T) {
	if _, err := Decode(json.RawMessage(`{"a":1} {"b":2}`)); err == nil ||
		!strings.Contains(err.Error(), "trailing data") {
		t.Fatalf("error = %v", err)
	}
}

func TestValidateNilSchemaIsNotChecked(t *testing.T) {
	if err := Validate(nil, map[string]any{"anything": true}, "$"); err != nil {
		t.Fatalf("nil schema should skip validation: %v", err)
	}
}

func TestValidateReportsAtMostMaxErrors(t *testing.T) {
	schema := map[string]any{
		"type":     "object",
		"required": []string{"a", "b", "c", "d", "e", "f"},
	}
	err := Validate(schema, map[string]any{}, "$")
	if err == nil {
		t.Fatal("want an error")
	}
	if got := strings.Count(err.Error(), ": required"); got != MaxErrors {
		t.Fatalf("reported %d errors, want %d", got, MaxErrors)
	}
}
