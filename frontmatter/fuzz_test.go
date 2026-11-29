package frontmatter

import "testing"

// FuzzParse feeds arbitrary documents through the frontmatter parser.
//
// Skill and prompt files are user-authored: any input may be rejected
// or treated as plain body text, but none may panic.
func FuzzParse(f *testing.F) {
	f.Add("---\nname: demo\ndescription: >\n  folded text\n---\nbody\n")
	f.Add("---\nkey: \"quoted value\"\nkey2: 'single'\n---\n")
	f.Add("---\nkey:\n  - item\n---\n")
	f.Add("---\nunclosed: value\n")
	f.Add("no frontmatter\n")
	f.Add("\ufeff---\r\nname: crlf\r\n---\r\nbody\r\n")
	f.Add("")
	f.Fuzz(func(t *testing.T, content string) {
		fields, _, err := Parse(content)
		if err != nil {
			return
		}
		for _, field := range fields {
			if _, ok := Get(fields, field.Key); !ok {
				t.Fatalf("Get(%q) did not find a parsed field", field.Key)
			}
		}
	})
}
