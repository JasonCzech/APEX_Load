package storage

import (
	"strings"
	"sync"
)

// The PostgreSQL rewrite is a pipeline of regular expressions plus a lexer pass
// (rewritePostgresSQL), and it used to run on every statement. Its output is a
// pure function of the statement text, so it is memoised here. SQLite needs no
// rewrite and never touches the cache.
//
// Bounds: only statements shorter than 4 KB are cached (every statement the
// package writes today is shorter; a longer one is a generated bulk statement
// whose text rarely repeats), and the map
// holds at most 5,000 entries. When an insert would exceed that, the map is
// dropped and refilled from the statements still in use; the package's own
// statement set is far smaller, so this only fires when callers build
// statements with variable text such as IN lists of varying length.
const (
	sqlRewriteCacheMaxStatementBytes = 4 << 10
	sqlRewriteCacheMaxEntries        = 5000
)

type sqlRewriteCache struct {
	mu      sync.RWMutex
	entries map[string]string
}

var postgresRewriteCache = &sqlRewriteCache{}

func (c *sqlRewriteCache) rewrite(query string, rewrite func(string) string) string {
	if len(query) >= sqlRewriteCacheMaxStatementBytes {
		return rewrite(query)
	}
	c.mu.RLock()
	rewritten, ok := c.entries[query]
	c.mu.RUnlock()
	if ok {
		return rewritten
	}
	rewritten = rewrite(query)
	// Clone the key so the cache never pins a larger buffer the statement was
	// sliced from.
	key := strings.Clone(query)
	c.mu.Lock()
	if _, cached := c.entries[key]; !cached && len(c.entries) >= sqlRewriteCacheMaxEntries {
		c.entries = nil
	}
	if c.entries == nil {
		c.entries = make(map[string]string, 256)
	}
	c.entries[key] = rewritten
	c.mu.Unlock()
	return rewritten
}

func (c *sqlRewriteCache) size() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.entries)
}

func (c *sqlRewriteCache) reset() {
	c.mu.Lock()
	c.entries = nil
	c.mu.Unlock()
}
