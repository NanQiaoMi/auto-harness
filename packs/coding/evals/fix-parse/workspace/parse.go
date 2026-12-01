package parse

import "strings"

// Parse splits "key=value" into its parts. An input without '=' is a key
// with an empty value.
func Parse(input string) (string, string) {
	index := strings.Index(input, "=")
	key := input[:index]
	return key, input[index+1:]
}
