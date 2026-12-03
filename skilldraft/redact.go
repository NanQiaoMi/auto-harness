package skilldraft

import (
	"regexp"
	"strings"

	"github.com/NanQiaoMi/auto-harness/secret"
)

// A draft is written from a trace, and a trace is a recording of everything a
// run touched: an environment dump, a request body, a test fixture with a
// placeholder key in it. The draft is a file a person commits, so the text
// passes through a redactor before it reaches the disk.
//
// Redaction is best effort by construction. Two sources feed it:
//
//   - the credential shapes that are recognizable on sight (the same list the
//     memory package refuses to store), so a key pasted into a command line is
//     caught even though nothing else knows about it;
//   - the values the process already holds as secrets, which the caller
//     registers (NewRedactorFromEnv registers the ones in its own environment).

// redaction is one pattern and the text that replaces its match.
type redaction struct {
	pattern     *regexp.Regexp
	replacement string
}

// redactPatterns mirror memory/sensitivePatterns. The two lists serve
// different callers and neither may depend on the other, so they are kept in
// step by hand: a shape worth refusing to remember is a shape worth refusing
// to commit.
var redactPatterns = []redaction{
	{regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`), secret.Placeholder},
	{regexp.MustCompile(`\b(?:sk|pk|rk)-[A-Za-z0-9_-]{16,}\b`), secret.Placeholder},
	{regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b`), secret.Placeholder},
	{regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}\b`), secret.Placeholder},
	{regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`), secret.Placeholder},
	{regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`), secret.Placeholder},
	{regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{30,}\b`), secret.Placeholder},
	// An assignment keeps its name: "api_key: [redacted]" still tells a
	// reader what was there, while dropping the name would leave a mystery.
	{regexp.MustCompile(`(?i)\b((?:api[_-]?key|access[_-]?token|secret[_-]?key|password)\s*[:=]\s*)\S{8,}`), "${1}" + secret.Placeholder},
}

// credentialName matches the environment variables whose values are worth
// registering without being asked: a name that says token, key, secret or
// password is a name whose value does not belong in a committed file.
var credentialName = regexp.MustCompile(`(?i)(KEY|TOKEN|SECRET|PASSWORD|PASSWD|CREDENTIAL)`)

// Redactor replaces credentials in draft text.
//
// The zero value is not usable: build one with NewRedactor or
// NewRedactorFromEnv.
type Redactor struct {
	// known holds values the caller resolved; the secret package sorts them
	// longest first, so a value containing another is replaced whole.
	known *secret.Redactor
	// patterns are the shapes caught without knowing the value.
	patterns []redaction
}

// NewRedactor builds a redactor that knows the credential shapes only.
func NewRedactor() *Redactor {
	return &Redactor{known: secret.NewRedactor(), patterns: redactPatterns}
}

// NewRedactorFromEnv also registers the credential-shaped values of environ
// ("NAME=value" pairs), so a key the run resolved from the environment is
// scrubbed even when its shape is unusual.
func NewRedactorFromEnv(environ []string) *Redactor {
	redactor := NewRedactor()
	for _, entry := range environ {
		name, value, found := strings.Cut(entry, "=")
		if !found || !credentialName.MatchString(name) {
			continue
		}
		redactor.Add(value)
	}
	return redactor
}

// Add registers one known secret value. Values shorter than eight bytes are
// ignored, the same rule the secret package uses: replacing a short string
// would corrupt ordinary prose.
func (r *Redactor) Add(value string) {
	if r == nil || r.known == nil {
		return
	}
	r.known.Add(value)
}

// Scrub replaces every credential in text and reports how many were replaced.
//
// The count is what lets the command say "3 values redacted" instead of
// silently rewriting the evidence.
func (r *Redactor) Scrub(text string) (string, int) {
	if text == "" {
		return text, 0
	}
	// A nil redactor still scrubs the shapes: the safety default must not
	// depend on the caller remembering to construct one.
	if r == nil {
		r = NewRedactor()
	}
	count := 0
	out := text
	for _, entry := range r.patterns {
		matches := entry.pattern.FindAllStringIndex(out, -1)
		if len(matches) == 0 {
			continue
		}
		count += len(matches)
		out = entry.pattern.ReplaceAllString(out, entry.replacement)
	}
	if r.known != nil {
		before := out
		out = r.known.Redact(out)
		if out != before {
			// The secret package does not report a count, so the number of
			// placeholders it introduced is the closest available figure.
			count += strings.Count(out, secret.Placeholder) - strings.Count(before, secret.Placeholder)
		}
	}
	return out, count
}
