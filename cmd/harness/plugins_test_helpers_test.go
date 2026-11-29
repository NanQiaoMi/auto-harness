package main

import "testing"

// isolateHome points HOME at a temporary directory, so the CLI's plugin
// tests read and write only their own state.
func isolateHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("HARNESS_PLUGIN_TRUST_FILE", "")
	return home
}
