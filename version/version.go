// Package version is the single source of truth for the harness version.
//
// Zero dependencies on purpose: every package that advertises a version
// (the CLI, the LLM User-Agent, telemetry and both MCP sides) imports this
// one, so a release changes the number in exactly one place.
//
// The value is a variable rather than a constant because constants cannot be
// overwritten at link time. Release builds inject the tagged value with
//
//	-ldflags "-X github.com/NanQiaoMi/auto-harness/version.Version=v0.3.0"
//
// and every consumer picks it up at init time.
package version

// Version is the harness version. It is overwritten by the linker for a
// release build; the source value is the development default.
var Version = "0.3.0"
