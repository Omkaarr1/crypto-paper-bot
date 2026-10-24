package store

import (
	"container/list"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
)

// docCache keeps recent reads in memory. The firm process is the store's
// only writer, so a per-table version, bumped after every write, says exactly
// when a cached read is out of date: a read is served from memory only while
// its table is unchanged since the read. Entries also expire after cacheTTL,
// which bounds how long an edit made outside the firm (for example in the
// Neon console) stays unseen, and the cache holds at most cacheBytes,
// dropping the least recently used reads first.
//
// It caches raw documents, which each call decodes afresh, so callers never
// share structs.
type docCache struct {
	mu       sync.Mutex
	versions map[string]uint64
	entries  map[string]*cacheEntry
	lru      *list.List // front = most recently used
	bytes    int
	hits     uint64
	misses   uint64
}

type cacheEntry struct {
	key     string
	table   string
	version uint64
	at      time.Time
	val     []string
	size    int
	elem    *list.Element
}

const (
	cacheTTL   = 5 * time.Minute
	cacheBytes = 64 << 20
)

func newDocCache() *docCache {
	return &docCache{versions: map[string]uint64{}, entries: map[string]*cacheEntry{}, lru: list.New()}
}

// version is read before a query runs; a result is stored with it, so a
// write that lands while the query runs leaves the entry already stale.
func (c *docCache) version(table string) uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.versions[table]
}

func (c *docCache) bump(table string) {
	c.mu.Lock()
	c.versions[table]++
	c.mu.Unlock()
}

func (c *docCache) get(table, key string) ([]string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[table+"\x00"+key]
	if e == nil || e.version != c.versions[table] || time.Since(e.at) > cacheTTL {
		c.misses++
		return nil, false
	}
	c.hits++
	c.lru.MoveToFront(e.elem)
	return e.val, true
}

func (c *docCache) put(table, key string, version uint64, val []string) {
	size := len(key) + 64
	for _, v := range val {
		size += len(v) + 16
	}
	if size > cacheBytes/8 {
		return // too large to be worth holding
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if version != c.versions[table] {
		return // a write landed while the query ran
	}
	k := table + "\x00" + key
	if old := c.entries[k]; old != nil {
		c.remove(old)
	}
	e := &cacheEntry{key: k, table: table, version: version, at: time.Now(), val: val, size: size}
	e.elem = c.lru.PushFront(e)
	c.entries[k] = e
	c.bytes += size
	for c.bytes > cacheBytes {
		c.remove(c.lru.Back().Value.(*cacheEntry))
	}
}

func (c *docCache) remove(e *cacheEntry) {
	c.lru.Remove(e.elem)
	delete(c.entries, e.key)
	c.bytes -= e.size
}

// CacheStats reports the read cache's hits, misses and size.
func (s *Store) CacheStats() map[string]any {
	c := s.cache
	c.mu.Lock()
	defer c.mu.Unlock()
	return map[string]any{"hits": c.hits, "misses": c.misses, "entries": len(c.entries), "bytes": c.bytes}
}

var (
	writeTable = regexp.MustCompile(`(?i)^\s*(?:INSERT\s+INTO|UPDATE|DELETE\s+FROM)\s+(\w+)`)
	readTable  = regexp.MustCompile(`(?i)\bFROM\s+(\w+)`)
)

// written bumps the version of the table a write statement changes.
func (s *Store) written(q string) {
	if m := writeTable.FindStringSubmatch(q); m != nil {
		s.cache.bump(m[1])
	}
}

func tableOf(q string) string {
	if m := readTable.FindStringSubmatch(q); m != nil {
		return m[1]
	}
	return ""
}

func cacheKey(q string, args []any) string {
	var b strings.Builder
	b.WriteString(q)
	for _, a := range args {
		fmt.Fprintf(&b, "\x00%v", a)
	}
	return b.String()
}

// cachedJSON serves a computed value from the cache while table is
// unchanged, computing and storing it otherwise.
func cachedJSON[T any](s *Store, table, key string, compute func() (T, error)) (T, error) {
	if v, ok := s.cache.get(table, key); ok && len(v) == 1 {
		var out T
		if json.Unmarshal([]byte(v[0]), &out) == nil {
			return out, nil
		}
	}
	ver := s.cache.version(table)
	out, err := compute()
	if err == nil {
		if b, err := json.Marshal(out); err == nil {
			s.cache.put(table, key, ver, []string{string(b)})
		}
	}
	return out, err
}
