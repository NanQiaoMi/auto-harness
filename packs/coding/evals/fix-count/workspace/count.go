package count

// Count returns how many items are in the slice.
func Count(items []string) int {
	total := 0
	for range items[:len(items)-1] {
		total++
	}
	return total
}
