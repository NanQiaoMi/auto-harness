//go:build !windows

package executor

import (
	"fmt"
	"os"
	"path/filepath"
)

// sshMultiplexSupported reports whether OpenSSH connection multiplexing can
// work on this platform. Unix OpenSSH has it; see the windows file for the
// other answer.
func sshMultiplexSupported() bool { return true }

// newSSHControlDir creates a private directory that holds one executor's
// multiplexing socket.
//
// The directory name carries the process id and a random suffix from
// os.MkdirTemp, so two executors — or two harness processes on one machine —
// never share a master. Candidates are tried in order because the socket
// path has to stay short: a Unices domain socket address is a fixed-size
// buffer, and a long $TMPDIR (the per-user /var/folders path on macOS, for
// example) can push the path over the limit.
func newSSHControlDir() (string, error) {
	prefix := fmt.Sprintf("ah-ssh-%d-", os.Getpid())
	var bases []string
	if runtimeDir := os.Getenv("XDG_RUNTIME_DIR"); filepath.IsAbs(runtimeDir) {
		bases = append(bases, runtimeDir)
	}
	if tmp := os.TempDir(); tmp != "" {
		bases = append(bases, tmp)
	}
	bases = append(bases, "/tmp")

	var lastErr error
	for _, base := range bases {
		dir, err := os.MkdirTemp(base, prefix)
		if err != nil {
			lastErr = err
			continue
		}
		// os.MkdirTemp creates the directory 0700: only this user can
		// speak to the master socket.
		socket := filepath.Join(dir, sshControlSocket)
		if len(socket) > maxControlSocketPath {
			_ = os.RemoveAll(dir)
			lastErr = fmt.Errorf("executor: ssh control path %s is too long", socket)
			continue
		}
		return dir, nil
	}
	return "", lastErr
}
