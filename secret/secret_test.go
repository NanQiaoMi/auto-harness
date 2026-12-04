package secret

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestResolveEnv(t *testing.T) {
	t.Setenv("HARNESS_TEST_SECRET", "sk-live-1234567890")
	value, err := Resolve("secret://env/HARNESS_TEST_SECRET")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if value != "sk-live-1234567890" {
		t.Fatalf("value = %q", value)
	}
	if _, err := Resolve("secret://env/HARNESS_TEST_MISSING"); err == nil {
		t.Fatal("a missing variable must fail")
	}
}

func TestResolveFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, []byte("file-secret-value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	value, err := Resolve("secret://file/" + path)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if value != "file-secret-value" {
		t.Fatalf("value = %q", value)
	}
	if _, err := Resolve("secret://file/" + path + ".missing"); err == nil {
		t.Fatal("a missing file must fail")
	}
}

func TestResolveCommand(t *testing.T) {
	// The resolver runs the command through /bin/sh (resolveCommand in
	// secret.go), so the fixture is a POSIX shell one-liner. Windows has
	// no /bin/sh; the command is reported as unrunnable instead of
	// resolved, which is not what this test asserts.
	if runtime.GOOS == "windows" {
		t.Skip("secret://cmd runs its command through /bin/sh; Windows has no POSIX shell")
	}
	value, err := Resolve("secret://cmd/printf cmd-secret-value")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if value != "cmd-secret-value" {
		t.Fatalf("value = %q", value)
	}
	if _, err := Resolve("secret://cmd/exit 3"); err == nil {
		t.Fatal("a failing command must fail")
	}
}

func TestResolvePassesThroughPlainValues(t *testing.T) {
	value, err := Resolve("sk-plain-value")
	if err != nil || value != "sk-plain-value" {
		t.Fatalf("value = %q err = %v", value, err)
	}
	if _, err := Resolve("secret://nonsense"); err == nil {
		t.Fatal("a reference without a target must fail")
	}
	if _, err := Resolve("secret://carrier/x"); err == nil || !strings.Contains(err.Error(), "unknown scheme") {
		t.Fatalf("err = %v", err)
	}
}

func TestIsReference(t *testing.T) {
	if !IsReference("secret://env/X") || IsReference("sk-123") {
		t.Fatal("IsReference misclassified a value")
	}
}

func TestRedactor(t *testing.T) {
	redactor := NewRedactor()
	redactor.Add("sk-live-1234567890")
	redactor.Add("sk-live-1234567890") // duplicate
	redactor.Add("short")              // ignored
	if redactor.Len() != 1 {
		t.Fatalf("len = %d", redactor.Len())
	}
	text := "the key is sk-live-1234567890 and short stays"
	got := redactor.Redact(text)
	if strings.Contains(got, "sk-live-1234567890") {
		t.Fatalf("redact = %q", got)
	}
	if !strings.Contains(got, Placeholder) || !strings.Contains(got, "short") {
		t.Fatalf("redact = %q", got)
	}
}

func TestRedactorPrefersTheLongestValue(t *testing.T) {
	redactor := NewRedactor()
	redactor.Add("prefix-secret-value")
	redactor.Add("secret-value")
	got := redactor.Redact("x prefix-secret-value y secret-value z")
	if strings.Contains(got, "secret-value") {
		t.Fatalf("redact = %q", got)
	}
	if strings.Count(got, Placeholder) != 2 {
		t.Fatalf("redact = %q", got)
	}
}

func TestRedactBytes(t *testing.T) {
	redactor := NewRedactor()
	redactor.Add("sk-live-1234567890")
	data := []byte(`{"text":"key sk-live-1234567890 here"}`)
	out := string(redactor.RedactBytes(data))
	if strings.Contains(out, "sk-live") || !strings.Contains(out, Placeholder) {
		t.Fatalf("out = %q", out)
	}
	// A nil redactor is a no-op.
	var none *Redactor
	if string(none.RedactBytes(data)) != string(data) {
		t.Fatal("a nil redactor must not change the payload")
	}
}
