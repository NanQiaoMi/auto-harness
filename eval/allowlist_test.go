package eval

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/config"
)

func TestIsolatedConfigCarriesModelAllowlist(t *testing.T) {
	data, err := isolatedConfigJSON(false, []string{"deepseek-v4.1-flash"})
	if err != nil {
		t.Fatal(err)
	}
	var cfg config.Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.ModelAllowlist) != 1 || cfg.ModelAllowlist[0] != "deepseek-v4.1-flash" {
		t.Fatalf("child allowlist = %v", cfg.ModelAllowlist)
	}

	// No allowlist configured: the child config must not grow a key, so
	// an unconfigured deployment keeps its old child behavior.
	data, err = isolatedConfigJSON(false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "model_allowlist") {
		t.Fatalf("child config gained an empty allowlist key: %s", data)
	}
}

func TestJudgeCheckRefusesModelOutsideAllowlist(t *testing.T) {
	check := Check{Type: "judge", Rubric: "the answer is correct"}
	result := runJudgeCheck(context.Background(), Task{Model: "gpt-6-luna"}, check,
		"the answer", "", []string{"deepseek-v4.1-flash"})
	if result.Passed {
		t.Fatal("a forbidden judge model was accepted")
	}
	if !strings.Contains(result.Detail, "not in the allowlist") {
		t.Fatalf("detail = %q", result.Detail)
	}
}

func TestJudgeCheckAllowsListedModelWithoutCallingIt(t *testing.T) {
	// A listed model passes the membership check; without a credential
	// the provider cannot be built, which is where this test stops. It
	// never sends a request.
	check := Check{Type: "judge", Rubric: "the answer is correct"}
	t.Setenv("OPENAI_API_KEY", "")
	result := runJudgeCheck(context.Background(), Task{Model: "deepseek-v4.1-flash"}, check,
		"the answer", "", []string{"deepseek-v4.1-flash"})
	if strings.Contains(result.Detail, "not in the allowlist") {
		t.Fatalf("a listed model was refused: %s", result.Detail)
	}
}
