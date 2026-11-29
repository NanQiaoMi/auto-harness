package llm

import (
	"testing"
	"time"
)

func TestHealthThresholdAndCooldown(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	health := NewHealth()
	health.SetClock(func() time.Time { return now })
	health.SetThreshold(2)
	health.SetCooldown(time.Minute)

	if !health.Available("m") {
		t.Fatal("a new model must be available")
	}
	health.Failure("m")
	if !health.Available("m") {
		t.Fatal("one failure must not cool the model down")
	}
	if health.Failures("m") != 1 {
		t.Fatalf("failures = %d, want 1", health.Failures("m"))
	}
	health.Failure("m")
	if health.Available("m") {
		t.Fatal("the second consecutive failure must start a cooldown")
	}

	now = now.Add(31 * time.Second)
	if health.Available("m") {
		t.Fatal("the model must stay unavailable during the cooldown")
	}
	now = now.Add(30 * time.Second)
	if !health.Available("m") {
		t.Fatal("the model must be available again after the cooldown")
	}

	health.Success("m")
	if health.Failures("m") != 0 {
		t.Fatalf("success left %d failures", health.Failures("m"))
	}
}

func TestHealthSuccessAndReset(t *testing.T) {
	health := NewHealth()
	health.SetThreshold(1)
	health.SetCooldown(time.Minute)
	health.Failure("m")
	if health.Available("m") {
		t.Fatal("threshold 1 must cool immediately")
	}
	health.Success("m")
	if !health.Available("m") {
		t.Fatal("success must clear the cooldown")
	}
	health.Failure("m")
	if health.Available("m") {
		t.Fatal("a failure after success must cool again")
	}
	health.Reset()
	if !health.Available("m") {
		t.Fatal("Reset must clear every model")
	}
}

func TestHealthNilIsSafe(t *testing.T) {
	var health *Health
	if !health.Available("m") {
		t.Fatal("a nil tracker must report every model available")
	}
	health.Failure("m")
	health.Success("m")
	health.Reset()
	if health.Failures("m") != 0 {
		t.Fatal("a nil tracker has no failures")
	}
}

func TestCatalogDeclaredCapabilities(t *testing.T) {
	no := false
	yes := true
	if (Model{}).SupportsTools() == false {
		t.Fatal("undeclared tools must be treated as supported")
	}
	if (Model{}).SupportsStructuredOutput() == false {
		t.Fatal("undeclared structured output must be treated as supported")
	}
	if (Model{Tools: &no}).SupportsTools() {
		t.Fatal("an explicit false must be respected")
	}
	if !(Model{Tools: &yes}).SupportsTools() {
		t.Fatal("an explicit true must be respected")
	}
	if (Model{StructuredOutput: &no}).SupportsStructuredOutput() {
		t.Fatal("an explicit false must be respected for structured output")
	}
}

func TestParseCatalogKeepsUndeclaredToolsDistinct(t *testing.T) {
	body := []byte(`{"data":[
		{"id":"declared","capabilities":{"tools":{"supported":false}}},
		{"id":"undeclared"}
	]}`)
	models, err := ParseCatalog(body)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]Model{}
	for _, m := range models {
		byID[m.ID] = m
	}
	if byID["declared"].Tools == nil || byID["declared"].SupportsTools() {
		t.Fatalf("declared tools = %+v", byID["declared"].Tools)
	}
	if byID["undeclared"].Tools != nil || !byID["undeclared"].SupportsTools() {
		t.Fatalf("undeclared tools = %+v", byID["undeclared"].Tools)
	}
}
