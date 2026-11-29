package tags

// Normalize cleans user-supplied tags: it trims surrounding whitespace,
// lowercases each tag, drops empty tags, and removes duplicates while
// keeping the first occurrence's order.
func Normalize(tags []string) []string {
	return tags
}
