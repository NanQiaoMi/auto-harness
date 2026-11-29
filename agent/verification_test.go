package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/tools"
	"github.com/NanQiaoMi/auto-harness/verify"
)

func TestAgentVerificationPromptRules(t *testing.T) {
	provider := &fakeProvider{responses: []llm.Message{{Content: "one"}, {Content: "two"}}}
	ag := New(Config{
		Provider: provider, Model: "test-model", MaxTurns: 5, Verification: true,
	}, ext.NewBus(), tools.NewRegistry())
	if _, err := ag.Run(context.Background(), "first"); err != nil {
		t.Fatal(err)
	}
	if _, err := ag.Run(context.Background(), "second"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(provider.requests[0].System, "## Verification") {
		t.Errorf("system prompt has no verification rules:\n%s", provider.requests[0].System)
	}
	if provider.requests[0].System != provider.requests[1].System {
		t.Error("the verification rules changed between turns and would break prefix caching")
	}

	plain := &fakeProvider{responses: []llm.Message{{Content: "plain"}}}
	plainAgent := New(Config{
		Provider: plain, Model: "test-model", MaxTurns: 5,
	}, ext.NewBus(), tools.NewRegistry())
	if _, err := plainAgent.Run(context.Background(), "plain"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plain.requests[0].System, "## Verification") {
		t.Errorf("verification rules appeared without a verifier:\n%s", plain.requests[0].System)
	}
}

func TestAgentFixesFailingVerificationBeforeSettle(t *testing.T) {
	workdir := t.TempDir()
	provider := &fakeProvider{responses: []llm.Message{
		{ToolCalls: []llm.ToolCall{{
			ID:        "write-1",
			Name:      "write",
			Arguments: json.RawMessage(`{"path":"attempt.txt","content":"attempt"}`),
		}}},
		{Content: "done"},
		{ToolCalls: []llm.ToolCall{{
			ID:        "write-2",
			Name:      "write",
			Arguments: json.RawMessage(`{"path":"fixed.txt","content":"fixed"}`),
		}}},
		{Content: "fixed"},
	}}
	ag, registry, bus := newTestAgent(t, provider)
	ag.cfg.Verification = true
	if err := registry.Register(tools.NewWriteToolAt(workdir)); err != nil {
		t.Fatal(err)
	}

	var reports []verify.Report
	bus.On(ext.EventVerification, func(e *ext.Event) error {
		if report, ok := e.Data["verification"].(verify.Report); ok {
			reports = append(reports, report)
		}
		return nil
	})

	verifier, err := verify.New(verify.Options{
		Config: &config.VerificationConfig{
			Commands: []config.VerificationCommand{{
				Name: "check", Command: "test -f fixed.txt", TimeoutSeconds: 10,
			}},
		},
		Workdir:  workdir,
		Registry: registry,
		Bus:      bus,
	})
	if err != nil {
		t.Fatal(err)
	}
	if verifier == nil {
		t.Fatal("verifier was not created")
	}
	verifier.Install()
	defer verifier.Close()

	result, err := ag.Run(context.Background(), "fix the failing check")
	if err != nil {
		t.Fatal(err)
	}
	if !result.Continued {
		t.Error("the run settled without reacting to the verification failure")
	}
	if result.Final != "fixed" {
		t.Errorf("final = %q", result.Final)
	}
	if _, err := os.Stat(filepath.Join(workdir, "fixed.txt")); err != nil {
		t.Fatalf("the model's fix was not written: %v", err)
	}

	foundFeedback := false
	for _, request := range provider.requests {
		if !strings.Contains(request.System, "## Verification") {
			t.Errorf("request system prompt has no verification rules")
		}
		if len(request.Messages) == 0 {
			continue
		}
		tail := request.Messages[len(request.Messages)-1]
		if strings.Contains(tail.Content, "<verification_result>") &&
			strings.Contains(tail.Content, "check: exit 1") {
			foundFeedback = true
		}
	}
	if !foundFeedback {
		t.Fatal("no request carried the verification failure back to the model")
	}
	history := ag.History()
	foundHistory := false
	for _, message := range history {
		if strings.Contains(message.Content, "<verification_result>") {
			foundHistory = true
		}
	}
	if !foundHistory {
		t.Error("the verification feedback was not kept in the conversation history")
	}

	var failed, passed int
	for _, report := range reports {
		if report.Phase != verify.PhaseEnd {
			continue
		}
		if report.Passed {
			passed++
		} else {
			failed++
		}
	}
	if failed != 1 || passed != 1 {
		t.Fatalf("verification reports: failed=%d passed=%d (%#v)", failed, passed, reports)
	}
}
