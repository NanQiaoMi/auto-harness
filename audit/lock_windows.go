//go:build windows

package audit

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

// The Win32 locking API is reached through kernel32.dll, so the package stays
// free of cgo and of golang.org/x/sys, the same way tui/term_windows.go
// reaches the console API.
var (
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	procLockFileEx   = kernel32.NewProc("LockFileEx")
	procUnlockFileEx = kernel32.NewProc("UnlockFileEx")
)

const (
	// lockfileExclusiveLock asks for a write lock. Without
	// lockfileFailImmediately the call waits until the range is free, which
	// is what a blocking append needs.
	lockfileExclusiveLock = 0x00000002
	// Locking bytes 0..2^64-1 covers every size the log can reach: byte
	// range locks are absolute offsets, not "rest of file".
	lockWholeFileLow  = 0xFFFFFFFF
	lockWholeFileHigh = 0xFFFFFFFF
)

// lockSupported reports whether appends are serialized across processes.
const lockSupported = true

// fileLock is an exclusive lock on the log's dedicated lock file. See
// lock_unix.go for why the lock lives beside the log instead of on it.
//
// overlapped is a field rather than a local so the pointer handed to the
// kernel stays valid (and does not move) while a blocking LockFileEx waits;
// the logger's mutex serializes the calls that share it.
type fileLock struct {
	file       *os.File
	path       string
	overlapped syscall.Overlapped
}

// openFileLock creates the lock file if needed and returns its descriptor.
func openFileLock(path string) (*fileLock, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}
	return &fileLock{file: file, path: path}, nil
}

// lock blocks until no other process holds the append lock.
func (l *fileLock) lock() error {
	l.overlapped = syscall.Overlapped{}
	ok, _, err := procLockFileEx.Call(
		l.file.Fd(),
		lockfileExclusiveLock,
		0,
		lockWholeFileLow,
		lockWholeFileHigh,
		uintptr(unsafe.Pointer(&l.overlapped)),
	)
	if ok == 0 {
		return fmt.Errorf("LockFileEx %s: %w", l.path, err)
	}
	return nil
}

// unlock releases the lock. The kernel drops it when the handle closes too.
func (l *fileLock) unlock() error {
	ok, _, err := procUnlockFileEx.Call(
		l.file.Fd(),
		0,
		lockWholeFileLow,
		lockWholeFileHigh,
		uintptr(unsafe.Pointer(&l.overlapped)),
	)
	if ok == 0 {
		return fmt.Errorf("UnlockFileEx %s: %w", l.path, err)
	}
	return nil
}

// close releases the handle, and with it any lock still held.
func (l *fileLock) close() error {
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}
