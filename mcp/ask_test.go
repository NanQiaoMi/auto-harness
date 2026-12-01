package mcp

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// askTestTool builds an ask tool with a two-second default and ceiling.
func askTestTool(ask func(context.Context, string) (string, error)) ServerTool {
	return NewAskTool(AskToolOptions{
		DefaultTimeout: 2 * time.Second,
		MaxTimeout:     2 * time.Second,
		Ask:            ask,
	})
}

func TestAskToolTimeoutReturnsStructuredError(t *testing.T) {
	const max = 3 * time.Second
	workerExited := make(chan struct{})
	tool := NewAskTool(AskToolOptions{
		DefaultTimeout: max,
		MaxTimeout:     max,
		Ask: func(ctx context.Context, _ string) (string, error) {
			<-ctx.Done()
			close(workerExited)
			return "", ctx.Err()
		},
	})

	start := time.Now()
	result, err := tool.Call(context.Background(), map[string]any{
		"prompt":          "take your time",
		"timeout_seconds": float64(1),
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if !result.IsError {
		t.Fatalf("a timed-out call must be a tool error: %+v", result)
	}
	// The call must return at the deadline, not when the agent eventually
	// notices cancellation.
	if elapsed < time.Second {
		t.Fatalf("returned before the 1s budget: %v", elapsed)
	}
	if elapsed > max {
		t.Fatalf("returned after the %v ceiling: %v", max, elapsed)
	}

	var report map[string]any
	if err := json.Unmarshal(result.Structured, &report); err != nil {
		t.Fatalf("structured result %q: %v", result.Structured, err)
	}
	if report["error"] != "timeout" {
		t.Fatalf("error = %v", report["error"])
	}
	if report["timeout_seconds"] != float64(1) {
		t.Fatalf("timeout_seconds = %v", report["timeout_seconds"])
	}
	if report["requested_timeout_seconds"] != float64(1) {
		t.Fatalf("requested_timeout_seconds = %v", report["requested_timeout_seconds"])
	}
	if report["max_timeout_seconds"] != float64(3) {
		t.Fatalf("max_timeout_seconds = %v", report["max_timeout_seconds"])
	}
	if clamped, _ := report["clamped"].(bool); clamped {
		t.Fatalf("an in-range timeout must not be flagged as clamped: %v", report)
	}

	text := result.Content[0].Text
	if !strings.Contains(text, "timed out") || !strings.Contains(text, "1s") || !strings.Contains(text, "3s") {
		t.Fatalf("text should name the timeout and the maximum: %q", text)
	}

	// The worker received the cancelled context and has returned; a leak
	// here would mean the wrapper stranded it on a channel send.
	select {
	case <-workerExited:
	case <-time.After(time.Second):
		t.Fatal("the waiting goroutine did not exit after the context was cancelled")
	}
}

func TestAskToolClampsAboveMaximum(t *testing.T) {
	var deadlineSeen bool
	var remaining time.Duration
	tool := askTestTool(func(ctx context.Context, _ string) (string, error) {
		deadline, ok := ctx.Deadline()
		if ok {
			deadlineSeen = true
			remaining = time.Until(deadline)
		}
		return "the answer", nil
	})

	result, err := tool.Call(context.Background(), map[string]any{
		"prompt":          "run long",
		"timeout_seconds": float64(600),
	})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if result.IsError {
		t.Fatalf("a clamped call still runs: %+v", result)
	}
	if !deadlineSeen {
		t.Fatal("the ask function saw no deadline")
	}
	if remaining < 1500*time.Millisecond || remaining > 2100*time.Millisecond {
		t.Fatalf("effective budget = %v, want about 2s", remaining)
	}

	text := result.Content[0].Text
	if !strings.Contains(text, "clamped") || !strings.Contains(text, "maximum") {
		t.Fatalf("the text must explain the clamp: %q", text)
	}
	if !strings.Contains(text, "the answer") {
		t.Fatalf("the answer must survive the note: %q", text)
	}

	var report map[string]any
	if err := json.Unmarshal(result.Structured, &report); err != nil {
		t.Fatalf("structured result %q: %v", result.Structured, err)
	}
	if clamped, _ := report["clamped"].(bool); !clamped {
		t.Fatalf("clamped = %v", report["clamped"])
	}
	if report["requested_timeout_seconds"] != float64(600) {
		t.Fatalf("requested_timeout_seconds = %v", report["requested_timeout_seconds"])
	}
	if report["timeout_seconds"] != float64(2) {
		t.Fatalf("timeout_seconds = %v", report["timeout_seconds"])
	}
	if report["max_timeout_seconds"] != float64(2) {
		t.Fatalf("max_timeout_seconds = %v", report["max_timeout_seconds"])
	}
}

func TestAskToolTimeoutArgumentRules(t *testing.T) {
	const def = 2 * time.Second
	const max = 2 * time.Second
	tests := []struct {
		name        string
		value       any
		present     bool
		wantError   bool
		wantClamped bool
		wantBudget  time.Duration
	}{
		{name: "omitted uses the default", present: false, wantBudget: def},
		{name: "zero uses the default", value: float64(0), present: true, wantBudget: def},
		{name: "negative uses the default", value: float64(-30), present: true, wantBudget: def},
		{name: "null uses the default", value: nil, present: true, wantBudget: def},
		{name: "string is rejected", value: "30", present: true, wantError: true},
		{name: "fraction is rejected", value: 1.5, present: true, wantError: true},
		{name: "bool is rejected", value: true, present: true, wantError: true},
		{name: "array is rejected", value: []any{float64(1)}, present: true, wantError: true},
		{name: "maximum is accepted", value: float64(2), present: true, wantBudget: max},
		{name: "above maximum is clamped", value: float64(3), present: true, wantClamped: true, wantBudget: max},
		{name: "a huge value is clamped", value: float64(1e18), present: true, wantClamped: true, wantBudget: max},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var called bool
			var remaining time.Duration
			tool := NewAskTool(AskToolOptions{
				DefaultTimeout: def,
				MaxTimeout:     max,
				Ask: func(ctx context.Context, _ string) (string, error) {
					called = true
					if deadline, ok := ctx.Deadline(); ok {
						remaining = time.Until(deadline)
					}
					return "ok", nil
				},
			})
			args := map[string]any{"prompt": "do it"}
			if test.present {
				args["timeout_seconds"] = test.value
			}

			result, err := tool.Call(context.Background(), args)
			if err != nil {
				t.Fatalf("call: %v", err)
			}
			if test.wantError {
				if !result.IsError {
					t.Fatalf("a bad timeout must be a tool error: %+v", result)
				}
				if called {
					t.Fatal("a bad timeout must not start a run")
				}
				var report map[string]any
				if err := json.Unmarshal(result.Structured, &report); err != nil {
					t.Fatalf("structured result %q: %v", result.Structured, err)
				}
				if report["error"] != "invalid_timeout" {
					t.Fatalf("error = %v", report["error"])
				}
				if text := result.Content[0].Text; !strings.Contains(text, "timeout_seconds") {
					t.Fatalf("text should name the argument: %q", text)
				}
				return
			}

			if result.IsError {
				t.Fatalf("unexpected tool error: %+v", result)
			}
			if !called {
				t.Fatal("the run should have started")
			}
			if remaining < test.wantBudget-500*time.Millisecond || remaining > test.wantBudget+100*time.Millisecond {
				t.Fatalf("effective budget = %v, want about %v", remaining, test.wantBudget)
			}

			var report map[string]any
			if len(result.Structured) > 0 {
				if err := json.Unmarshal(result.Structured, &report); err != nil {
					t.Fatalf("structured result %q: %v", result.Structured, err)
				}
			}
			clamped, _ := report["clamped"].(bool)
			if clamped != test.wantClamped {
				t.Fatalf("clamped = %v, want %v (structured: %s)", clamped, test.wantClamped, result.Structured)
			}
			text := result.Content[0].Text
			if test.wantClamped && !strings.Contains(text, "clamped") {
				t.Fatalf("a clamped result must say so: %q", text)
			}
		})
	}
}

func TestAskToolTimeoutDoesNotLeakTheWorker(t *testing.T) {
	const calls = 8
	const budget = 25 * time.Millisecond

	var workers sync.WaitGroup
	workers.Add(calls)
	before := runtime.NumGoroutine()

	tool := NewAskTool(AskToolOptions{
		DefaultTimeout: budget,
		MaxTimeout:     budget,
		Ask: func(ctx context.Context, _ string) (string, error) {
			<-ctx.Done()
			workers.Done()
			return "", ctx.Err()
		},
	})
	for index := 0; index < calls; index++ {
		result, err := tool.Call(context.Background(), map[string]any{"prompt": "wait"})
		if err != nil {
			t.Fatalf("call %d: %v", index, err)
		}
		if !result.IsError {
			t.Fatalf("call %d should have timed out: %+v", index, result)
		}
	}

	finished := make(chan struct{})
	go func() {
		workers.Wait()
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("the waiting goroutines did not exit after their contexts were cancelled")
	}

	// The direct wait above is the real assertion. The process-wide count is
	// a second, noisy check: let the runtime retire the workers first.
	deadline := time.Now().Add(2 * time.Second)
	for {
		after := runtime.NumGoroutine()
		if after <= before+1 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("goroutines grew from %d to %d after %d timed-out calls", before, after, calls)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAskToolSchemaDeclaresTimeout(t *testing.T) {
	tool := NewAskTool(AskToolOptions{
		DefaultTimeout: 2 * time.Minute,
		MaxTimeout:     2 * time.Minute,
	})
	properties, ok := tool.InputSchema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("properties = %v", tool.InputSchema["properties"])
	}
	timeout, ok := properties["timeout_seconds"].(map[string]any)
	if !ok {
		t.Fatalf("timeout_seconds is not declared: %v", properties)
	}
	if timeout["type"] != "integer" {
		t.Fatalf("type = %v", timeout["type"])
	}
	description, _ := timeout["description"].(string)
	for _, want := range []string{"default", "maximum", "clamped"} {
		if !strings.Contains(description, want) {
			t.Fatalf("description %q should mention %q", description, want)
		}
	}
	required, _ := tool.InputSchema["required"].([]any)
	if len(required) != 1 || required[0] != "prompt" {
		t.Fatalf("required = %v", required)
	}
}

func TestAskToolRecoversFromAPanic(t *testing.T) {
	tool := askTestTool(func(context.Context, string) (string, error) {
		panic("kaboom")
	})
	result, err := tool.Call(context.Background(), map[string]any{"prompt": "explode"})
	if err == nil || !strings.Contains(err.Error(), "kaboom") {
		t.Fatalf("a panic in the run goroutine must become an error, got result=%+v err=%v", result, err)
	}
}
