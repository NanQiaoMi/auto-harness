package tools

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestResultLimit(t *testing.T) {
	if got := (*Tool)(nil).ResultLimit(); got != DefaultMaxResultBytes {
		t.Errorf("nil tool limit = %d, want %d", got, DefaultMaxResultBytes)
	}
	if got := (&Tool{}).ResultLimit(); got != DefaultMaxResultBytes {
		t.Errorf("zero limit = %d, want %d", got, DefaultMaxResultBytes)
	}
	if got := (&Tool{MaxResultBytes: 123}).ResultLimit(); got != 123 {
		t.Errorf("explicit limit = %d, want 123", got)
	}
	if got := (&Tool{MaxResultBytes: -1}).ResultLimit(); got != -1 {
		t.Errorf("disabled limit = %d, want -1", got)
	}
}

func TestTruncateUTF8(t *testing.T) {
	if got := TruncateUTF8("abcdef", 3); got != "abc" {
		t.Errorf("TruncateUTF8 = %q", got)
	}
	if got := TruncateUTF8("abc", 10); got != "abc" {
		t.Errorf("short value = %q", got)
	}
	if got := TruncateUTF8("abc", 0); got != "" {
		t.Errorf("zero limit = %q", got)
	}

	// "你" is three bytes. A cut inside the rune backs up to its start.
	value := strings.Repeat("你", 10)
	got := TruncateUTF8(value, 4)
	if !utf8.ValidString(got) {
		t.Fatalf("truncated value is invalid UTF-8: %q", got)
	}
	if len(got) > 4 {
		t.Errorf("truncated length = %d, want <= 4", len(got))
	}
	if got != "你" {
		t.Errorf("truncated value = %q, want 你", got)
	}
}
