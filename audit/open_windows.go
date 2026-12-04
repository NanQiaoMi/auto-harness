//go:build windows

package audit

import (
	"os"
	"syscall"
)

// Windows refuses to rename or delete a file while any handle to it is open,
// unless every such handle was opened with FILE_SHARE_DELETE. os.OpenFile
// shares only read and write, so another logger's handle on the active file
// (in this process or another one) made rotation fail with "The process cannot
// access the file because it is being used by another process", and a
// concurrent Verify or Tail could do the same.
//
// Every handle the package keeps or takes on a log file therefore shares
// delete as well as read and write. That restores what POSIX gives for free
// and what the rest of the logger already relies on: a rotation renames the
// active file out from under the other loggers' handles, and refreshLocked
// notices with os.SameFile and reopens. The append lock lives in its own file,
// which is never renamed, so it keeps the default sharing.
const shareAll = syscall.FILE_SHARE_READ | syscall.FILE_SHARE_WRITE | syscall.FILE_SHARE_DELETE

// fileWriteEA is FILE_WRITE_EA, which package syscall does not export.
const fileWriteEA = 0x00000010

// openAppend opens path for appending, creating it if needed.
//
// The access mask is the one syscall.Open uses for O_APPEND|O_WRONLY:
// FILE_APPEND_DATA without GENERIC_WRITE makes every write land at the end of
// the file, which is what O_APPEND means, and File.Sync keeps working as it
// did with os.OpenFile. Windows has no mode bits; the 0o600
// the other platforms use does not apply here (docs/security.md §7).
func openAppend(path string) (*os.File, error) {
	return openShared(path,
		syscall.FILE_APPEND_DATA|syscall.FILE_WRITE_ATTRIBUTES|fileWriteEA|syscall.STANDARD_RIGHTS_WRITE|syscall.SYNCHRONIZE,
		syscall.OPEN_ALWAYS)
}

// openRead opens path for reading.
func openRead(path string) (*os.File, error) {
	return openShared(path, syscall.GENERIC_READ, syscall.OPEN_EXISTING)
}

func openShared(path string, access, disposition uint32) (*os.File, error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	handle, err := syscall.CreateFile(name, access, shareAll, nil, disposition, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(handle), path), nil
}
