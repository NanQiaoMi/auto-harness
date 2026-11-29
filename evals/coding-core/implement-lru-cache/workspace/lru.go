package lru

// Cache is a fixed-capacity least-recently-used cache.
type Cache struct {
	capacity int
}

// New returns a cache that holds at most capacity entries.
func New(capacity int) *Cache {
	if capacity < 1 {
		panic("lru: capacity must be positive")
	}
	return &Cache{capacity: capacity}
}

// Get returns the value for key and marks it as recently used.
func (c *Cache) Get(key string) (int, bool) {
	return 0, false
}

// Put stores value under key, evicting the least recently used entry
// when the cache is full.
func (c *Cache) Put(key string, value int) {
}
