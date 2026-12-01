package parse

import "testing"

func TestParse(t *testing.T) {
	cases := []struct{ in, key, value string }{
		{"a=b", "a", "b"},
		{"lonely", "lonely", ""},
		{"x=", "x", ""},
	}
	for _, testCase := range cases {
		key, value := Parse(testCase.in)
		if key != testCase.key || value != testCase.value {
			t.Fatalf("Parse(%q) = (%q, %q), want (%q, %q)", testCase.in, key, value, testCase.key, testCase.value)
		}
	}
}
