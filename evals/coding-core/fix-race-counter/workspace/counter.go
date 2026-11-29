package counter

// Counter counts increments.
type Counter struct {
	n int
}

// Inc adds one.
func (c *Counter) Inc() {
	c.n++
}

// Value returns the current count.
func (c *Counter) Value() int {
	return c.n
}
