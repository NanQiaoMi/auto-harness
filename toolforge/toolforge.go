// Package toolforge exposes the declarative-tool authoring loop to the
// model.
//
// A tool that only humans can add is a tool the agent cannot reach for when
// it needs one. The forge gives the model the same three steps a person
// uses — write a manifest, run its cases, install it — with the constraint
// that install refuses without passing evidence.
//
// It lives outside `tools/` on purpose: toolspec imports tools, so a forge
// inside tools would be an import cycle.
package toolforge

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/NanQiaoMi/auto-harness/tools"
	"github.com/NanQiaoMi/auto-harness/toolsmith"
	"github.com/NanQiaoMi/auto-harness/toolspec"
)

// Options configures the forge tool.
type Options struct {
	// Manager owns the install root and the draft directory.
	Manager *toolsmith.Manager
	// Register puts a freshly installed tool into the live registry so the
	// model can use it in the same run instead of waiting for a reload.
	Register func(spec toolspec.Spec, path string) error
}

// manifestActions are the actions that mutate state.
var manifestActions = map[string]bool{"new": true, "install": true, "remove": true}

// New builds the tool_forge tool.
func New(opts Options) *tools.Tool {
	forge := &forge{opts: opts}
	return &tools.Tool{
		Name:        "tool_forge",
		Label:       "tool_forge",
		Description: "Author, test and install a declarative tool (tool.json): one program, a JSON Schema for its arguments, and self-test cases. Actions: list, new, test, install, remove.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action": map[string]any{
					"type":        "string",
					"enum":        []any{"list", "new", "test", "install", "remove"},
					"description": "What to do.",
				},
				"name": map[string]any{
					"type":        "string",
					"description": "Tool name (lowercase, digits, underscore). Required for new/remove; selects the draft or installed tool for test/install when path is omitted.",
				},
				"description": map[string]any{
					"type":        "string",
					"description": "One sentence on what the tool does. It is the model's only routing signal.",
				},
				"command": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "argv template, e.g. [\"rg\", \"--count\", \"{pattern}\"]. No shell.",
				},
				"parameters": map[string]any{
					"type":        "object",
					"description": "JSON Schema object describing the arguments.",
				},
				"read_only": map[string]any{
					"type":        "boolean",
					"description": "True when the program cannot change the workspace.",
				},
				"timeout_ms": map[string]any{
					"type":        "integer",
					"description": "Per-call budget in milliseconds (100-600000).",
				},
				"cases": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"name":                map[string]any{"type": "string"},
							"args":                map[string]any{"type": "object"},
							"expect_exit":         map[string]any{"type": "integer"},
							"expect_contains":     map[string]any{"type": "string"},
							"expect_not_contains": map[string]any{"type": "string"},
						},
					},
					"description": "Self-tests: sample arguments plus expectations.",
				},
				"path": map[string]any{
					"type":        "string",
					"description": "Manifest path or directory. Defaults to the draft for name.",
				},
			},
			"required": []any{"action"},
		},
		ReadOnly:  false,
		Exclusive: true,
		Execute: func(ctx context.Context, callID string, args json.RawMessage, onUpdate func(tools.Update)) (tools.Result, error) {
			return forge.run(ctx, args)
		},
	}
}

// forge is the tool implementation.
type forge struct {
	opts Options
}

// call is the decoded argument object.
type call struct {
	Action      string          `json:"action"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Command     []string        `json:"command"`
	Parameters  map[string]any  `json:"parameters"`
	ReadOnly    bool            `json:"read_only"`
	TimeoutMS   int             `json:"timeout_ms"`
	Cases       []toolspec.Case `json:"cases"`
	Path        string          `json:"path"`
}

// run dispatches one action.
func (f *forge) run(ctx context.Context, raw json.RawMessage) (tools.Result, error) {
	var request call
	if err := json.Unmarshal(raw, &request); err != nil {
		return tools.Result{IsError: true, Content: "arguments must be a JSON object: " + err.Error()}, nil
	}
	action := strings.ToLower(strings.TrimSpace(request.Action))
	if f.opts.Manager == nil {
		return tools.Result{IsError: true, Content: "tool authoring is disabled: no install root"}, nil
	}
	switch action {
	case "list":
		return f.list()
	case "new":
		return f.newDraft(request)
	case "test":
		return f.test(ctx, request)
	case "install":
		return f.install(ctx, request)
	case "remove":
		return f.remove(request)
	}
	return tools.Result{IsError: true, Content: fmt.Sprintf("unknown action %q: use list, new, test, install or remove", request.Action)}, nil
}

// list shows installed tools and drafts.
func (f *forge) list() (tools.Result, error) {
	installed, err := f.opts.Manager.List()
	if err != nil {
		return tools.Result{IsError: true, Content: "list installed: " + err.Error()}, nil
	}
	var b strings.Builder
	b.WriteString("installed tools:\n")
	if len(installed) == 0 {
		b.WriteString("  (none)\n")
	}
	for _, entry := range installed {
		mode := "write"
		if entry.ReadOnly {
			mode = "read"
		}
		fmt.Fprintf(&b, "  %-24s %-5s %d case(s)  %s\n", entry.Name, mode, entry.Cases, entry.Description)
	}
	drafts := f.drafts()
	b.WriteString("drafts:\n")
	if len(drafts) == 0 {
		b.WriteString("  (none)\n")
	}
	for _, draft := range drafts {
		fmt.Fprintf(&b, "  %s\n", draft)
	}
	return tools.Result{Content: b.String()}, nil
}

// drafts lists the manifests in the candidate directory.
func (f *forge) drafts() []string {
	entries, err := os.ReadDir(f.opts.Manager.Candidates)
	if err != nil {
		return nil
	}
	var out []string
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		path := filepath.Join(f.opts.Manager.Candidates, entry.Name(), toolspec.ManifestFile)
		if _, err := os.Stat(path); err == nil {
			out = append(out, path)
		}
	}
	sort.Strings(out)
	return out
}

// newDraft validates and writes the manifest to the candidate directory.
func (f *forge) newDraft(request call) (tools.Result, error) {
	spec := toolspec.Spec{
		SchemaVersion: toolspec.SchemaVersion,
		Name:          strings.TrimSpace(request.Name),
		Description:   strings.TrimSpace(request.Description),
		ReadOnly:      request.ReadOnly,
		TimeoutMS:     request.TimeoutMS,
		Parameters:    request.Parameters,
		Command:       request.Command,
		Cases:         request.Cases,
	}
	path, err := f.opts.Manager.WriteDraft(spec)
	if err != nil {
		return tools.Result{IsError: true, Content: "the manifest is not valid: " + err.Error()}, nil
	}
	content := fmt.Sprintf("draft written: %s\nnext: action=\"test\" with path %q, then action=\"install\".", path, path)
	if len(spec.Cases) == 0 {
		content += "\nwarning: no cases yet; install requires at least one passing case."
	}
	return tools.Result{Content: content, Structured: mustJSON(map[string]any{"path": path, "name": spec.Name})}, nil
}

// resolvePath finds the manifest for test and install.
func (f *forge) resolvePath(request call) (string, error) {
	if path := strings.TrimSpace(request.Path); path != "" {
		return path, nil
	}
	name := strings.TrimSpace(request.Name)
	if name == "" {
		return "", fmt.Errorf("give a path or a name")
	}
	draft := f.opts.Manager.CandidatePath(name)
	if _, err := os.Stat(draft); err == nil {
		return draft, nil
	}
	installed := filepath.Join(f.opts.Manager.Dir, name)
	if _, err := os.Stat(installed); err == nil {
		return installed, nil
	}
	return "", fmt.Errorf("no draft or installed tool named %q", name)
}

// test runs the manifest's cases.
func (f *forge) test(ctx context.Context, request call) (tools.Result, error) {
	path, err := f.resolvePath(request)
	if err != nil {
		return tools.Result{IsError: true, Content: err.Error()}, nil
	}
	spec, err := toolspec.Load(path)
	if err != nil {
		return tools.Result{IsError: true, Content: "load: " + err.Error()}, nil
	}
	if len(spec.Cases) == 0 {
		return tools.Result{
			IsError: true,
			Content: fmt.Sprintf("%s declares no cases: add a `cases` array so the tool can prove it works", spec.Name),
		}, nil
	}
	results := spec.RunCases(ctx, f.opts.Manager.Runner)
	return caseResult(spec.Name, path, results)
}

// install tests then installs, registering the tool for this run.
func (f *forge) install(ctx context.Context, request call) (tools.Result, error) {
	path, err := f.resolvePath(request)
	if err != nil {
		return tools.Result{IsError: true, Content: err.Error()}, nil
	}
	result, spec, err := f.opts.Manager.InstallFile(ctx, path)
	if err != nil {
		content := "install refused: " + err.Error()
		if len(result.Cases) > 0 {
			content += "\n" + formatCases(result.Cases)
		}
		return tools.Result{IsError: true, Content: content, Structured: casesJSON(spec.Name, result.Cases)}, nil
	}
	content := fmt.Sprintf("installed %s at %s (%d passing case(s))", spec.Name, result.Path, len(result.Cases))
	if result.Replaced {
		content += "; the previous version was replaced"
	}
	if f.opts.Register != nil {
		if err := f.opts.Register(spec, result.Path); err != nil {
			content += "\nregistered on disk, but this run cannot call it yet: " + err.Error()
		} else {
			content += "\nthe tool is available now: call it as " + spec.Name
		}
	}
	return tools.Result{Content: content, Structured: mustJSON(map[string]any{
		"name": spec.Name, "path": result.Path, "replaced": result.Replaced,
	})}, nil
}

// remove deletes an installed tool.
func (f *forge) remove(request call) (tools.Result, error) {
	name := strings.TrimSpace(request.Name)
	if name == "" {
		return tools.Result{IsError: true, Content: "remove needs a name"}, nil
	}
	if err := f.opts.Manager.Uninstall(name); err != nil {
		return tools.Result{IsError: true, Content: err.Error()}, nil
	}
	return tools.Result{Content: fmt.Sprintf("removed %s (drafts are untouched)", name)}, nil
}

// caseResult renders a self-test outcome.
func caseResult(name, path string, results []toolspec.CaseResult) (tools.Result, error) {
	failed := 0
	for _, result := range results {
		if !result.Passed {
			failed++
		}
	}
	content := fmt.Sprintf("%s (%s)\n%s", name, path, formatCases(results))
	structred := casesJSON(name, results)
	if failed > 0 {
		return tools.Result{
			IsError:    true,
			Content:    fmt.Sprintf("%d of %d cases failed\n%s", failed, len(results), content),
			Structured: structred,
		}, nil
	}
	return tools.Result{Content: content, Structured: structred}, nil
}

// formatCases renders per-case lines.
func formatCases(results []toolspec.CaseResult) string {
	var b strings.Builder
	for _, result := range results {
		mark := "[ok]  "
		if !result.Passed {
			mark = "[fail]"
		}
		fmt.Fprintf(&b, "%s %-16s exit=%d %s", mark, result.Name, result.Exit, result.Elapsed)
		if result.Detail != "" {
			fmt.Fprintf(&b, "  %s", result.Detail)
		}
		b.WriteString("\n")
		if !result.Passed && strings.TrimSpace(result.Output) != "" {
			fmt.Fprintf(&b, "       output: %s\n", firstLines(result.Output, 5))
		}
	}
	return b.String()
}

// casesJSON is the machine-readable form of the self-test.
func casesJSON(name string, results []toolspec.CaseResult) json.RawMessage {
	rows := make([]map[string]any, 0, len(results))
	for _, result := range results {
		rows = append(rows, map[string]any{
			"name": result.Name, "passed": result.Passed, "exit": result.Exit,
			"detail": result.Detail, "elapsed_ms": result.Elapsed.Milliseconds(),
		})
	}
	return mustJSON(map[string]any{"tool": name, "cases": rows})
}

// firstLines returns at most n lines.
func firstLines(text string, n int) string {
	lines := strings.Split(text, "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, " / ")
}

// mustJSON renders a value, falling back to an empty object.
func mustJSON(value any) json.RawMessage {
	encoded, err := json.Marshal(value)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return encoded
}
