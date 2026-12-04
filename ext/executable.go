package ext

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// defaultPathExt is what cmd.exe uses when PATHEXT is unset, minus the
// scripting hosts (.vbs, .js, .wsf …) that need an interpreter.
const defaultPathExt = ".com;.exe;.bat;.cmd"

// IsExecutable reports whether path is a regular file the host can
// launch directly.
//
// On Unix that is the executable bit. Windows has no such bit: Go reports
// every regular file as 0666, so a mode check finds nothing and every
// extension, plugin and MCP candidate silently disappears. There the
// answer is the file extension, read against PATHEXT the way cmd.exe and
// exec.LookPath read it.
func IsExecutable(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	return executableFor(runtime.GOOS, path, info.Mode(), os.Getenv("PATHEXT"))
}

// ResolveExecutable returns the file to launch for path.
//
// On Windows a command written as "./demo" names demo.exe (or .cmd, …),
// which is what `go build` produces and what exec.LookPath would find.
// When path has no launchable extension and a PATHEXT variant exists,
// that variant is returned. Everywhere else, and when nothing matches,
// path comes back unchanged so the caller's own error names it.
func ResolveExecutable(path string) string {
	return resolveFor(runtime.GOOS, path, os.Getenv("PATHEXT"), fileExists)
}

// ExecutableName strips a Windows launch extension from a file name, so
// "tool.exe" and the Unix "tool" give the plugin the same name.
func ExecutableName(path string) string {
	return executableNameFor(runtime.GOOS, filepath.Base(path), os.Getenv("PATHEXT"))
}

// ExecutableFileName is the file name `go build` gives name on this host:
// name.exe on Windows unless it already carries an extension.
func ExecutableFileName(name string) string {
	return executableFileNameFor(runtime.GOOS, name)
}

func executableFor(goos, path string, mode fs.FileMode, pathext string) bool {
	if goos != "windows" {
		return mode&0o111 != 0
	}
	return hasLaunchExt(path, pathext)
}

func resolveFor(goos, path, pathext string, exists func(string) bool) string {
	if goos != "windows" || hasLaunchExt(path, pathext) {
		return path
	}
	for _, ext := range launchExts(pathext) {
		if candidate := path + ext; exists(candidate) {
			return candidate
		}
	}
	return path
}

func executableNameFor(goos, name, pathext string) string {
	if goos != "windows" || !hasLaunchExt(name, pathext) {
		return name
	}
	return strings.TrimSuffix(name, filepath.Ext(name))
}

func executableFileNameFor(goos, name string) string {
	if goos != "windows" || filepath.Ext(name) != "" {
		return name
	}
	return name + ".exe"
}

func hasLaunchExt(path, pathext string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	if ext == "" {
		return false
	}
	for _, candidate := range launchExts(pathext) {
		if ext == candidate {
			return true
		}
	}
	return false
}

func launchExts(pathext string) []string {
	if strings.TrimSpace(pathext) == "" {
		pathext = defaultPathExt
	}
	var out []string
	for _, item := range strings.Split(pathext, ";") {
		item = strings.ToLower(strings.TrimSpace(item))
		if item == "" {
			continue
		}
		if !strings.HasPrefix(item, ".") {
			item = "." + item
		}
		out = append(out, item)
	}
	return out
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
