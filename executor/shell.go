package executor

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// Shell is how a command string becomes a process on this platform.
//
// The harness's command contract is "a string, run by a shell". On Unix that is
// bash or sh with -c; on Windows it is cmd.exe with /C. Keeping the choice in
// one place means the executor, the verification loop and the sandbox all ask
// the same question, and a Windows port has one function to teach instead of
// five.
type Shell struct {
	// Path is the shell executable.
	Path string
	// Args are the flags that precede the command string.
	Args []string
}

// Command returns the argv for one command string.
func (s Shell) Command(command string) []string {
	argv := make([]string, 0, len(s.Args)+1)
	argv = append(argv, s.Args...)
	return append(argv, command)
}

// ShellFor picks the shell for a platform.
//
// HARNESS_SHELL overrides everything: an absolute path to a shell (it gets -c
// unless it looks like cmd.exe, which gets /C). A user on a platform the
// default does not fit deserves a way out that is not "edit the source".
func ShellFor(goos, override string, lookPath func(string) (string, error)) (Shell, error) {
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	if goos == "" {
		goos = runtime.GOOS
	}
	if path := strings.TrimSpace(override); path != "" {
		name := strings.ToLower(path)
		if strings.HasSuffix(name, "cmd.exe") {
			return Shell{Path: path, Args: []string{"/C"}}, nil
		}
		return Shell{Path: path, Args: []string{"-c"}}, nil
	}
	if goos == "windows" {
		for _, candidate := range []string{"cmd.exe", "cmd"} {
			if path, err := lookPath(candidate); err == nil {
				return Shell{Path: path, Args: []string{"/C"}}, nil
			}
		}
		return Shell{}, fmt.Errorf("executor: no cmd.exe found on PATH; set HARNESS_SHELL to a shell that accepts /C or -c")
	}
	for _, candidate := range []string{"bash", "sh"} {
		if path, err := lookPath(candidate); err == nil {
			return Shell{Path: path, Args: []string{"-c"}}, nil
		}
	}
	return Shell{}, fmt.Errorf("executor: neither bash nor sh found on PATH; set HARNESS_SHELL")
}

// localShell resolves the shell for this machine, once.
//
// A resolution failure is reported at the first use rather than at startup: a
// run that never runs a command should still start.
func localShell() (Shell, error) {
	return ShellFor(runtime.GOOS, shellOverride(), exec.LookPath)
}

// shellOverride reads HARNESS_SHELL.
func shellOverride() string {
	return os.Getenv("HARNESS_SHELL")
}
