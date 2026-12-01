//go:build windows

package executor

import "fmt"

// sshMultiplexSupported reports whether OpenSSH connection multiplexing can
// work on this platform.
//
// It cannot. The OpenSSH client that ships with Windows — and the one in Git
// for Windows — does not implement ControlMaster/ControlPath: it accepts the
// options but opens a fresh connection per invocation, and the control socket
// is a Unix domain socket. Reporting false keeps the executor from pretending
// a feature is on when the transport ignores it.
func sshMultiplexSupported() bool { return false }

// newSSHControlDir reports why multiplexing is unavailable.
func newSSHControlDir() (string, error) {
	return "", fmt.Errorf("executor: ssh multiplexing is not supported on windows")
}
