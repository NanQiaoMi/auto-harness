package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const draftTrace = `{"type":"message_end","message":{"role":"user","text":"Fix the flaky pagination test."}}
{"type":"tool_execution_start","tool":"read","arguments":{"path":"pagination_test.go"}}
{"type":"tool_execution_end","tool":"read","result":{"is_error":false}}
{"type":"tool_execution_start","tool":"bash","arguments":{"command":"go test ./..."}}
{"type":"tool_execution_end","tool":"bash","result":{"is_error":false,"exit_code":0}}
`

func TestSkillDraftCommand(t *testing.T) {
	dir := t.TempDir()
	trace := filepath.Join(dir, "trace.jsonl")
	if err := os.WriteFile(trace, []byte(draftTrace), 0o644); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "SKILL.md")
	if code, err := runSkillCommand([]string{"draft", trace, "-o", output, "-name", "custom-skill"}); err != nil || code != 0 {
		t.Fatalf("draft: %v %d", err, code)
	}
	data, err := os.ReadFile(output)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	text := string(data)
	for _, want := range []string{"name: custom-skill", "## Steps", "`read`", "- `go test ./...`"} {
		if !strings.Contains(text, want) {
			t.Fatalf("draft lacks %q:\n%s", want, text)
		}
	}
}

func TestSkillDraftCommandRejectsBadInput(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.jsonl")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if code, err := runSkillCommand([]string{"draft", empty}); err == nil || code == 0 {
		t.Fatal("an empty trace must fail")
	}
	if code, err := runSkillCommand([]string{"draft"}); err == nil || code == 0 {
		t.Fatal("missing trace must fail")
	}
	if code, err := runSkillCommand([]string{"draft", empty, "-frobnicate"}); err == nil || code == 0 {
		t.Fatal("an unknown option must fail")
	}
	if code, err := runSkillCommand([]string{"nope"}); err == nil || code == 0 {
		t.Fatal("an unknown subcommand must fail")
	}
}
