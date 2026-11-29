package runtime

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/NanQiaoMi/auto-harness/agent"
	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/todo"
)

// planMaxSteps bounds a generated plan. It matches the schema the model
// answers against; a longer plan is a backlog, and the todo tool can
// still extend it later.
const planMaxSteps = 8

// planSystemPrompt keeps the planner's job narrow: order the work, do
// not solve it. The first cheap discovery step and a final verification
// step make the plan useful to a model that tends to act before it
// looks.
const planSystemPrompt = `You write the initial task plan for an autonomous coding agent.
Break the user's request into 2 to 8 concrete steps, in execution order.
- Each step is one verifiable action (inspect a file, make a change, run a check).
- Put the cheapest discovery step first and a verification step last.
- Write each step as a command to yourself, under 100 characters.
- Do not add steps that need the user's answer; the agent will ask.
- If the request is already one direct action, return one step.
Return JSON only.`

// planResponseSchema is the shape the planner answers with.
func planResponseSchema() *llm.ResponseSchema {
	return &llm.ResponseSchema{
		Name: "task_plan",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"items": map[string]any{
					"type":     "array",
					"minItems": 1,
					"maxItems": planMaxSteps,
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"content": map[string]any{
								"type":        "string",
								"description": "one concrete step written as a command to yourself",
							},
							"priority": map[string]any{
								"type":        "string",
								"enum":        []string{"high", "medium", "low"},
								"description": "how much the step blocks the rest of the work",
							},
						},
						"required":             []string{"content"},
						"additionalProperties": false,
					},
				},
			},
			"required":             []string{"items"},
			"additionalProperties": false,
		},
	}
}

// installPlanning wires the initial plan generator onto the agent.
//
// The agent decides when to call it (todo active, plan empty, first
// user turn); this hook owns the model call, the session write and the
// todo_update event, so every entry point — CLI, REPL, RPC, skills —
// publishes the seeded plan the same way the todo tool does.
func installPlanning(ag *agent.Agent, reg *llm.Registry, routing *routingOptions, bus *ext.Bus, logf func(string, ...any)) {
	ag.SetPlan(func(ctx context.Context, prompt string) error {
		items, err := generatePlan(ctx, reg, routing, ag.Config().Model, prompt, logf)
		if err != nil {
			return err
		}
		if ag.Session == nil {
			return fmt.Errorf("no active session")
		}
		if err := ag.Session.SetTodos(items); err != nil {
			return err
		}
		if bus != nil {
			_ = bus.Emit(&ext.Event{
				Type: ext.EventTodoUpdate,
				Data: map[string]any{"todo": todo.StateOf(items)},
			})
		}
		return nil
	})
}

// generatePlan asks the utility model for the initial plan and turns
// the answer into plan items. A utility model that cannot be resolved
// falls back to the main model, like compaction does; the caller treats
// any failure as "run without a seeded plan".
func generatePlan(ctx context.Context, reg *llm.Registry, routing *routingOptions, mainModel, prompt string, logf func(string, ...any)) ([]todo.Item, error) {
	model := utilityModelFor(routing, mainModel)
	provider, err := reg.ProviderFor(model, "")
	if err != nil && model != mainModel {
		if logf != nil {
			logf("plan model %q is unavailable (%v); planning with %q", model, err, mainModel)
		}
		model = mainModel
		provider, err = reg.ProviderFor(model, "")
	}
	if err != nil {
		return nil, err
	}

	var answer struct {
		Items []struct {
			Content  string `json:"content"`
			Priority string `json:"priority"`
		} `json:"items"`
	}
	if _, err := llm.CompleteJSON(ctx, provider, llm.ChatRequest{
		Model:     model,
		System:    planSystemPrompt,
		Messages:  []llm.Message{{Role: llm.RoleUser, Content: prompt}},
		MaxTokens: 1024,
	}, planResponseSchema(), &answer); err != nil {
		return nil, err
	}

	items := make([]todo.Item, 0, len(answer.Items))
	for _, raw := range answer.Items {
		content := strings.TrimSpace(raw.Content)
		if content == "" {
			continue
		}
		if utf8.RuneCountInString(content) > todo.MaxContentRunes {
			content = string([]rune(content)[:todo.MaxContentRunes])
		}
		priority := todo.Priority(strings.TrimSpace(raw.Priority))
		if !priority.Valid() {
			priority = todo.Medium
		}
		items = append(items, todo.Item{
			ID:       todo.NextID(items),
			Content:  content,
			Status:   todo.Pending,
			Priority: priority,
		})
		if len(items) >= planMaxSteps {
			break
		}
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("the planner returned no steps")
	}
	items = todo.Normalize(items)
	if err := todo.Validate(items); err != nil {
		return nil, err
	}
	return items, nil
}
