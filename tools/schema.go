package tools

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

// maxArgumentErrors bounds how many problems one call reports. A model
// can fix a handful of mistakes at once; dumping every error in a large
// array would only spend context.
const maxArgumentErrors = 5

// maxSchemaDepth stops a self-referential or absurdly nested schema from
// recursing forever. Tool schemas come from extensions and MCP servers,
// so the validator cannot assume they are finite.
const maxSchemaDepth = 64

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
	value, err := decodeArgumentValue(args)
	if err != nil {
		return err
	}
	v := &schemaValidator{}
	v.validate("arguments", schema, value)
	if len(v.errors) == 0 {
		return nil
	}
	return fmt.Errorf("%s", strings.Join(v.errors, "; "))
}

func decodeArgumentValue(args json.RawMessage) (any, error) {
	// Providers omit the arguments of a call that takes none, so an
	// empty payload is an empty object rather than a malformed call.
	// A schema that requires a field still rejects it.
	if len(bytes.TrimSpace(args)) == 0 {
		return map[string]any{}, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(args))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, fmt.Errorf("arguments: invalid JSON: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("arguments: invalid JSON: trailing data")
	}
	return value, nil
}

type schemaValidator struct {
	errors []string
	depth  int
}

func (v *schemaValidator) add(path, format string, args ...any) {
	if len(v.errors) >= maxArgumentErrors {
		return
	}
	v.errors = append(v.errors, path+": "+fmt.Sprintf(format, args...))
}

func (v *schemaValidator) validate(path string, schema map[string]any, value any) {
	if schema == nil {
		return
	}
	v.depth++
	defer func() { v.depth-- }()
	if v.depth > maxSchemaDepth {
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

func (v *schemaValidator) validateNumber(path string, schema map[string]any, value any) {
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

func (v *schemaValidator) validateString(path string, schema map[string]any, value string) {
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

func (v *schemaValidator) validateArray(path string, schema map[string]any, value []any) {
	items, ok := schema["items"].(map[string]any)
	if !ok {
		return
	}
	for i, item := range value {
		v.validate(fmt.Sprintf("%s[%d]", path, i), items, item)
	}
}

func (v *schemaValidator) validateObject(path string, schema map[string]any, value map[string]any) {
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
