package runtime

import (
	"context"
	"fmt"
	"os"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/envprobe"
	"github.com/NanQiaoMi/auto-harness/executor"
	"github.com/NanQiaoMi/auto-harness/sandbox"
)

// environmentSetup carries the environment probe for one run.
//
// The report is taken once, before the agent is built, and reused: the
// doctor command and `harness env` probe on demand, but a run only needs
// the answer that goes into its system prompt. Probing once also makes the
// block stable across turns, which is what keeps the prompt-cache prefix
// from moving.
type environmentSetup struct {
	report envprobe.Report
}

// loadEnvironment probes the machine with the fast probe and describes where
// commands will run.
func loadEnvironment(ctx context.Context, cfg *config.Config, workdir string, exec executor.Executor) *environmentSetup {
	setup := loadEnvironmentWith(ctx, cfg, workdir, func(dir string) envprobe.Options {
		opts := envprobe.FastOptions(dir)
		if exec != nil {
			caps := executor.CapabilitiesOf(exec)
			workspace := exec.Workspace()
			opts.Executor = func() (envprobe.ExecutorInfo, bool) {
				return envprobe.ExecutorInfo{
					Backend:   caps.Backend,
					Workspace: workspace,
					Shell:     caps.Shell,
					Argv:      caps.Argv,
					Files:     caps.Files,
					Processes: caps.Processes,
					Network:   caps.Network,
				}, true
			}
		}
		return opts
	})
	return setup
}

// loadEnvironmentWith takes the probe constructor so a test can describe a
// machine instead of inheriting the one running the test.
func loadEnvironmentWith(ctx context.Context, cfg *config.Config, workdir string, options func(string) envprobe.Options) *environmentSetup {
	if err := cfg.Environment.Validate(); err != nil {
		fmt.Fprintf(os.Stderr, "[warn] environment: %v\n", err)
		return &environmentSetup{}
	}
	if !cfg.Environment.PromptEnabled() {
		return &environmentSetup{}
	}
	opts := options(workdir)
	opts.Timeout = cfg.Environment.ProbeTimeout()
	opts.Sandbox = sandbox.BackendName
	return &environmentSetup{report: envprobe.Probe(ctx, opts)}
}

// promptBlock is the system-prompt chunk, or empty when the probe was
// disabled or produced nothing.
func (e *environmentSetup) promptBlock() string {
	if e == nil {
		return ""
	}
	block := e.report.PromptBlock()
	if block == "" {
		return ""
	}
	return "\n\n" + block
}

// Report exposes the probe for commands that want to print it.
func (e *environmentSetup) Report() envprobe.Report {
	if e == nil {
		return envprobe.Report{}
	}
	return e.report
}
