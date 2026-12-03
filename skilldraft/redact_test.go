package skilldraft

import (
	"strings"
	"testing"
)

// A fake key is built at run time on purpose: a literal that looks like a
// credential invites tools that scrub their own logs to rewrite the fixture,
// and a test whose input changes is not a test. The shape is what matters, not
// the value.
func fakeKey() string { return "sk-" + strings.Repeat("0123456789", 3) }

func TestRedactorScrubsCredentialShapes(t *testing.T) {
	redactor := NewRedactor()
	cases := []struct {
		text string
		gone string
	}{
		{"curl -H 'Authorization: Bearer " + fakeKey() + "'", fakeKey()},
		{"token ghp_" + strings.Repeat("a", 24), "ghp_" + strings.Repeat("a", 24)},
		{"export AWS_ACCESS_KEY_ID=AKIA" + strings.Repeat("Z", 16), "AKIA" + strings.Repeat("Z", 16)},
		{"-----BEGIN RSA PRIVATE KEY-----", "-----BEGIN RSA PRIVATE KEY-----"},
		{"config: password: " + strings.Repeat("p", 20), strings.Repeat("p", 20)},
	}
	for _, test := range cases {
		out, count := redactor.Scrub(test.text)
		if count == 0 {
			t.Fatalf("%q was not redacted", test.text)
		}
		if strings.Contains(out, test.gone) {
			t.Fatalf("%q survived in %q", test.gone, out)
		}
		if !strings.Contains(out, "[redacted]") {
			t.Fatalf("%q has no placeholder: %q", test.text, out)
		}
	}

	// The assignment keeps its name: "[redacted]" alone would hide what the
	// missing value was for.
	out, _ := redactor.Scrub("api_key = " + strings.Repeat("q", 20))
	if !strings.Contains(out, "api_key = [redacted]") {
		t.Fatalf("assignment = %q", out)
	}
}

func TestRedactorFromEnvRegistersCredentialValues(t *testing.T) {
	// A value with no recognizable shape: only the environment registration
	// can catch it.
	unshaped := "env-value-" + strings.Repeat("9", 12)
	otherUnshaped := "db-pass-" + strings.Repeat("7", 12)
	redactor := NewRedactorFromEnv([]string{
		"PATH=/usr/local/bin:/usr/bin",
		"OPENAI_API_KEY=" + unshaped,
		"DB_PASSWORD=" + otherUnshaped,
	})
	out, count := redactor.Scrub("the key is " + unshaped + " and the pass is " + otherUnshaped)
	if count != 2 {
		t.Fatalf("count = %d in %q", count, out)
	}
	for _, gone := range []string{unshaped, otherUnshaped} {
		if strings.Contains(out, gone) {
			t.Fatalf("%q survived in %q", gone, out)
		}
	}
	// A non-credential variable is not registered: replacing /usr/bin would
	// corrupt every draft.
	if out, _ := redactor.Scrub("PATH is /usr/local/bin:/usr/bin"); !strings.Contains(out, "/usr/bin") {
		t.Fatalf("PATH was redacted: %q", out)
	}
}

func TestNilRedactorStillScrubsShapes(t *testing.T) {
	var redactor *Redactor
	out, count := redactor.Scrub("key " + fakeKey() + " here")
	if count != 1 || strings.Contains(out, fakeKey()) {
		t.Fatalf("out = %q, count = %d", out, count)
	}
}
