package workflow

// Templates are the built-in workflows a user can copy.
//
// They are definitions, not code: the point is that the shape (gate, retry,
// approval) is reusable while the prompts are meant to be edited.
func Templates() []Definition {
	return []Definition{
		{
			SchemaVersion: SchemaVersion,
			Name:          "plan-execute-verify",
			Description:   "Plan the work, implement it, then let the project's own tests decide whether it is done.",
			Steps: []Step{
				{
					ID:    "plan",
					Title: "Plan",
					Kind:  KindAgent,
					Prompt: "Read the repository and write a short numbered plan for the task. " +
						"Do not change any files yet.",
					TimeoutSeconds: 600,
				},
				{
					ID:             "implement",
					Title:          "Implement",
					Kind:           KindAgent,
					DependsOn:      []string{"plan"},
					Prompt:         "Execute the plan from the previous step. Keep the changes minimal and consistent with the codebase.",
					TimeoutSeconds: 1800,
				},
				{
					ID:             "verify",
					Title:          "Verify",
					Kind:           KindCommand,
					DependsOn:      []string{"implement"},
					Command:        "go test ./...",
					TimeoutSeconds: 600,
				},
			},
			Limits: Limits{MaxParallel: 1, TimeoutSeconds: 3600},
		},
		{
			SchemaVersion: SchemaVersion,
			Name:          "fix-until-green",
			Description:   "Diagnose a failing build or test suite, fix it, and prove it with the same command.",
			Steps: []Step{
				{
					ID:              "diagnose",
					Title:           "Diagnose the failure",
					Kind:            KindCommand,
					Command:         "go test ./...",
					ContinueOnError: true,
					TimeoutSeconds:  600,
				},
				{
					ID:             "fix",
					Title:          "Fix it",
					Kind:           KindAgent,
					DependsOn:      []string{"diagnose"},
					Prompt:         "The previous step's output is the failing test run. Find the root cause and fix it. Do not weaken the tests.",
					TimeoutSeconds: 1800,
				},
				{
					ID:             "prove",
					Title:          "Prove it",
					Kind:           KindCommand,
					DependsOn:      []string{"fix"},
					Command:        "go test ./...",
					TimeoutSeconds: 600,
				},
			},
			Limits: Limits{MaxParallel: 1, TimeoutSeconds: 3600},
		},
		{
			SchemaVersion: SchemaVersion,
			Name:          "review-and-ship",
			Description:   "Test the change, ask a human before shipping, then record what shipped.",
			Steps: []Step{
				{
					ID:             "check",
					Title:          "Check",
					Kind:           KindCommand,
					Command:        "go vet ./...",
					TimeoutSeconds: 300,
				},
				{
					ID:        "gate",
					Title:     "Ship it?",
					Kind:      KindApproval,
					DependsOn: []string{"check"},
					Message:   "The checks passed. Ship this change?",
				},
				{
					ID:             "record",
					Title:          "Record the release",
					Kind:           KindAgent,
					DependsOn:      []string{"gate"},
					Prompt:         "Write one paragraph for the changelog describing what changed and why. Do not invent details.",
					TimeoutSeconds: 300,
				},
			},
			Limits: Limits{MaxParallel: 1, TimeoutSeconds: 1800},
		},
	}
}

// Template finds a built-in definition by name.
func Template(name string) (Definition, bool) {
	for _, definition := range Templates() {
		if definition.Name == name {
			return definition, true
		}
	}
	return Definition{}, false
}
