package tools

import "unicode/utf8"

// DefaultMaxResultBytes is the generic cap on a tool's textual result.
// It is deliberately much larger than the context manager's artifact
// threshold: the cap protects the session and memory from pathological
// output, while artifactization decides what the model actually sees.
const DefaultMaxResultBytes = 256 * 1024

// ResultLimit returns the effective result cap for a tool. A negative
// value means the cap is disabled.
func (t *Tool) ResultLimit() int {
	if t == nil || t.MaxResultBytes == 0 {
		return DefaultMaxResultBytes
	}
	return t.MaxResultBytes
}

// TruncateUTF8 cuts s to at most max bytes without splitting a UTF-8
// rune. A non-positive limit produces an empty string.
func TruncateUTF8(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
