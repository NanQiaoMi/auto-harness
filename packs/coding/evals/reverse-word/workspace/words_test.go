package words

import "testing"

func TestReverseWords(t *testing.T) {
	cases := map[string]string{
		"":                       "",
		"one":                    "one",
		"one two":                "two one",
		"a  b   c":               "c b a",
		" leading and trailing ": "trailing and leading",
	}
	for input, want := range cases {
		if got := ReverseWords(input); got != want {
			t.Fatalf("ReverseWords(%q) = %q, want %q", input, got, want)
		}
	}
}
