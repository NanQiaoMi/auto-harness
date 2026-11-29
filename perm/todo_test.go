package perm

import "testing"

func TestBuiltinAllowsTodo(t *testing.T) {
	decision, rule := Builtin().Evaluate(Call{Tool: "todo"})
	if decision != DecisionAllow {
		t.Fatalf("todo decision = %q, want allow", decision)
	}
	if rule == nil || rule.Name != "task plan" {
		t.Fatalf("matching rule = %+v", rule)
	}
}
