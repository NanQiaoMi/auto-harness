package executor

import (
	"path"
	"strings"
)

// ResolveRemotePath maps a tool path into a remote workspace root.
//
// A remote root (a container mount or a directory on an ssh host) is a
// POSIX path whatever the host runs, so the mapping uses package path,
// never path/filepath: on a Windows host filepath treats "/workspace" as
// relative and joins with backslashes, which no container understands.
//
// The mapping is lexical. Backslashes become slashes, a relative path
// resolves inside root, and an absolute one must already be inside it.
// A path carrying a Windows drive letter is a host path, which never
// names anything on the remote side, so it is refused rather than
// quietly joined under root as a relative "C:/..." directory. An empty
// value is root itself.
//
// ok is false when the result would leave root or the value is not a
// usable remote path; callers word their own error.
func ResolveRemotePath(root, value string) (resolved string, ok bool) {
	root = CleanRemotePath(root)
	if strings.TrimSpace(value) == "" {
		return root, true
	}
	if strings.ContainsRune(value, '\x00') || hasHostVolume(value) {
		return "", false
	}
	cleaned := CleanRemotePath(value)
	if !path.IsAbs(cleaned) {
		cleaned = path.Join(root, cleaned)
	}
	if !RemotePathWithin(root, cleaned) {
		return "", false
	}
	return cleaned, true
}

// CleanRemotePath normalizes a remote path: backslashes become slashes
// and the result is path.Clean'ed.
func CleanRemotePath(value string) string {
	return path.Clean(strings.ReplaceAll(value, `\`, "/"))
}

// IsRemoteAbs reports whether value is an absolute POSIX path once
// normalized. It is the remote counterpart of filepath.IsAbs.
func IsRemoteAbs(value string) bool {
	return !hasHostVolume(value) && path.IsAbs(CleanRemotePath(value))
}

// RemotePathWithin reports whether the cleaned remote path target is
// root or below it. Both must already be cleaned.
func RemotePathWithin(root, target string) bool {
	if target == root || root == "/" && path.IsAbs(target) {
		return true
	}
	return strings.HasPrefix(target, root+"/")
}

// RemoteRel returns target relative to root with slash separators, and
// false when target is outside root. Both must already be cleaned.
func RemoteRel(root, target string) (string, bool) {
	if !RemotePathWithin(root, target) {
		return "", false
	}
	if target == root {
		return ".", true
	}
	if root == "/" {
		return strings.TrimPrefix(target, "/"), true
	}
	return strings.TrimPrefix(target, root+"/"), true
}

// hasHostVolume reports a Windows drive letter ("C:", "C:\x", "c:/x").
// The check is the same on every host so the rule can be tested
// anywhere. A UNC path needs no rule of its own: once its backslashes
// become slashes it is an absolute path outside any real root.
func hasHostVolume(value string) bool {
	if len(value) >= 2 && value[1] == ':' {
		c := value[0]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' {
			return true
		}
	}
	return false
}
