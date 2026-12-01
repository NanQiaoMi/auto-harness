package executor

import (
	"errors"
	"runtime"
	"strings"
	"testing"
)

// fakeLook returns the given paths as available.
func fakeLook(available ...string) func(string) (string, error) {
	return func(name string) (string, error) {
		for _, candidate := range available {
			if candidate == name {
				return "/usr/bin/" + name, nil
			}
		}
		return "", errors.New(name + ": not found")
	}
}

func TestShellForUnix(t *testing.T) {
	shell, err := ShellFor("linux", "", fakeLook("bash", "sh"))
	if err != nil {
		t.Fatalf("shell: %v", err)
	}
	if !strings.HasSuffix(shell.Path, "bash") || len(shell.Args) != 1 || shell.Args[0] != "-c" {
		t.Fatalf("shell = %+v", shell)
	}
	if argv := shell.Command("echo hi"); argv[len(argv)-1] != "echo hi" || argv[len(argv)-2] != "-c" {
		t.Fatalf("argv = %v", argv)
	}

	// Without bash, sh is the fallback.
	shell, err = ShellFor("darwin", "", fakeLook("sh"))
	if err != nil {
		t.Fatalf("shell: %v", err)
	}
	if !strings.HasSuffix(shell.Path, "sh") {
		t.Fatalf("shell = %+v", shell)
	}

	// Neither present is an error, not a silent no-op.
	if _, err := ShellFor("linux", "", fakeLook()); err == nil {
		t.Fatal("a machine with no shell must fail loudly")
	}
}

func TestShellForWindows(t *testing.T) {
	shell, err := ShellFor("windows", "", fakeLook("cmd.exe"))
	if err != nil {
		t.Fatalf("shell: %v", err)
	}
	if !strings.HasSuffix(shell.Path, "cmd.exe") || len(shell.Args) != 1 || shell.Args[0] != "/C" {
		t.Fatalf("shell = %+v", shell)
	}
	if _, err := ShellFor("windows", "", fakeLook("bash")); err == nil {
		t.Fatal("Windows without cmd.exe must fail with a hint")
	}
}

func TestShellOverride(t *testing.T) {
	// An absolute override wins on every platform.
	shell, err := ShellFor("windows", "/opt/homebrew/bin/bash", fakeLook())
	if err != nil {
		t.Fatalf("shell: %v", err)
	}
	if shell.Path != "/opt/homebrew/bin/bash" || shell.Args[0] != "-c" {
		t.Fatalf("shell = %+v", shell)
	}
	// A cmd.exe override gets /C, not -c.
	shell, err = ShellFor("linux", "C:/Windows/System32/cmd.exe", fakeLook())
	if err != nil {
		t.Fatalf("shell: %v", err)
	}
	if shell.Args[0] != "/C" {
		t.Fatalf("shell = %+v", shell)
	}
}

// TestLocalShellResolvesOnThisMachine keeps the default path honest: whatever
// runs the tests can also run a command.
func TestLocalShellResolvesOnThisMachine(t *testing.T) {
	if runtime.GOOS == "windows" && runtime.GOOS != "windows" {
		t.Skip("unreachable")
	}
	shell, err := localShell()
	if err != nil {
		t.Fatalf("local shell: %v", err)
	}
	if shell.Path == "" || len(shell.Args) == 0 {
		t.Fatalf("shell = %+v", shell)
	}
}
