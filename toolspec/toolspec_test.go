package toolspec

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/executor"
)

// fakeRunner records argv and returns canned results.
type fakeRunner struct {
	calls  [][]string
	result executor.Result
	err    error
}

func (f *fakeRunner) RunArgv(ctx context.Context, argv []string, workdir string) (executor.Result, error) {
	f.calls = append(f.calls, argv)
	if f.err != nil {
		return executor.Result{}, f.err
	}
	return f.result, nil
}

const echoManifest = `{
  "schema_version": 1,
  "name": "tickets_search",
  "description": "Search the local ticket cache for a phrase.",
  "read_only": true,
  "timeout_ms": 5000,
  "parameters": {
    "type": "object",
    "properties": {
      "query": {"type": "string"},
      "limit": {"type": "integer"}
    },
    "required": ["query"]
  },
  "command": ["tickets", "search", "--query", "{query}", "--limit", "{limit}"],
  "parse": {"mode": "lines"}
}`

func TestParseValidManifest(t *testing.T) {
	spec, err := Parse([]byte(echoManifest))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if spec.Name != "tickets_search" || !spec.ReadOnly {
		t.Fatalf("spec = %+v", spec)
	}
	if spec.Timeout().Seconds() != 5 {
		t.Fatalf("timeout = %s", spec.Timeout())
	}
	schema := spec.ParametersObject()
	if schema["type"] != "object" {
		t.Fatalf("schema = %+v", schema)
	}
	if spec.ResultByteLimit() == 0 {
		t.Fatal("a default result limit should apply")
	}
}

func TestParseRejectsUnknownField(t *testing.T) {
	bad := strings.Replace(echoManifest, `"read_only": true,`, `"read_only": true, "readOnly": true,`, 1)
	if _, err := Parse([]byte(bad)); err == nil {
		t.Fatal("a typo in a field name must be an error")
	}
}

func TestValidateRules(t *testing.T) {
	base := func() Spec {
		spec, err := Parse([]byte(echoManifest))
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		return spec
	}
	cases := map[string]func(*Spec){
		"schema version":      func(s *Spec) { s.SchemaVersion = 2 },
		"name shape":          func(s *Spec) { s.Name = "Ticket Search" },
		"missing description": func(s *Spec) { s.Description = "  " },
		"empty command":       func(s *Spec) { s.Command = nil },
		"empty argv entry":    func(s *Spec) { s.Command = []string{"tickets", ""} },
		"timeout bounds":      func(s *Spec) { s.TimeoutMS = 10 },
		"parse mode":          func(s *Spec) { s.Parse.Mode = "yaml" },
		"result bytes":        func(s *Spec) { s.MaxResultBytes = -1 },
		"read-only exclusive": func(s *Spec) { s.Exclusive = true; s.ReadOnly = true },
		"undeclared placeholder": func(s *Spec) {
			s.Command = []string{"tickets", "{secret}"}
		},
		"required but unused": func(s *Spec) {
			s.Command = []string{"tickets", "list"}
		},
	}
	for name, mutate := range cases {
		spec := base()
		mutate(&spec)
		if err := spec.Validate(); err == nil {
			t.Fatalf("%s: expected an error", name)
		}
	}
}

func TestArgvSubstitution(t *testing.T) {
	spec, err := Parse([]byte(`{
	  "schema_version": 1,
	  "name": "render",
	  "description": "Render a document",
	  "parameters": {"type": "object", "properties": {
	    "text": {"type": "string"},
	    "count": {"type": "integer"},
	    "flag": {"type": "boolean"},
	    "payload": {"type": "object"}
	  }},
	  "command": ["render", "{text}", "{count}", "{flag}", "{payload}", "{{literal}}"]
	}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	argv, err := spec.Argv(map[string]any{
		"text":    "hello world",
		"count":   json.Number("3"),
		"flag":    true,
		"payload": map[string]any{"a": 1},
	})
	if err != nil {
		t.Fatalf("argv: %v", err)
	}
	want := []string{"render", "hello world", "3", "true", `{"a":1}`, "{literal}"}
	if strings.Join(argv, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("argv = %q, want %q", argv, want)
	}
	// A shell-looking value stays one argument.
	if argv[1] != "hello world" {
		t.Fatalf("the value was split: %q", argv[1])
	}
}

func TestArgvMissingArgument(t *testing.T) {
	spec, err := Parse([]byte(echoManifest))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	_, err = spec.Argv(map[string]any{"query": "x"})
	if err == nil || !strings.Contains(err.Error(), "limit") {
		t.Fatalf("err = %v", err)
	}
}

func TestToolCallRunsArgv(t *testing.T) {
	spec, err := Parse([]byte(echoManifest))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	runner := &fakeRunner{result: executor.Result{Output: "first\nsecond\n", ExitCode: 0}}
	tool, err := spec.Tool(runner)
	if err != nil {
		t.Fatalf("tool: %v", err)
	}
	if tool.Name != "tickets_search" || !tool.ReadOnly || tool.Timeout.Seconds() != 5 {
		t.Fatalf("tool = %+v", tool)
	}
	result, err := tool.Execute(context.Background(), "call-1", json.RawMessage(`{"query":"refund","limit":2}`), nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result.IsError {
		t.Fatalf("result = %+v", result)
	}
	if !strings.Contains(result.Content, "   1: first") || !strings.Contains(result.Content, "   2: second") {
		t.Fatalf("lines mode = %q", result.Content)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("calls = %v", runner.calls)
	}
	got := strings.Join(runner.calls[0], " ")
	if got != "tickets search --query refund --limit 2" {
		t.Fatalf("argv = %q", got)
	}
}

func TestToolCallBadArgumentsDoNotRun(t *testing.T) {
	spec, err := Parse([]byte(echoManifest))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	runner := &fakeRunner{}
	result, err := spec.Call(context.Background(), runner, json.RawMessage(`{"limit":2}`))
	if err != nil {
		t.Fatalf("a schema violation is the model's problem, not a transport error: %v", err)
	}
	if !result.IsError || !strings.Contains(result.Content, "query") {
		t.Fatalf("result = %+v", result)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("the program ran anyway: %v", runner.calls)
	}
}

func TestToolCallNonZeroExitIsAnswer(t *testing.T) {
	spec, err := Parse([]byte(echoManifest))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	runner := &fakeRunner{result: executor.Result{Output: "boom", ExitCode: 7}}
	result, err := spec.Call(context.Background(), runner, json.RawMessage(`{"query":"x","limit":1}`))
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !result.IsError || result.ExitCode != 7 || !strings.Contains(result.Content, "boom") {
		t.Fatalf("result = %+v", result)
	}
}

func TestToolCallTransportErrorPropagates(t *testing.T) {
	spec, err := Parse([]byte(echoManifest))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	runner := &fakeRunner{err: errors.New("exec: not found")}
	if _, err := spec.Call(context.Background(), runner, json.RawMessage(`{"query":"x","limit":1}`)); err == nil {
		t.Fatal("a transport failure must be an error, not a result")
	}
}

func TestParseModes(t *testing.T) {
	jsonSpec, err := Parse([]byte(`{
	  "schema_version": 1, "name": "j", "description": "d",
	  "command": ["true"], "parse": {"mode": "json"}
	}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	content, structured := jsonSpec.ParseOutput(`{"b":2,"a":[1]}`)
	if !strings.Contains(content, "\n  \"a\": [") {
		t.Fatalf("json output was not pretty-printed: %q", content)
	}
	if len(structured) == 0 {
		t.Fatal("json mode should set the structured result")
	}

	textSpec, err := Parse([]byte(`{
	  "schema_version": 1, "name": "t", "description": "d", "command": ["true"]
	}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if content, structured := textSpec.ParseOutput("  hi  \n"); content != "  hi" || structured != nil {
		t.Fatalf("text mode = %q %v", content, structured)
	}
	if content, _ := textSpec.ParseOutput("   \n"); content != "(no output)" {
		t.Fatalf("empty output = %q", content)
	}
}

func TestRunCases(t *testing.T) {
	spec, err := Parse([]byte(`{
	  "schema_version": 1,
	  "name": "echoes",
	  "description": "Echo a value",
	  "parameters": {"type": "object", "properties": {"value": {"type": "string"}}, "required": ["value"]},
	  "command": ["echo", "{value}"],
	  "cases": [
	    {"name": "ok", "args": {"value": "hi"}, "expect_contains": "hi"},
	    {"name": "wrong output", "args": {"value": "hi"}, "expect_contains": "bye"},
	    {"name": "wrong exit", "args": {"value": "hi"}, "expect_exit": 3}
	  ]
	}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	runner := &fakeRunner{result: executor.Result{Output: "hi\n"}}
	results := spec.RunCases(context.Background(), runner)
	if len(results) != 3 {
		t.Fatalf("results = %+v", results)
	}
	if !results[0].Passed {
		t.Fatalf("first case failed: %+v", results[0])
	}
	if results[1].Passed || !strings.Contains(results[1].Detail, "bye") {
		t.Fatalf("second case = %+v", results[1])
	}
	if results[2].Passed || !strings.Contains(results[2].Detail, "exit") {
		t.Fatalf("third case = %+v", results[2])
	}
}

func TestDiscoverAndLoad(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a.json", `{"schema_version":1,"name":"alpha","description":"A","command":["true"]}`)
	write("b.json", `{"schema_version":1,"name":"beta","description":"B","command":["true"]}`)
	write("notes.txt", "ignored")
	specs, err := Discover(dir)
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	if len(specs) != 2 || specs[0].Name != "alpha" || specs[1].Name != "beta" {
		t.Fatalf("specs = %+v", specs)
	}
	if specs[0].Source == "" {
		t.Fatal("Source should record where the manifest came from")
	}
	// Load accepts the directory too.
	single, err := Load(dir)
	if err == nil {
		t.Fatalf("a directory without tool.json must fail: %+v", single)
	}
	spec, err := Load(filepath.Join(dir, "a.json"))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if spec.Name != "alpha" {
		t.Fatalf("spec = %+v", spec)
	}
}

func TestToolWithoutRunnerIsRejected(t *testing.T) {
	spec, err := Parse([]byte(echoManifest))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if _, err := spec.Tool(nil); err == nil {
		t.Fatal("binding without an argv executor must fail")
	}
}

func TestDiscoverKeepsGoingPastABrokenManifest(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// One per-tool directory layout with a half-edited manifest, and one
	// flat manifest that is fine.
	write(filepath.Join("broken", ManifestFile), `{"schema_version":1,"name":"broken"}`)
	write("good.json", `{"schema_version":1,"name":"good","description":"G","command":["true"]}`)
	specs, err := Discover(dir)
	if err == nil {
		t.Fatal("the broken manifest should be reported")
	}
	if !strings.Contains(err.Error(), "broken") {
		t.Fatalf("err = %v", err)
	}
	if len(specs) != 1 || specs[0].Name != "good" {
		t.Fatalf("specs = %+v", specs)
	}
}
