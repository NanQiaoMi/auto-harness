package inventory

// Inventory counts items by name.
type Inventory struct {
	counts map[string]int
}

// New returns an empty inventory.
func New() *Inventory {
	return &Inventory{}
}

// Add records n more items under name.
func (i *Inventory) Add(name string, n int) {
	i.counts[name] += n
}

// Count returns the number of items recorded under name.
func (i *Inventory) Count(name string) int {
	return i.counts[name]
}
