package skilldraft

import (
	"strings"
	"testing"
	"time"
)

const trace = `{"type":"session","id":"s1"}
{"type":"message_end","message":{"role":"user","text":"Fix the flaky pagination test and make it deterministic."}}
{"type":"tool_execution_start","tool":"read","arguments":{"path":"pagination_test.go"}}
{"type":"tool_execution_end","tool":"read","result":{"is_error":false}}
{"type":"tool_execution_start","tool":"grep","arguments":{"pattern":"flaky"}}
{"type":"tool_execution_end","tool":"grep","result":{"is_error":false}}
{"type":"tool_execution_start","tool":"bash","arguments":{"command":"go test ./... -run TestPagination -count=5"}}
{"type":"tool_execution_end","tool":"bash","result":{"is_error":true,"exit_code":1}}
{"type":"tool_execution_start","tool":"apply_patch","arguments":{"path":"pagination_test.go"}}
{"type":"tool_execution_end","tool":"apply_patch","result":{"is_error":false}}
{"type":"tool_execution_start","tool":"bash","arguments":{"command":"go test ./..."}}
{"type":"tool_execution_end","tool":"bash","result":{"is_error":false,"exit_code":0}}
{"type":"message_end","message":{"role":"assistant","text":"The test now waits for the paginator instead of sleeping."}}
`

func TestFromTraceBuildsADraft(t *testing.T) {
	draft, err := FromTrace(strings.NewReader(trace), Options{
		Now: func() time.Time { return time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("draft: %v", err)
	}
	// The name is capped at 48 characters: it has to fit a skill name.
	if draft.Name != "fix-the-flaky-pagination-test-and-make-it-determ" {
		t.Fatalf("name = %q", draft.Name)
	}
	if !strings.Contains(draft.Description, "flaky pagination") {
		t.Fatalf("description = %q", draft.Description)
	}
	// read, grep, the failing run, the patch, the passing run.
	if len(draft.Steps) != 5 {
		t.Fatalf("steps = %v", draft.Steps)
	}
	if !strings.Contains(draft.Steps[0], "pagination_test.go") {
		t.Fatalf("first step = %q", draft.Steps[0])
	}
	// Only the command that ended zero is a verification candidate.
	if len(draft.Checks) != 1 || draft.Checks[0] != "go test ./..." {
		t.Fatalf("checks = %v", draft.Checks)
	}

	markdown := draft.Markdown()
	for _, want := range []string{
		"---\nname: fix-the-flaky", "description: Use when:",
		"# Fix the flaky pagination test", "## When to use", "## Steps",
		"## Verification", "- `go test ./...`", "## Draft notes",
	} {
		if !strings.Contains(markdown, want) {
			t.Fatalf("markdown lacks %q:\n%s", want, markdown)
		}
	}
	// The failing command is still a legitimate step; it must not appear as
	// verification.
	verification := markdown[strings.Index(markdown, "## Verification"):]
	if strings.Contains(verification, "-run TestPagination") {
		t.Fatalf("a failing command must not be a verification step:\n%s", markdown)
	}
}

func TestFromTraceWithoutUserMessage(t *testing.T) {
	only := `{"type":"tool_execution_start","tool":"read","arguments":{"path":"x.go"}}
{"type":"tool_execution_end","tool":"read","result":{"is_error":false}}
`
	draft, err := FromTrace(strings.NewReader(only), Options{})
	if err != nil {
		t.Fatalf("draft: %v", err)
	}
	if draft.Prompt != "" || draft.Description == "" {
		t.Fatalf("draft = %+v", draft)
	}
	joined := strings.Join(draft.Notes, "; ")
	if !strings.Contains(joined, "no user message") || !strings.Contains(joined, "no command") {
		t.Fatalf("notes = %v", draft.Notes)
	}
	if !strings.Contains(draft.Markdown(), "TODO: describe the situation") {
		t.Fatal("the draft should ask for the missing section")
	}
}

func TestFromTraceRejectsUnusableInput(t *testing.T) {
	if _, err := FromTrace(strings.NewReader(""), Options{}); err == nil {
		t.Fatal("an empty trace must fail")
	}
	if _, err := FromTrace(strings.NewReader("not json\n"), Options{}); err == nil {
		t.Fatal("a trace without records must fail")
	}
	noTools := `{"type":"message_end","message":{"role":"user","text":"hello"}}`
	if _, err := FromTrace(strings.NewReader(noTools), Options{}); err == nil {
		t.Fatal("a trace without tool calls must fail")
	}
}

func TestOptionsOverrideTheDerivedValues(t *testing.T) {
	draft, err := FromTrace(strings.NewReader(trace), Options{
		Name:        "custom-name",
		Description: "Use when you need the very specific thing.",
		Title:       "Custom title",
		MaxSteps:    2,
	})
	if err != nil {
		t.Fatalf("draft: %v", err)
	}
	if draft.Name != "custom-name" || draft.Title != "Custom title" {
		t.Fatalf("draft = %+v", draft)
	}
	if len(draft.Steps) != 2 {
		t.Fatalf("steps = %v", draft.Steps)
	}
	if !strings.Contains(draft.Markdown(), "name: custom-name") {
		t.Fatalf("markdown = %s", draft.Markdown())
	}
}

func TestSlug(t *testing.T) {
	cases := map[string]string{
		"Fix the flaky test!":   "fix-the-flaky-test",
		"":                      "drafted-skill",
		"123 numbers first":     "skill-123-numbers-first",
		"  multiple   spaces  ": "multiple-spaces",
		"a very long title that goes on and on and on and on": "a-very-long-title-that-goes-on-and-on-and-on-and",
	}
	for input, want := range cases {
		if got := Slug(input); got != want {
			t.Fatalf("Slug(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestDescribeToolFallsBackToTheName(t *testing.T) {
	if got := describeTool("todo", nil); got != "`todo`" {
		t.Fatalf("got %q", got)
	}
	if got := describeTool("webfetch", []byte(`{"url":"https://example.com"}`)); !strings.Contains(got, "example.com") {
		t.Fatalf("got %q", got)
	}
}
