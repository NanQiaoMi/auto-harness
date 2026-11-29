package runtime

import (
	"context"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/agent"
	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/session"
	"github.com/NanQiaoMi/auto-harness/todo"
)

const planAnswer = `{"items":[{"content":"inspect the code","priority":"high"},{"content":"run the tests"}]}`

func TestGeneratePlanUsesUtilityModel(t *testing.T) {
	registry, provider := summarizerRegistry(t)
	provider.content = planAnswer
	routing := &routingOptions{UtilityModel: "claude-haiku-5-5"}
	items, err := generatePlan(context.Background(), registry, routing, "claude-sonnet-5-5", "fix it", nil)
	if err != nil {
		t.Fatalf("generatePlan: %v", err)
	}
	if len(provider.models) != 1 || provider.models[0] != "claude-haiku-5-5" {
		t.Fatalf("planning used %v, want the utility model", provider.models)
	}
	if len(provider.schemas) != 1 || provider.schemas[0] == nil || provider.schemas[0].Name != "task_plan" {
		t.Fatalf("planning schema = %+v", provider.schemas)
	}
	if len(items) != 2 {
		t.Fatalf("items = %+v", items)
	}
	if items[0].ID != "t1" || items[1].ID != "t2" {
		t.Fatalf("ids = %s, %s", items[0].ID, items[1].ID)
	}
	if items[0].Priority != todo.High || items[1].Priority != todo.Medium {
		t.Fatalf("priorities = %s, %s", items[0].Priority, items[1].Priority)
	}
	for _, item := range items {
		if item.Status != todo.Pending {
			t.Fatalf("seeded item status = %s, want pending", item.Status)
		}
	}
	if err := todo.Validate(items); err != nil {
		t.Fatalf("generated plan is invalid: %v", err)
	}
}

func TestGeneratePlanFallsBackToMainModel(t *testing.T) {
	registry, provider := summarizerRegistry(t)
	provider.content = planAnswer
	var logged string
	logf := func(format string, args ...any) { logged = format }
	// gpt-5.2 needs an OpenAI endpoint; this registry only has an
	// Anthropic one, so planning must continue on the main model.
	routing := &routingOptions{UtilityModel: "gpt-5.2"}
	if _, err := generatePlan(context.Background(), registry, routing, "claude-sonnet-5-5", "fix it", logf); err != nil {
		t.Fatal(err)
	}
	if len(provider.models) != 1 || provider.models[0] != "claude-sonnet-5-5" {
		t.Fatalf("planning used %v, want the main model", provider.models)
	}
	if !strings.Contains(logged, "plan model") {
		t.Fatalf("log = %q", logged)
	}
}

func TestGeneratePlanRejectsAnEmptyAnswer(t *testing.T) {
	registry, provider := summarizerRegistry(t)
	provider.content = `{"items":[]}`
	if _, err := generatePlan(context.Background(), registry, &routingOptions{}, "claude-sonnet-5-5", "fix it", nil); err == nil {
		t.Fatal("an empty plan should be reported")
	}
}

func TestInstallPlanningWritesPlanAndEmits(t *testing.T) {
	registry, provider := summarizerRegistry(t)
	provider.content = planAnswer
	bus := ext.NewBus()
	var updates []todo.State
	bus.On(ext.EventTodoUpdate, func(event *ext.Event) error {
		if state, ok := event.Data["todo"].(todo.State); ok {
			updates = append(updates, state)
		}
		return nil
	})
	ag := agent.New(agent.Config{Provider: provider, Model: "claude-sonnet-5-5"}, bus, nil)
	sess, err := session.New(t.TempDir(), "test-model")
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	ag.Session = sess

	installPlanning(ag, registry, &routingOptions{UtilityModel: "claude-haiku-5-5"}, bus, nil)
	if err := ag.Config().Plan(context.Background(), "fix it"); err != nil {
		t.Fatalf("plan hook: %v", err)
	}
	items := sess.Todos()
	if len(items) != 2 || items[0].Content != "inspect the code" {
		t.Fatalf("session plan = %+v", items)
	}
	if len(updates) != 1 || len(updates[0].Items) != 2 || updates[0].Counts.Pending != 2 {
		t.Fatalf("todo_update events = %+v", updates)
	}
}
