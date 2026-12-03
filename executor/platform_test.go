package executor

import (
	"runtime"
	"testing"
)

// requirePOSIXShell skips a test whose fixture needs a POSIX shell.
//
// Two shapes hit this: the fake ssh and rsync CLIs are #!/bin/sh scripts
// that re-execute the test binary, and several local-backend tests run
// commands like `pwd`, `printf` or `echo …; exit 3`. Windows runs commands
// through cmd.exe and has no /bin/sh, so the fixture cannot be built or
// interpreted there, and the test would assert against the wrong failure.
func requirePOSIXShell(t *testing.T, what string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skipf("needs a POSIX shell: %s; Windows runs commands through cmd.exe", what)
	}
}
