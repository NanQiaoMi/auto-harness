//go:build windows

package tui

import (
	"syscall"
	"unsafe"
)

// The Win32 console API is reached through kernel32.dll, so the package
// stays free of cgo and of golang.org/x/sys.
var (
	kernel32                       = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleScreenBufferInfo = kernel32.NewProc("GetConsoleScreenBufferInfo")
	procGetConsoleMode             = kernel32.NewProc("GetConsoleMode")
	procSetConsoleMode             = kernel32.NewProc("SetConsoleMode")
)

// Console input mode flags from consoleapi.h.
const (
	enableProcessedInput       = 0x0001
	enableLineInput            = 0x0002
	enableEchoInput            = 0x0004
	enableQuickEditMode        = 0x0040
	enableExtendedFlags        = 0x0080
	enableVirtualTerminalInput = 0x0200
)

// coord, smallRect and consoleScreenBufferInfo mirror their Win32
// counterparts. Only dwSize is read here, but the API writes the whole
// struct, so every field has to be present with the right layout.
type coord struct {
	x int16
	y int16
}

type smallRect struct {
	left   int16
	top    int16
	right  int16
	bottom int16
}

type consoleScreenBufferInfo struct {
	size              coord
	cursorPosition    coord
	attributes        uint16
	window            smallRect
	maximumWindowSize coord
}

// consoleHandle maps a Go file descriptor to the matching standard console
// handle. On Windows the file descriptor is not an OS handle: fd 0, 1 and 2
// have to go through GetStdHandle, which is what syscall.Stdin and friends
// are.
func consoleHandle(fd int) syscall.Handle {
	switch fd {
	case 1:
		return syscall.Stdout
	case 2:
		return syscall.Stderr
	default:
		return syscall.Stdin
	}
}

// terminalSize queries the console size.
//
// A redirected stdout has no console screen buffer, so the call fails and
// the caller keeps its 80x24 fallback.
func terminalSize(fd int) (int, int, error) {
	var info consoleScreenBufferInfo
	ok, _, err := procGetConsoleScreenBufferInfo.Call(
		uintptr(consoleHandle(fd)),
		uintptr(unsafe.Pointer(&info)),
	)
	if ok == 0 {
		return 0, 0, err
	}
	return int(info.size.x), int(info.size.y), nil
}

// setRawMode switches the console input into raw mode (no echo, no line
// buffering, virtual-terminal input) and back.
//
// Windows keeps one input mode per handle rather than a full termios
// struct, so the "off" state is the normal cooked mode rather than the
// exact mode the console had before.
func setRawMode(fd int, on bool) error {
	handle := consoleHandle(fd)
	var mode uint32
	if ok, _, err := procGetConsoleMode.Call(
		uintptr(handle),
		uintptr(unsafe.Pointer(&mode)),
	); ok == 0 {
		return err
	}
	if on {
		mode &^= enableEchoInput | enableLineInput | enableProcessedInput | enableQuickEditMode
		mode |= enableExtendedFlags | enableVirtualTerminalInput
	} else {
		mode &^= enableVirtualTerminalInput
		mode |= enableEchoInput | enableLineInput | enableProcessedInput
	}
	if ok, _, err := procSetConsoleMode.Call(uintptr(handle), uintptr(mode)); ok == 0 {
		return err
	}
	return nil
}
