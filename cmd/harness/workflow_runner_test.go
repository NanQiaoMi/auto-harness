package main

import (
	"context"
	"errors"
	"testing"

	harnessruntime "github.com/NanQiaoMi/auto-harness/runtime"
)

// TestWorkflowRunnerCachesProfileRuntimes proves a role's runtime is built once
// and reused, and that the default profile uses the runner's own runtime.
func TestWorkflowRunnerCachesProfileRuntimes(t *testing.T) {
	built := 0
	runner := newWorkflowRunner(nil, t.TempDir(), harnessruntime.Options{Quiet: true})
	runner.build = func(ctx context.Context, opts harnessruntime.Options) (*harnessruntime.Runtime, error) {
		built++
		if opts.Profile != "checker" {
			t.Fatalf("built with profile %q", opts.Profile)
		}
		return &harnessruntime.Runtime{Workdir: opts.Workdir}, nil
	}
	first, err := runner.runtimeFor(context.Background(), "checker")
	if err != nil {
		t.Fatalf("runtimeFor: %v", err)
	}
	second, err := runner.runtimeFor(context.Background(), "checker")
	if err != nil {
		t.Fatalf("runtimeFor: %v", err)
	}
	if built != 1 || first != second {
		t.Fatalf("built = %d, first == second: %v", built, first == second)
	}
	// The empty profile is the runner's own runtime.
	defaultRT, err := runner.runtimeFor(context.Background(), " ")
	if err != nil {
		t.Fatalf("runtimeFor: %v", err)
	}
	if defaultRT != nil || built != 1 {
		t.Fatalf("defaultRT = %v built = %d", defaultRT, built)
	}
	if err := runner.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if len(runner.profiles) != 0 {
		t.Fatalf("profiles = %v", runner.profiles)
	}
}

// TestWorkflowRunnerReportsBuildFailures keeps a broken role a clear error.
func TestWorkflowRunnerReportsBuildFailures(t *testing.T) {
	runner := newWorkflowRunner(nil, t.TempDir(), harnessruntime.Options{})
	runner.build = func(ctx context.Context, opts harnessruntime.Options) (*harnessruntime.Runtime, error) {
		return nil, errors.New("no such profile")
	}
	if _, err := runner.runtimeFor(context.Background(), "checker"); err == nil {
		t.Fatal("a build failure must be reported")
	} else if got := err.Error(); got == "" || !contains(got, "checker") {
		t.Fatalf("err = %v", err)
	}
}

// contains is a tiny helper so the test does not import strings for one call.
func contains(haystack, needle string) bool {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}
