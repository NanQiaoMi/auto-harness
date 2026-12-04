//go:build !windows

package audit

import "os"

// openAppend opens path for appending, creating it if needed. POSIX lets a
// file be renamed or removed while other processes hold it open, so the
// standard open is enough here; open_windows.go explains what Windows needs.
func openAppend(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
}

// openRead opens path for reading.
func openRead(path string) (*os.File, error) {
	return os.Open(path)
}
