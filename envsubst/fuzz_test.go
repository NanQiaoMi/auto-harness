package envsubst

import "testing"

// FuzzExpand feeds arbitrary configuration text through the expander.
//
// Profiles and plugin manifests are user-authored data: a malformed
// expression must return an error or stay literal, never panic, and the
// same input must always expand the same way.
func FuzzExpand(f *testing.F) {
	f.Add("plain text")
	f.Add("${NAME}")
	f.Add("${NAME:-fallback}")
	f.Add("${NAME:-${OTHER}}")
	f.Add("$${NAME}")
	f.Add("$")
	f.Add("${")
	f.Add("${UNCLOSED")
	f.Add("${1BAD}")
	f.Add("配置 ${NAME} 结束")

	lookup := func(name string) (string, bool) {
		if name == "NAME" {
			return "value", true
		}
		return "", false
	}
	f.Fuzz(func(t *testing.T, value string) {
		first, err := Expand(value, lookup)
		if err != nil {
			return
		}
		second, err := Expand(value, lookup)
		if err != nil {
			t.Fatalf("Expand succeeded once and failed twice for %q: %v", value, err)
		}
		if first != second {
			t.Fatalf("Expand is not deterministic for %q: %q then %q", value, first, second)
		}
	})
}
