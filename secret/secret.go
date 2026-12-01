// Package secret resolves indirections and scrubs their values.
//
// A key in a config file is a key in a backup, a screen share and a commit.
// The `secret://` scheme keeps the value out of the config: the file says
// where the value comes from, and the process that needs it asks for it once.
//
//	resolve: secret://env/ANTHROPIC_API_KEY
//	resolve: secret://file/~/.config/harness/key
//	resolve: secret://cmd/op read op://Private/anthropic/credential
//	resolve: secret://keychain/harness-anthropic      (macOS Security.framework CLI)
//
// The second half of the package is the redactor: once a value is resolved it
// is a known string, and every place the harness writes text — event streams,
// audit details, tool results on their way out — can replace it with
// `[redacted]`. Redaction is best effort by construction: a value that never
// appears verbatim cannot be caught, which is why the resolved values are also
// never written to the audit log in the first place.
package secret

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Prefix marks a value that has to be resolved.
const Prefix = "secret://"

// Placeholder replaces a resolved value in text.
const Placeholder = "[redacted]"

// minRedactLength keeps the redactor from replacing short strings that occur
// in ordinary prose. A three-character "key" would corrupt every sentence.
const minRedactLength = 8

// IsReference reports whether a value is a secret reference.
func IsReference(value string) bool {
	return strings.HasPrefix(strings.TrimSpace(value), Prefix)
}

// Resolve turns a reference into its value. A value that is not a reference is
// returned unchanged, so a caller can pass every credential through it.
func Resolve(reference string) (string, error) {
	value := strings.TrimSpace(reference)
	if !IsReference(value) {
		return reference, nil
	}
	body := strings.TrimPrefix(value, Prefix)
	scheme, rest, found := strings.Cut(body, "/")
	if !found || rest == "" {
		return "", fmt.Errorf("secret: %q needs the form %s<scheme>/<target>", reference, Prefix)
	}
	switch scheme {
	case "env":
		name := strings.TrimSpace(rest)
		value, ok := os.LookupEnv(name)
		if !ok {
			return "", fmt.Errorf("secret: environment variable %s is not set", name)
		}
		return value, nil
	case "file":
		path := expandHome(rest)
		data, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("secret: %w", err)
		}
		return strings.TrimRight(string(data), "\r\n"), nil
	case "cmd":
		return runCommand(rest)
	case "keychain":
		return keychain(rest)
	}
	return "", fmt.Errorf("secret: unknown scheme %q (use env, file, cmd or keychain)", scheme)
}

// ResolveAll resolves every reference in a list, returning the values in
// order. Non-references pass through.
func ResolveAll(references []string) ([]string, error) {
	values := make([]string, 0, len(references))
	for _, reference := range references {
		value, err := Resolve(reference)
		if err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, nil
}

// runCommand runs a resolver command and returns its trimmed output.
//
// This executes a program named in configuration. The trust boundary is the
// same as the verification commands': the config is the user's input, and a
// config that names `op read …` has said it wants that program to run.
func runCommand(command string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", command)
	var out strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("secret: %s: %v: %s", command, err, strings.TrimSpace(out.String()))
	}
	return strings.TrimRight(out.String(), "\r\n"), nil
}

// keychain reads a generic password from the macOS keychain.
func keychain(name string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "security", "find-generic-password", "-s", strings.TrimSpace(name), "-w")
	var out strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("secret: keychain %s: %v: %s", name, err, strings.TrimSpace(out.String()))
	}
	return strings.TrimRight(out.String(), "\r\n"), nil
}

// expandHome resolves a leading ~.
func expandHome(path string) string {
	path = strings.TrimSpace(path)
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if path == "~" {
		return home
	}
	return filepath.Join(home, path[2:])
}

// Redactor replaces known secret values in text.
//
// It is safe for concurrent use: a run has several goroutines writing events.
type Redactor struct {
	mu     sync.RWMutex
	values []string // longest first, so a value that contains another is replaced whole
	known  map[string]bool
}

// NewRedactor builds an empty redactor.
func NewRedactor() *Redactor {
	return &Redactor{known: map[string]bool{}}
}

// Add registers one value. Values shorter than 8 bytes and duplicates are
// ignored.
func (r *Redactor) Add(value string) {
	if r == nil {
		return
	}
	trimmed := strings.TrimSpace(value)
	if len(trimmed) < minRedactLength {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.known == nil {
		r.known = map[string]bool{}
	}
	if r.known[trimmed] {
		return
	}
	r.known[trimmed] = true
	r.values = append(r.values, trimmed)
	sort.SliceStable(r.values, func(i, j int) bool { return len(r.values[i]) > len(r.values[j]) })
}

// Len is the number of registered values.
func (r *Redactor) Len() int {
	if r == nil {
		return 0
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.values)
}

// Redact replaces every known value in text.
func (r *Redactor) Redact(text string) string {
	if r == nil || text == "" {
		return text
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.values) == 0 {
		return text
	}
	out := text
	for _, value := range r.values {
		if strings.Contains(out, value) {
			out = strings.ReplaceAll(out, value, Placeholder)
		}
	}
	return out
}

// RedactBytes is Redact for a JSON document on its way out. Secret values are
// rarely JSON-escaped (letters, digits and most punctuation are literal), so a
// byte-level replace catches the common case without re-encoding the record.
func (r *Redactor) RedactBytes(data []byte) []byte {
	if r == nil || len(data) == 0 || r.Len() == 0 {
		return data
	}
	return []byte(r.Redact(string(data)))
}
