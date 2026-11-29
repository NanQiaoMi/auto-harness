package sales

import "io"

// SumByRegion reads CSV data with a header row containing "region" and
// "amount", and returns the total amount for each non-empty region.
// A missing column or a malformed amount is an error.
func SumByRegion(r io.Reader) (map[string]int, error) {
	return nil, nil
}
