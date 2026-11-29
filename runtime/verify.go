package runtime

import (
	"fmt"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/tools"
	"github.com/NanQiaoMi/auto-harness/verify"
)

// verifySetup owns the verification loop for one runtime.
type verifySetup struct {
	verifier *verify.Verifier
}

// loadVerification resolves the configured checks against the project
// and installs the loop. A configuration that auto-detects nothing
// returns no setup and no error: that is a skip, not a failed run.
func loadVerification(cfg *config.Config, workdir string, bus *ext.Bus, registry *tools.Registry,
	runner tools.SandboxRunner, logf func(format string, args ...any)) (*verifySetup, error) {
	if cfg == nil || cfg.Verification == nil {
		return nil, nil
	}
	verifier, err := verify.New(verify.Options{
		Config:   cfg.Verification,
		Workdir:  workdir,
		Registry: registry,
		Bus:      bus,
		Runner:   runner,
		Logf:     logf,
	})
	if err != nil {
		return nil, fmt.Errorf("verification: %w", err)
	}
	if verifier == nil {
		return nil, nil
	}
	verifier.Install()
	return &verifySetup{verifier: verifier}, nil
}

// Close removes the verifier's hooks.
func (s *verifySetup) Close() {
	if s == nil || s.verifier == nil {
		return
	}
	s.verifier.Close()
}
