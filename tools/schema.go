package tools

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/NanQiaoMi/auto-harness/jsonschema"
)

// maxArgumentErrors is re-exported for the package tests; the limit
// itself lives in jsonschema.MaxErrors so both tool arguments and
// structured output report the same way.
const maxArgumentErrors = jsonschema.MaxErrors

// ValidateArguments checks raw tool arguments against the JSON Schema
// subset harness tools use: type, required, enum, minimum, maximum,
// pattern, items and additionalProperties.
//
// A nil schema means the tool declared no contract and is not checked.
// Keywords outside the subset are ignored rather than guessed at: a
// schema with oneOf or $ref still registers, and the tool's own checks
// remain responsible for the parts the kernel cannot see.
//
// The returned error describes fields as arguments.<name>, so the
// caller can prefix the tool name and hand it back to the model.
func ValidateArguments(schema map[string]any, args json.RawMessage) error {
	if schema == nil {
		return nil
	}
	// Providers omit the arguments of a call that takes none, so an
	// empty payload is an empty object rather than a malformed call.
	// A schema that requires a field still rejects it.
	if len(bytes.TrimSpace(args)) == 0 {
		return jsonschema.Validate(schema, map[string]any{}, "arguments")
	}
	value, err := jsonschema.Decode(args)
	if err != nil {
		return fmt.Errorf("arguments: %w", err)
	}
	return jsonschema.Validate(schema, value, "arguments")
}
