//go:build windows

package executor

import (
	"strings"
	"testing"
)

// TestSSHMultiplexUnavailableOnWindows records the platform limit honestly:
// Windows OpenSSH has no ControlMaster, so the executor reports no support,
// refuses an explicit request for it, and emits no control options.
//
// This file only builds on windows; the checks compile via
// `GOOS=windows go vet ./executor/` but are not executed on this host.
func TestSSHMultiplexUnavailableOnWindows(t *testing.T) {
	if sshMultiplexSupported() {
		t.Fatal("windows OpenSSH does not implement ControlMaster/ControlPath")
	}
	if _, err := newSSHControlDir(); err == nil {
		t.Fatal("a control directory must not be offered where the socket cannot exist")
	}

	enabled := true
	explicit := Config{Backend: BackendSSH, SSHHost: "u@h", SSHMultiplex: &enabled}.Normalize()
	if _, err := newSSH(explicit, t.TempDir()); err == nil || !strings.Contains(err.Error(), "multiplex") {
		t.Fatalf("an explicit multiplex request must fail: %v", err)
	}

	sshExecutor := &SSH{cfg: explicit, remoteRoot: "/tmp/x"}
	options := strings.Join(sshExecutor.sshOptions(), " ")
	for _, forbidden := range []string{"ControlMaster", "ControlPath", "ControlPersist"} {
		if strings.Contains(options, forbidden) {
			t.Fatalf("options %q must not claim multiplexing support", options)
		}
	}
}
