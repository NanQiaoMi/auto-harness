package main

import (
	"context"
	"fmt"
	"os"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/eval"
	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/version"
)

type evalSuiteFlags struct {
	Dir           string
	Report        string
	Markdown      string
	Parallel      int
	Repeats       int
	Filter        string
	Keep          bool
	UseUserConfig bool
	Verify        bool
	// Traces is the -traces value: failed (default), all or none.
	Traces    string
	ExtraArgs []string
}

// runEvalSuite runs an eval suite and returns a process exit code.
//
// The child runs are the same harness binary, so an eval exercises the
// real CLI path rather than a test-only assembly. Each child gets an
// isolated config that allows tools but keeps the built-in deny rules.
func runEvalSuite(cfg *config.Config, flags evalSuiteFlags) (int, error) {
	judgeModel := ""
	if cfg != nil {
		judgeModel = cfg.Routing.Utility()
	}
	traceMode, err := eval.ParseTraceMode(flags.Traces)
	if err != nil {
		return 1, err
	}
	report, err := eval.RunSuite(context.Background(), eval.Options{
		TraceMode:      traceMode,
		Dir:            flags.Dir,
		ReportPath:     flags.Report,
		MarkdownPath:   flags.Markdown,
		Parallel:       flags.Parallel,
		Repeats:        flags.Repeats,
		Filter:         flags.Filter,
		KeepWorkspace:  flags.Keep,
		HarnessVersion: version.Version,
		ExtraArgs:      flags.ExtraArgs,
		Env:            providerEnv(cfg),
		UseUserConfig:  flags.UseUserConfig,
		Verify:         flags.Verify,
		JudgeModel:     judgeModel,
		// The deployment's model allowlist travels into the suite: it
		// bounds the judge and is written into each child's isolated
		// config, so an eval cannot call a forbidden model.
		ModelAllowlist: modelAllowlistFor(cfg),
		Out:            os.Stderr,
	})
	if err != nil {
		return 1, err
	}
	cost := ""
	if report.Summary.CostKnownRuns > 0 {
		cost = fmt.Sprintf(", estimated $%.4f", report.Summary.TotalCostUSD)
	}
	fmt.Fprintf(os.Stderr, "[eval] %d/%d passed (%.0f%%)%s; report: %s\n",
		report.Summary.Passed, report.Summary.Runs, report.Summary.PassRate*100, cost, flags.Report)
	if report.Summary.Failed > 0 {
		return 1, nil
	}
	return 0, nil
}

// modelAllowlistFor returns the deployment's model allowlist, or nil
// when the configuration sets none (the historical behavior: no
// restriction).
func modelAllowlistFor(cfg *config.Config) []string {
	if cfg == nil {
		return nil
	}
	return cfg.NormalizedModelAllowlist()
}

// providerEnv carries the configured credential and endpoint to child
// runs. The parent's isolated config does not include them, and a
// gateway key is often set only in the config file.
func providerEnv(cfg *config.Config) []string {
	if cfg == nil {
		return nil
	}
	protocol := cfg.Provider
	if protocol == "" {
		protocol = llm.GuessProvider(cfg.Model)
	}
	var env []string
	if cfg.APIKey != "" {
		switch protocol {
		case "anthropic":
			env = append(env, "ANTHROPIC_API_KEY="+cfg.APIKey)
		case "gemini":
			env = append(env, "GEMINI_API_KEY="+cfg.APIKey)
		default:
			env = append(env, "OPENAI_API_KEY="+cfg.APIKey)
		}
	}
	if cfg.BaseURL != "" {
		switch protocol {
		case "anthropic":
			env = append(env, "ANTHROPIC_BASE_URL="+cfg.BaseURL)
		case "gemini":
			env = append(env, "GEMINI_BASE_URL="+cfg.BaseURL)
		default:
			env = append(env, "OPENAI_BASE_URL="+cfg.BaseURL)
		}
	}
	return env
}
