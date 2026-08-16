package cache

import (
	"container/list"
	"sync"
	"time"
)

type Entry struct {
	StatusCode int
	Header     map[string][]string
	Body       []byte
	ExpiresAt  time.Time
}
type Stats struct {
	Hits      uint64 `json:"hits"`
	Misses    uint64 `json:"misses"`
	Evictions uint64 `json:"evictions"`
	Entries   int    `json:"entries"`
}
type record struct {
	key   string
	entry Entry
}
type Cache struct {
	mu        sync.Mutex
	capacity  int
	entries   map[string]*list.Element
	order     *list.List
	hits      uint64
	misses    uint64
	evictions uint64
}

func New(capacity int) *Cache {
	if capacity < 1 {
		capacity = 1
	}
	return &Cache{capacity: capacity, entries: make(map[string]*list.Element), order: list.New()}
}
func (c *Cache) Get(key string, now time.Time) (Entry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	element, ok := c.entries[key]
	if !ok {
		c.misses++
		return Entry{}, false
	}
	item := element.Value.(record)
	if !item.entry.ExpiresAt.After(now) {
		delete(c.entries, key)
		c.order.Remove(element)
		c.misses++
		return Entry{}, false
	}
	c.order.MoveToFront(element)
	c.hits++
	return cloneEntry(item.entry), true
}
func (c *Cache) Set(key string, entry Entry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry = cloneEntry(entry)
	if element, ok := c.entries[key]; ok {
		element.Value = record{key: key, entry: entry}
		c.order.MoveToFront(element)
		return
	}
	c.entries[key] = c.order.PushFront(record{key: key, entry: entry})
	if c.order.Len() <= c.capacity {
		return
	}
	oldest := c.order.Back()
	item := oldest.Value.(record)
	delete(c.entries, item.key)
	c.order.Remove(oldest)
	c.evictions++
}
func (c *Cache) Clear() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	count := c.order.Len()
	c.entries = make(map[string]*list.Element)
	c.order.Init()
	return count
}
func (c *Cache) Stats() Stats {
	return Stats{Hits: c.hits, Misses: c.misses, Evictions: c.evictions, Entries: c.order.Len()}
}
func cloneEntry(entry Entry) Entry {
	clone := Entry{StatusCode: entry.StatusCode, Header: make(map[string][]string, len(entry.Header)), Body: append([]byte(nil), entry.Body...), ExpiresAt: entry.ExpiresAt}
	for key, values := range entry.Header {
		clone.Header[key] = append([]string(nil), values...)
	}
	return clone
}
