package tools

import (
	"runtime"
	"testing"
)

// requirePOSIXShell skips a test that stands in for an external tool with a
// #!/bin/sh script. The fake has to be executed, and Windows runs commands
// through cmd.exe, so no shell can run it there: the tool is reported
// missing and the test would assert against the "install poppler/ripgrep"
// error path instead of the behaviour it is about.
//
// The skip is Windows-only on purpose. On macOS and Linux the fake script
// works whether or not the real tool is installed, so skipping these tests
// elsewhere would drop coverage that currently passes.
func requirePOSIXShell(t *testing.T, tool string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skipf("needs a POSIX shell to run the fake %s; Windows runs commands through cmd.exe", tool)
	}
}

// requirePOSIXSyntax skips a test whose command is POSIX shell syntax
// (`a; b`, `for … do … done`, `$(…)`). Windows runs commands through
// cmd.exe, which reads `echo up; sleep 30` as one echo, so the test would
// assert against a command that never ran. Windows-only, for the same
// reason as requirePOSIXShell.
func requirePOSIXSyntax(t *testing.T, command string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skipf("the command %q is POSIX shell syntax; Windows runs commands through cmd.exe", command)
	}
}
