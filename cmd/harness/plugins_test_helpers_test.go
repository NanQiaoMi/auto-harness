package main

import "testing"

// isolateHome points the home directory at a temporary directory, so the CLI's plugin
// tests read and write only their own state.
func isolateHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	// os.UserHomeDir reads USERPROFILE on Windows, not HOME.
	t.Setenv("USERPROFILE", home)
	t.Setenv("HARNESS_PLUGIN_TRUST_FILE", "")
	return home
}
