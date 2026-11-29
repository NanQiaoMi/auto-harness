// Package jsonschema validates JSON values against the JSON Schema
// subset the harness uses for tool arguments and structured model
// output.
//
// The subset is deliberately small — type, required, enum, minimum,
// maximum, pattern, items and additionalProperties. Keywords outside it
// are ignored rather than guessed at: a schema using oneOf or $ref still
// validates the parts the kernel understands, and the caller remains
// responsible for the rest.
package jsonschema

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// MaxErrors bounds how many problems one validation reports. A model
// can fix a handful of mistakes at once; dumping every error in a large
// array would only spend context.
const MaxErrors = 5

// maxDepth stops a self-referential or absurdly nested schema from
// recursing forever. Schemas come from extensions, MCP servers and
// model output, so the validator cannot assume they are finite.
const maxDepth = 64

// Decode parses raw JSON into a generic value. Numbers stay json.Number
// so integer checks do not lose precision, and trailing data is an
// error: a model that appends a second value did not answer the
// question once.
func Decode(raw json.RawMessage) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("invalid JSON: trailing data")
	}
	return value, nil
}

// Validate checks value against schema and reports problems with paths
// under root (for example "arguments.path" or "$.items[0].content").
// A nil schema means no contract and is not checked.
func Validate(schema map[string]any, value any, root string) error {
	if schema == nil {
		return nil
	}
	if root == "" {
		root = "value"
	}
	v := &validator{}
	v.validate(root, schema, value)
	if len(v.errors) == 0 {
		return nil
	}
	return fmt.Errorf("%s", strings.Join(v.errors, "; "))
}

type validator struct {
	errors []string
	depth  int
}

func (v *validator) add(path, format string, args ...any) {
	if len(v.errors) >= MaxErrors {
		return
	}
	v.errors = append(v.errors, path+": "+fmt.Sprintf(format, args...))
}

func (v *validator) validate(path string, schema map[string]any, value any) {
	if schema == nil {
		return
	}
	v.depth++
	defer func() { v.depth-- }()
	if v.depth > maxDepth {
		v.add(path, "schema is nested too deeply")
		return
	}

	if types := schemaTypeNames(schema["type"]); len(types) > 0 && !matchesAnyType(value, types) {
		v.add(path, "expected %s, got %s", strings.Join(types, " or "), describeJSONValue(value))
		return
	}

	if enum, ok := schemaEnum(schema["enum"]); ok {
		matched := false
		for _, candidate := range enum {
			if jsonValuesEqual(value, candidate) {
				matched = true
				break
			}
		}
		if !matched {
			v.add(path, "value %s is not one of %s", describeJSONValue(value), enumList(enum))
			return
		}
	}

	switch typed := value.(type) {
	case json.Number:
		v.validateNumber(path, schema, typed)
	case float64:
		v.validateNumber(path, schema, typed)
	case float32:
		v.validateNumber(path, schema, typed)
	case int:
		v.validateNumber(path, schema, typed)
	case int8:
		v.validateNumber(path, schema, typed)
	case int16:
		v.validateNumber(path, schema, typed)
	case int32:
		v.validateNumber(path, schema, typed)
	case int64:
		v.validateNumber(path, schema, typed)
	case uint:
		v.validateNumber(path, schema, typed)
	case uint8:
		v.validateNumber(path, schema, typed)
	case uint16:
		v.validateNumber(path, schema, typed)
	case uint32:
		v.validateNumber(path, schema, typed)
	case uint64:
		v.validateNumber(path, schema, typed)
	case string:
		v.validateString(path, schema, typed)
	case []any:
		v.validateArray(path, schema, typed)
	case map[string]any:
		v.validateObject(path, schema, typed)
	}
}

func (v *validator) validateNumber(path string, schema map[string]any, value any) {
	number, ok := numericValue(value)
	if !ok {
		return
	}
	if minimum, ok := numericValue(schema["minimum"]); ok && number < minimum {
		v.add(path, "must be >= %v, got %v", minimum, number)
	}
	if maximum, ok := numericValue(schema["maximum"]); ok && number > maximum {
		v.add(path, "must be <= %v, got %v", maximum, number)
	}
}

func (v *validator) validateString(path string, schema map[string]any, value string) {
	pattern, ok := schema["pattern"].(string)
	if !ok || pattern == "" {
		return
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		v.add(path, "schema pattern is invalid: %v", err)
		return
	}
	if !re.MatchString(value) {
		v.add(path, "value %q does not match pattern %q", value, pattern)
	}
}

func (v *validator) validateArray(path string, schema map[string]any, value []any) {
	items, ok := schema["items"].(map[string]any)
	if !ok {
		return
	}
	for i, item := range value {
		v.validate(fmt.Sprintf("%s[%d]", path, i), items, item)
	}
}

func (v *validator) validateObject(path string, schema map[string]any, value map[string]any) {
	required := stringList(schema["required"])
	for _, name := range required {
		if _, ok := value[name]; !ok {
			v.add(path+"."+name, "required")
		}
	}

	properties, _ := schema["properties"].(map[string]any)
	for _, name := range sortedKeys(properties) {
		child, ok := properties[name].(map[string]any)
		if !ok {
			continue
		}
		if item, exists := value[name]; exists {
			v.validate(path+"."+name, child, item)
		}
	}

	additional, declared := schema["additionalProperties"]
	if !declared {
		return
	}
	// patternProperties is outside the subset. If a schema uses it, its
	// author depends on a rule this validator cannot evaluate, and
	// rejecting an unmatched key could reject a valid call.
	if _, hasPatterns := schema["patternProperties"]; hasPatterns {
		return
	}
	switch spec := additional.(type) {
	case bool:
		if spec {
			return
		}
		for _, name := range sortedKeys(value) {
			if _, known := properties[name]; !known {
				v.add(path+"."+name, "unexpected property")
			}
		}
	case map[string]any:
		for _, name := range sortedKeys(value) {
			if _, known := properties[name]; known {
				continue
			}
			v.validate(path+"."+name, spec, value[name])
		}
	}
}

func schemaTypeNames(raw any) []string {
	var names []string
	switch typed := raw.(type) {
	case string:
		names = []string{typed}
	case []string:
		names = append(names, typed...)
	case []any:
		for _, item := range typed {
			if name, ok := item.(string); ok {
				names = append(names, name)
			}
		}
	default:
		return nil
	}
	// Allocate rather than filtering in place: a schema built by a Go
	// tool may hold a []string here, and rewriting it would corrupt the
	// schema for the next call.
	known := make([]string, 0, len(names))
	for _, name := range names {
		if knownTypeName(name) {
			known = append(known, name)
		}
	}
	return known
}

func knownTypeName(name string) bool {
	switch name {
	case "object", "array", "string", "number", "integer", "boolean", "null":
		return true
	default:
		return false
	}
}

func matchesAnyType(value any, types []string) bool {
	for _, name := range types {
		if matchesType(value, name) {
			return true
		}
	}
	return false
}

func matchesType(value any, name string) bool {
	switch name {
	case "object":
		_, ok := value.(map[string]any)
		return ok
	case "array":
		_, ok := value.([]any)
		return ok
	case "string":
		_, ok := value.(string)
		return ok
	case "number":
		_, ok := numericValue(value)
		return ok
	case "integer":
		number, ok := numericValue(value)
		return ok && number == math.Trunc(number)
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "null":
		return value == nil
	default:
		return true
	}
}

func numericValue(value any) (float64, bool) {
	switch typed := value.(type) {
	case json.Number:
		number, err := strconv.ParseFloat(string(typed), 64)
		if err != nil || math.IsInf(number, 0) || math.IsNaN(number) {
			return 0, false
		}
		return number, true
	case float64:
		if math.IsInf(typed, 0) || math.IsNaN(typed) {
			return 0, false
		}
		return typed, true
	case float32:
		return float64(typed), true
	case int:
		return float64(typed), true
	case int8:
		return float64(typed), true
	case int16:
		return float64(typed), true
	case int32:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case uint:
		return float64(typed), true
	case uint8:
		return float64(typed), true
	case uint16:
		return float64(typed), true
	case uint32:
		return float64(typed), true
	case uint64:
		return float64(typed), true
	default:
		return 0, false
	}
}

func describeJSONValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return "null"
	case string:
		return fmt.Sprintf("string %q", clipDescription(typed))
	case bool:
		return fmt.Sprintf("boolean %t", typed)
	case json.Number:
		return "number " + string(typed)
	case float64, float32, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return fmt.Sprintf("number %v", typed)
	case map[string]any:
		return "object"
	case []any:
		return "array"
	default:
		return fmt.Sprintf("%T", value)
	}
}

func clipDescription(value string) string {
	const limit = 40
	if len(value) <= limit {
		return value
	}
	cut := limit
	for cut > 0 && !isUTF8Start(value[cut]) {
		cut--
	}
	return value[:cut] + "..."
}

func isUTF8Start(b byte) bool { return b&0xc0 != 0x80 }

func schemaEnum(raw any) ([]any, bool) {
	switch typed := raw.(type) {
	case []any:
		return typed, true
	case []string:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = item
		}
		return out, true
	default:
		return nil, false
	}
}

func enumList(values []any) string {
	parts := make([]string, 0, len(values))
	for _, value := range values {
		parts = append(parts, describeJSONValue(value))
	}
	return strings.Join(parts, ", ")
}

func stringList(raw any) []string {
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

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func jsonValuesEqual(a, b any) bool {
	return canonicalJSONValue(a) == canonicalJSONValue(b)
}

func canonicalJSONValue(value any) string {
	data, err := json.Marshal(normalizeJSONNumbers(value))
	if err != nil {
		return fmt.Sprintf("%#v", value)
	}
	return string(data)
}

func normalizeJSONNumbers(value any) any {
	switch typed := value.(type) {
	case json.Number:
		if number, err := strconv.ParseFloat(string(typed), 64); err == nil && !math.IsInf(number, 0) && !math.IsNaN(number) {
			return number
		}
		return string(typed)
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = normalizeJSONNumbers(item)
		}
		return out
	case []string:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = item
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			out[key] = normalizeJSONNumbers(item)
		}
		return out
	default:
		return value
	}
}
