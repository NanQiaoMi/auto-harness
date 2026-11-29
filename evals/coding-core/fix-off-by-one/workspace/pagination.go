package pagination

// Page returns one page of items. The page number is 1-based.
func Page(items []int, page, size int) []int {
	if page < 1 || size < 1 {
		return nil
	}
	start := (page - 1) * size
	if start >= len(items) {
		return nil
	}
	end := start + size - 1
	if end > len(items) {
		end = len(items)
	}
	return items[start:end]
}
