package check

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Cache remembers which web links worked, so a CI run every push does not ask the same sites
// the same question. Only working links are cached: a broken one is checked again next time.
type Cache struct {
	path string
	ttl  time.Duration
	now  func() time.Time

	mu      sync.Mutex
	entries map[string]cacheEntry
	dirty   bool
}

type cacheEntry struct {
	Code    int       `json:"code"`
	Checked time.Time `json:"checked"`
}

type cacheFile struct {
	Version int                   `json:"version"`
	Entries map[string]cacheEntry `json:"entries"`
}

// OpenCache reads the cache at path; a missing or unreadable file starts an empty cache.
func OpenCache(path string, ttl time.Duration) *Cache {
	c := &Cache{path: path, ttl: ttl, now: time.Now, entries: map[string]cacheEntry{}}
	data, err := os.ReadFile(path)
	if err != nil {
		return c
	}
	var f cacheFile
	if json.Unmarshal(data, &f) == nil && f.Version == 1 && f.Entries != nil {
		c.entries = f.Entries
	}
	return c
}

// Get returns a cached verdict that is younger than the TTL.
func (c *Cache) Get(url string) (Result, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[url]
	if !ok || c.now().Sub(e.Checked) > c.ttl {
		return Result{}, false
	}
	return Result{Status: OK, Code: e.Code, Cached: true}, true
}

// Put records a working link.
func (c *Cache) Put(url string, r Result) {
	if r.Status != OK {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[url] = cacheEntry{Code: r.Code, Checked: c.now().UTC()}
	c.dirty = true
}

// Save writes the cache, leaving out entries past their TTL.
func (c *Cache) Save() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.dirty {
		return nil
	}
	keep := map[string]cacheEntry{}
	for u, e := range c.entries {
		if c.now().Sub(e.Checked) <= c.ttl {
			keep[u] = e
		}
	}
	data, err := json.MarshalIndent(cacheFile{Version: 1, Entries: keep}, "", " ")
	if err != nil {
		return err
	}
	if dir := filepath.Dir(c.path); dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	tmp := c.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, c.path); err != nil {
		return errors.Join(err, os.Remove(tmp))
	}
	c.dirty = false
	return nil
}
