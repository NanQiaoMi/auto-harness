// Package verify runs a project's checks after the agent changes the
// workspace and feeds bounded failures back into the run.
//
// It is a kernel feature rather than an extension: the evidence has to
// reach the model before the agent can settle, and a model that could
// disable its own verifier would defeat the point. The trust boundary
// is the configuration, not the model: commands come from config.json
// or a trusted agent profile, never from tool arguments.
package verify

import (
	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/envprobe"
)

// Detect picks the checks for a project. It returns at most one
// ecosystem's commands, in the probe's priority order, so a repository
// that has both a go.mod and a Makefile wrapping `go test` does not run the
// same suite twice.
//
// A nil result means no supported project was found; the caller decides
// whether that is a skip or a configuration error.
//
// The detection itself lives in envprobe: the same answer feeds
// `harness env`, `harness doctor`, a pack's requirements and the system
// prompt, so a verifier that guessed differently from the rest of the
// harness would run a command the model was never told about.
func Detect(workdir string) []config.VerificationCommand {
	for _, ecosystem := range envprobe.EcosystemsIn(workdir) {
		if ecosystem.TestCommand == "" {
			// Present but not runnable (a package.json without a test
			// script): fall through to the next ecosystem.
			continue
		}
		return []config.VerificationCommand{{
			Name:           checkName(ecosystem),
			Command:        ecosystem.TestCommand,
			TimeoutSeconds: config.DefaultVerificationTimeoutSeconds,
		}}
	}
	return nil
}

// checkName is the human label shown in verification events and reports.
func checkName(ecosystem envprobe.Ecosystem) string {
	switch ecosystem.Name {
	case envprobe.EcosystemGo:
		return "go test"
	case envprobe.EcosystemNode:
		if ecosystem.PackageManager != "" {
			return ecosystem.PackageManager + " test"
		}
		return "npm test"
	case envprobe.EcosystemPython:
		return "pytest"
	case envprobe.EcosystemMake:
		return "make test"
	}
	return ecosystem.Name + " test"
}
