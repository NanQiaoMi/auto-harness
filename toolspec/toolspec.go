// Package toolspec turns a declarative manifest into a harness tool.
//
// Adding a tool normally means writing a process extension and speaking the
// extension protocol. Most tools do not need that: they wrap one program,
// declare a JSON Schema for their arguments and hand the values to that
// program's argv. toolspec is the format for those tools, so the marginal
// cost of a capability is a JSON file instead of a program.
//
// Safety rules that the format enforces rather than documents:
//
//   - The command is an argv array. Nothing here goes through a shell, so a
//     model-supplied string can never become a second command.
//   - Every placeholder must be declared in `parameters`, so a manifest
//     cannot smuggle an undocumented input.
//   - The manifest is parsed strictly: an unknown field is an error, not a
//     silent no-op, because a typo in `read_only` or `timeout_ms` is exactly
//     the kind of mistake that should stop a load.
//   - Arguments are validated against the declared schema before the
//     program starts, so a bad call returns a model-readable error instead
//     of half-running a command.
package toolspec

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/NanQiaoMi/auto-harness/executor"
	"github.com/NanQiaoMi/auto-harness/jsonschema"
	"github.com/NanQiaoMi/auto-harness/tools"
)

// SchemaVersion is the manifest schema this package accepts.
const SchemaVersion = 1

// ManifestFile is the name a tool directory uses for its manifest.
const ManifestFile = "tool.json"

// Parse modes for the program's output.
const (
	// ParseText returns the trimmed output as it is.
	ParseText = "text"
	// ParseLines numbers the lines, which makes a file-like output
	// referenceable ("line 42") without a second tool call.
	ParseLines = "lines"
	// ParseJSON pretty-prints a JSON document and sets the structured
	// result, so a consumer can read the fields without parsing text.
	ParseJSON = "json"
)

// Limits for manifest values.
const (
	MinTimeoutMS       = 100
	MaxTimeoutMS       = 600000
	DefaultTimeoutMS   = 60000
	MaxDescriptionRune = 500
	MaxResultByteLimit = 4 * 1024 * 1024
)

// namePattern is the tool-name rule the harness uses everywhere: a model
// calls it as a function name, and providers reject punctuation.
var namePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,47}$`)

// placeholderPattern finds `{name}` substitutions in argv entries.
var placeholderPattern = regexp.MustCompile(`\{([a-z][a-z0-9_]*)\}`)

// Sentinels hide escaped braces from the placeholder pattern. They must not
// contain braces, or a literal `{{name}}` would still be read as a
// placeholder.
const (
	sentinelOpen  = "\x00OPEN\x00"
	sentinelClose = "\x00CLOSE\x00"
)

// escapeBraces hides literal `{{` and `}}`.
func escapeBraces(template string) string {
	escaped := strings.ReplaceAll(template, "{{", sentinelOpen)
	return strings.ReplaceAll(escaped, "}}", sentinelClose)
}

// placeholders lists the substitutions one template asks for.
func placeholders(template string) []string {
	matches := placeholderPattern.FindAllStringSubmatch(escapeBraces(template), -1)
	names := make([]string, 0, len(matches))
	for _, match := range matches {
		names = append(names, match[1])
	}
	return names
}

// Spec is one declarative tool.
type Spec struct {
	SchemaVersion  int            `json:"schema_version"`
	Name           string         `json:"name"`
	Description    string         `json:"description"`
	ReadOnly       bool           `json:"read_only,omitempty"`
	Exclusive      bool           `json:"exclusive,omitempty"`
	Retryable      bool           `json:"retryable,omitempty"`
	TimeoutMS      int            `json:"timeout_ms,omitempty"`
	MaxResultBytes int            `json:"max_result_bytes,omitempty"`
	Parameters     map[string]any `json:"parameters,omitempty"`
	// Command is the argv template. Placeholders are substituted from the
	// validated arguments; no shell is involved.
	Command []string `json:"command"`
	// Env adds environment variables. It cannot remove or override the
	// harness's own PATH.
	Env   map[string]string `json:"env,omitempty"`
	Parse ParseSpec         `json:"parse,omitempty"`
	// Cases are self-tests: sample arguments with expectations. They run
	// without a model, which is what makes "the tool works" checkable.
	Cases []Case `json:"cases,omitempty"`
	// Source records where the manifest came from. It is filled by Load
	// and never read from the file.
	Source string `json:"-"`
}

// ParseSpec describes how to turn the program's output into a tool result.
type ParseSpec struct {
	Mode string `json:"mode,omitempty"`
	// MaxBytes truncates the parsed output. Zero uses the tool default.
	MaxBytes int `json:"max_bytes,omitempty"`
}

// Case is one self-test.
type Case struct {
	Name string         `json:"name,omitempty"`
	Args map[string]any `json:"args,omitempty"`
	// ExpectExit is the expected exit code; nil means zero.
	ExpectExit *int `json:"expect_exit,omitempty"`
	// ExpectContains and ExpectNotContains are substring assertions on
	// the tool's textual result.
	ExpectContains    string `json:"expect_contains,omitempty"`
	ExpectNotContains string `json:"expect_not_contains,omitempty"`
}

// CaseResult is the outcome of one self-test.
type CaseResult struct {
	Name    string
	Passed  bool
	Detail  string
	Exit    int
	Output  string
	Elapsed time.Duration
}

// Load reads one manifest. The path may be the manifest itself or a
// directory containing tool.json.
func Load(path string) (Spec, error) {
	info, err := os.Stat(path)
	if err != nil {
		return Spec{}, fmt.Errorf("toolspec: %w", err)
	}
	file := path
	if info.IsDir() {
		file = filepath.Join(path, ManifestFile)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return Spec{}, fmt.Errorf("toolspec: %w", err)
	}
	spec, err := Parse(data)
	if err != nil {
		return Spec{}, fmt.Errorf("toolspec: %s: %w", file, err)
	}
	spec.Source = file
	return spec, nil
}

// Discover loads every manifest in a directory, sorted by name so two runs
// register the same order.
//
// Two layouts are accepted, because both are natural: a flat directory of
// `*.json` manifests, and one directory per tool holding `tool.json` (the
// shape `harness tool new` scaffolds, which leaves room for a README and
// fixtures).
func Discover(dir string) ([]Spec, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("toolspec: %w", err)
	}
	paths := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() {
			candidate := filepath.Join(dir, name, ManifestFile)
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				paths = append(paths, candidate)
			}
			continue
		}
		if strings.HasSuffix(name, ".json") {
			paths = append(paths, filepath.Join(dir, name))
		}
	}
	sort.Strings(paths)
	specs := make([]Spec, 0, len(paths))
	var problems []error
	for _, path := range paths {
		spec, err := Load(path)
		if err != nil {
			// One unreadable manifest must not hide the working ones: a
			// half-edited file in the user's tool directory would
			// otherwise disable every tool beside it.
			problems = append(problems, err)
			continue
		}
		specs = append(specs, spec)
	}
	return specs, errors.Join(problems...)
}

// Parse decodes and validates one manifest.
func Parse(data []byte) (Spec, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var spec Spec
	if err := decoder.Decode(&spec); err != nil {
		return Spec{}, fmt.Errorf("invalid manifest: %w", err)
	}
	if err := spec.Validate(); err != nil {
		return Spec{}, err
	}
	return spec, nil
}

// Validate checks the manifest without executing anything.
func (s Spec) Validate() error {
	if s.SchemaVersion != SchemaVersion {
		return fmt.Errorf("schema_version must be %d", SchemaVersion)
	}
	if !namePattern.MatchString(s.Name) {
		return fmt.Errorf("name %q must match %s", s.Name, namePattern)
	}
	description := strings.TrimSpace(s.Description)
	if description == "" {
		return fmt.Errorf("description is required: it is the only routing signal the model gets")
	}
	if len([]rune(description)) > MaxDescriptionRune {
		return fmt.Errorf("description is longer than %d characters", MaxDescriptionRune)
	}
	if len(s.Command) == 0 {
		return fmt.Errorf("command must have at least one element")
	}
	for index, item := range s.Command {
		if strings.TrimSpace(item) == "" {
			return fmt.Errorf("command[%d] is empty", index)
		}
	}
	if s.TimeoutMS != 0 && (s.TimeoutMS < MinTimeoutMS || s.TimeoutMS > MaxTimeoutMS) {
		return fmt.Errorf("timeout_ms must be between %d and %d", MinTimeoutMS, MaxTimeoutMS)
	}
	if s.MaxResultBytes < 0 || s.MaxResultBytes > MaxResultByteLimit {
		return fmt.Errorf("max_result_bytes must be between 0 and %d", MaxResultByteLimit)
	}
	switch s.Parse.Mode {
	case "", ParseText, ParseLines, ParseJSON:
	default:
		return fmt.Errorf("parse.mode %q must be text, lines or json", s.Parse.Mode)
	}
	if s.Parse.MaxBytes < 0 || s.Parse.MaxBytes > MaxResultByteLimit {
		return fmt.Errorf("parse.max_bytes must be between 0 and %d", MaxResultByteLimit)
	}
	if s.ReadOnly && s.Exclusive {
		return fmt.Errorf("a read-only tool need not be exclusive: exclusivity is for session state")
	}

	// Every placeholder must be declared. This is what keeps a manifest
	// from reading an input the model was never shown.
	declared := s.parameterNames()
	seen := map[string]bool{}
	for _, item := range s.Command {
		for _, name := range placeholders(item) {
			seen[name] = true
		}
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if !declared[name] {
			return fmt.Errorf("placeholder {%s} is not declared in parameters.properties", name)
		}
	}
	// A declared parameter that is required must appear somewhere, or the
	// schema promises an input the program never receives.
	required, _ := s.Parameters["required"].([]any)
	for _, raw := range required {
		name, ok := raw.(string)
		if !ok {
			continue
		}
		if !seen[name] {
			return fmt.Errorf("parameter %q is required but never used in the command", name)
		}
	}
	return nil
}

// parameterNames lists the declared property names.
func (s Spec) parameterNames() map[string]bool {
	names := map[string]bool{}
	properties, ok := s.Parameters["properties"].(map[string]any)
	if !ok {
		return names
	}
	for name := range properties {
		names[name] = true
	}
	return names
}

// ParametersObject is the schema handed to the model. A manifest without a
// schema still gets a valid empty object schema.
func (s Spec) ParametersObject() map[string]any {
	if len(s.Parameters) == 0 {
		return map[string]any{"type": "object", "properties": map[string]any{}}
	}
	schema := make(map[string]any, len(s.Parameters)+1)
	for key, value := range s.Parameters {
		schema[key] = value
	}
	if _, ok := schema["type"]; !ok {
		schema["type"] = "object"
	}
	return schema
}

// Timeout is the per-call budget.
func (s Spec) Timeout() time.Duration {
	ms := s.TimeoutMS
	if ms <= 0 {
		ms = DefaultTimeoutMS
	}
	return time.Duration(ms) * time.Millisecond
}

// ResultByteLimit is the cap on the textual result.
func (s Spec) ResultByteLimit() int {
	if s.MaxResultBytes > 0 {
		return s.MaxResultBytes
	}
	if s.Parse.MaxBytes > 0 {
		return s.Parse.MaxBytes
	}
	return tools.DefaultMaxResultBytes
}

// Argv expands the command template with validated arguments.
//
// `{{` and `}}` are literal braces. A value of any JSON type is substituted
// in its compact JSON form, so a manifest can pass a number where a program
// needs a number and a JSON document where it needs structured input.
func (s Spec) Argv(values map[string]any) ([]string, error) {
	return s.expandAll(s.Command, values)
}

// expandAll substitutes placeholders in every entry.
func (s Spec) expandAll(templates []string, values map[string]any) ([]string, error) {
	out := make([]string, len(templates))
	for index, template := range templates {
		expanded, err := s.expand(template, values)
		if err != nil {
			return nil, err
		}
		out[index] = expanded
	}
	return out, nil
}

// expand substitutes one template string.
func (s Spec) expand(template string, values map[string]any) (string, error) {
	// The sentinels must not contain braces, or the placeholder pattern
	// would match a literal `{{name}}` that the author escaped on purpose.
	escaped := escapeBraces(template)

	var missing []string
	expanded := placeholderPattern.ReplaceAllStringFunc(escaped, func(match string) string {
		name := match[1 : len(match)-1]
		value, ok := values[name]
		if !ok {
			missing = append(missing, name)
			return match
		}
		return formatValue(value)
	})
	if len(missing) > 0 {
		sort.Strings(missing)
		return "", fmt.Errorf("missing argument(s): %s", strings.Join(missing, ", "))
	}
	expanded = strings.ReplaceAll(expanded, sentinelOpen, "{")
	expanded = strings.ReplaceAll(expanded, sentinelClose, "}")
	return expanded, nil
}

// formatValue renders one argument for argv.
func formatValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case json.Number:
		return typed.String()
	case float64:
		return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%f", typed), "0"), ".")
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprint(value)
	}
	return string(encoded)
}

// Tool binds the manifest to an executor and returns a harness tool.
//
// The executor must support argv execution; a backend that only runs shells
// is rejected at bind time rather than at the first call.
func (s Spec) Tool(runner executor.ArgvRunner) (*tools.Tool, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	if runner == nil {
		return nil, fmt.Errorf("toolspec %s: executor does not support direct argv execution", s.Name)
	}
	spec := s
	return &tools.Tool{
		Name:           spec.Name,
		Label:          spec.Name,
		Description:    spec.Description,
		Parameters:     spec.ParametersObject(),
		ReadOnly:       spec.ReadOnly,
		Exclusive:      spec.Exclusive,
		Retryable:      spec.Retryable,
		Timeout:        spec.Timeout(),
		MaxResultBytes: spec.ResultByteLimit(),
		Execute: func(ctx context.Context, callID string, args json.RawMessage, onUpdate func(tools.Update)) (tools.Result, error) {
			return spec.Call(ctx, runner, args)
		},
	}, nil
}

// Call runs the tool once. It is exported so the self-test and the CLI can
// reuse the exact path a model call takes.
func (s Spec) Call(ctx context.Context, runner executor.ArgvRunner, args json.RawMessage) (tools.Result, error) {
	values, err := decodeArguments(s.ParametersObject(), args)
	if err != nil {
		// A bad call is the model's answer, not a transport failure: the
		// model can fix it, the runtime cannot.
		return tools.Result{IsError: true, Content: err.Error()}, nil
	}
	argv, err := s.Argv(values)
	if err != nil {
		return tools.Result{IsError: true, Content: err.Error()}, nil
	}
	if strings.TrimSpace(argv[0]) == "" {
		return tools.Result{IsError: true, Content: "command[0] resolved to an empty program name"}, nil
	}
	out, err := runner.RunArgv(ctx, argv, "")
	if err != nil {
		return tools.Result{}, err
	}
	content, structured := s.ParseOutput(out.Output)
	return tools.Result{
		Content:    content,
		IsError:    out.ExitCode != 0,
		ExitCode:   out.ExitCode,
		Structured: structured,
	}, nil
}

// ParseOutput applies the parse spec to raw output.
func (s Spec) ParseOutput(raw string) (string, json.RawMessage) {
	limit := s.ResultByteLimit()
	switch s.Parse.Mode {
	case ParseJSON:
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return "(no output)", nil
		}
		var value any
		if err := json.Unmarshal([]byte(trimmed), &value); err != nil {
			return tools.TruncateUTF8(trimmed, limit), nil
		}
		pretty, err := json.MarshalIndent(value, "", "  ")
		if err != nil {
			return tools.TruncateUTF8(trimmed, limit), nil
		}
		return tools.TruncateUTF8(string(pretty), limit), json.RawMessage(pretty)
	case ParseLines:
		trimmed := strings.TrimRight(raw, "\n")
		if strings.TrimSpace(trimmed) == "" {
			return "(no output)", nil
		}
		lines := strings.Split(trimmed, "\n")
		var b strings.Builder
		for index, line := range lines {
			fmt.Fprintf(&b, "%4d: %s\n", index+1, line)
		}
		return tools.TruncateUTF8(b.String(), limit), nil
	default:
		trimmed := strings.TrimRight(raw, " \t\r\n")
		if strings.TrimSpace(trimmed) == "" {
			return "(no output)", nil
		}
		return tools.TruncateUTF8(trimmed, limit), nil
	}
}

// decodeArguments validates a raw JSON object against the schema.
func decodeArguments(schema map[string]any, args json.RawMessage) (map[string]any, error) {
	if len(bytes.TrimSpace(args)) == 0 {
		args = json.RawMessage("{}")
	}
	decoder := json.NewDecoder(bytes.NewReader(args))
	decoder.UseNumber()
	var values map[string]any
	if err := decoder.Decode(&values); err != nil {
		return nil, fmt.Errorf("arguments must be a JSON object: %w", err)
	}
	if err := jsonschema.Validate(schema, values, "arguments"); err != nil {
		return nil, err
	}
	return values, nil
}

// RunCases executes the manifest's self-tests.
func (s Spec) RunCases(ctx context.Context, runner executor.ArgvRunner) []CaseResult {
	results := make([]CaseResult, 0, len(s.Cases))
	for index, testCase := range s.Cases {
		started := time.Now()
		name := testCase.Name
		if name == "" {
			name = fmt.Sprintf("case-%d", index+1)
		}
		args, err := json.Marshal(testCase.Args)
		if err != nil {
			results = append(results, CaseResult{Name: name, Detail: fmt.Sprintf("encode args: %v", err)})
			continue
		}
		result, callErr := s.Call(ctx, runner, args)
		elapsed := time.Since(started)
		if callErr != nil {
			results = append(results, CaseResult{Name: name, Detail: fmt.Sprintf("run: %v", callErr), Elapsed: elapsed})
			continue
		}
		wantExit := 0
		if testCase.ExpectExit != nil {
			wantExit = *testCase.ExpectExit
		}
		verdict := CaseResult{
			Name:    name,
			Exit:    result.ExitCode,
			Output:  result.Content,
			Elapsed: elapsed,
			Passed:  true,
		}
		switch {
		case result.ExitCode != wantExit:
			verdict.Passed = false
			verdict.Detail = fmt.Sprintf("exit %d, want %d", result.ExitCode, wantExit)
		case testCase.ExpectContains != "" && !strings.Contains(result.Content, testCase.ExpectContains):
			verdict.Passed = false
			verdict.Detail = fmt.Sprintf("output does not contain %q", testCase.ExpectContains)
		case testCase.ExpectNotContains != "" && strings.Contains(result.Content, testCase.ExpectNotContains):
			verdict.Passed = false
			verdict.Detail = fmt.Sprintf("output contains %q", testCase.ExpectNotContains)
		}
		results = append(results, verdict)
	}
	return results
}
