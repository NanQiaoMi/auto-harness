//go:build unix && !aix && !solaris

package audit

import (
	"fmt"
	"os"
	"syscall"
)

// lockSupported reports whether appends are serialized across processes. It
// is a constant so the tests can skip the property instead of asserting a
// guarantee the platform does not provide.
const lockSupported = true

// fileLock is an exclusive advisory lock on a dedicated lock file. Every
// process that appends to a log takes it for the whole read-tail / rotate /
// write / fsync sequence.
//
// The lock lives in its own file next to the log rather than on the log
// itself. Rotation renames the active file, so a lock held on that inode
// would stop covering the path the next process locks: the second writer
// would lock the renamed generation and append to a file that is no longer
// the active one. The lock file is never renamed, pruned or truncated, so it
// gives the whole log one stable inode to contend on.
type fileLock struct {
	file *os.File
	path string
}

// openFileLock creates the lock file if needed and returns its descriptor.
// The descriptor is kept for the logger's lifetime; the flock is taken and
// released around each append.
func openFileLock(path string) (*fileLock, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}
	return &fileLock{file: file, path: path}, nil
}

// lock blocks until no other process holds the append lock. flock belongs to
// the open file description, so two loggers in one process contend exactly
// like two processes do.
func (l *fileLock) lock() error {
	for {
		err := syscall.Flock(int(l.file.Fd()), syscall.LOCK_EX)
		switch {
		case err == nil:
			return nil
		case err == syscall.EINTR:
			// A signal interrupted the wait; the lock was not taken.
			continue
		default:
			return fmt.Errorf("flock %s: %w", l.path, err)
		}
	}
}

// unlock releases the lock. The kernel drops it when the descriptor closes as
// well, so a failed unlock cannot leave the log wedged.
func (l *fileLock) unlock() error {
	if err := syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN); err != nil {
		return fmt.Errorf("flock %s: %w", l.path, err)
	}
	return nil
}

// close releases the descriptor, and with it any lock still held.
func (l *fileLock) close() error {
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}
