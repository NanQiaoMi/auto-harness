//go:build (!unix && !windows) || aix || solaris

package audit

// lockSupported reports whether appends are serialized across processes.
//
// It is false here on purpose. This file covers the platforms the standard
// library leaves without a usable lock: js/wasm and plan9 have no file locks
// at all, and Solaris and AIX have fcntl locks but no syscall.Flock in the Go
// syscall package (checked by cross-compiling syscall.Flock for every unix
// GOOS). Cross-process serialization is therefore absent, not emulated: two
// processes appending to the same log can still produce duplicate sequence
// numbers and a broken chain there. Open still verifies the chain and refuses
// to append to a broken one, so the failure stays visible instead of silent.
const lockSupported = false

// fileLock is the no-op stand-in, so the logger keeps one code path on every
// platform.
type fileLock struct{}

// openFileLock returns a lock that does nothing.
func openFileLock(path string) (*fileLock, error) {
	return &fileLock{}, nil
}

func (l *fileLock) lock() error { return nil }

func (l *fileLock) unlock() error { return nil }

func (l *fileLock) close() error { return nil }
