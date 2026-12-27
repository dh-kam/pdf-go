package renderer

import (
	"context"
	"fmt"
	"io"
	"sync/atomic"
	"time"

	domaincache "github.com/dh-kam/pdf-go/internal/domain/cache"
	"github.com/dh-kam/pdf-go/internal/domain/entity"
	domainrenderer "github.com/dh-kam/pdf-go/internal/domain/renderer"
	"github.com/dh-kam/pdf-go/internal/infrastructure/cache"
)

type formOperatorCache struct {
	cache domaincache.LRUCache
	hits  atomic.Int64
	// misses count negative lookups/type mismatches.
	misses atomic.Int64
	sets   atomic.Int64
}

type formOperatorCacheStats struct {
	Hits   int64
	Misses int64
	Sets   int64
}

type cachedFormOperatorSlice struct {
	ops  []domainrenderer.Operator
	size int64
}

func (s cachedFormOperatorSlice) CacheSizeBytes() int64 {
	return s.size
}

func newFormOperatorCache(maxSize int, ttl time.Duration) *formOperatorCache {
	if maxSize <= 0 {
		maxSize = 32
	}
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}

	return &formOperatorCache{
		cache: cache.NewLRUCache(domaincache.CacheConfig{
			MaxSize:         maxSize,
			MaxBytes:        32 << 20, // 32 MiB byte cap prevents huge Form XObject graphs from bloating RSS
			TTL:             ttl,
			CleanupInterval: -1, // Lazy expiration avoids leaking background cleanup tickers.
		}),
	}
}

func (c *formOperatorCache) Close() error {
	if c == nil || c.cache == nil {
		return nil
	}
	if closer, ok := c.cache.(io.Closer); ok {
		return closer.Close()
	}
	return nil
}

// Get returns the requested value.
func (c *formOperatorCache) Get(xobj *entity.Stream) ([]domainrenderer.Operator, bool) {
	if c == nil || xobj == nil {
		return nil, false
	}

	value, ok := c.cache.Get(context.Background(), formOperatorCacheKey(xobj))
	if !ok {
		c.misses.Add(1)
		return nil, false
	}

	entry, ok := value.(cachedFormOperatorSlice)
	if !ok {
		c.misses.Add(1)
		return nil, false
	}

	c.hits.Add(1)
	return append([]domainrenderer.Operator(nil), entry.ops...), true
}

// GetReadOnly retrieves cached operators without allocating a copy. Callers
// must treat the returned slice and its elements as immutable.
func (c *formOperatorCache) GetReadOnly(xobj *entity.Stream) ([]domainrenderer.Operator, bool) {
	if c == nil || xobj == nil {
		return nil, false
	}

	value, ok := c.cache.Get(context.Background(), formOperatorCacheKey(xobj))
	if !ok {
		c.misses.Add(1)
		return nil, false
	}

	entry, ok := value.(cachedFormOperatorSlice)
	if !ok {
		c.misses.Add(1)
		return nil, false
	}

	c.hits.Add(1)
	return entry.ops, true
}

// Set sets the target value.
func (c *formOperatorCache) Set(xobj *entity.Stream, ops []domainrenderer.Operator) {
	if c == nil || xobj == nil || len(ops) == 0 {
		return
	}

	copied := append([]domainrenderer.Operator(nil), ops...)
	copied = copied[:len(copied):len(copied)]
	entry := cachedFormOperatorSlice{
		ops:  copied,
		size: domainrenderer.EstimateFormOperatorsBytes(copied),
	}
	if err := c.cache.Set(context.Background(), formOperatorCacheKey(xobj), entry); err != nil {
		return
	}
	c.sets.Add(1)
}

type formStreamCacheKey uint64

func (k formStreamCacheKey) String() string {
	return fmt.Sprintf("form_stream_%d", uint64(k))
}

func (k formStreamCacheKey) Equals(other domaincache.CacheKey) bool {
	if o, ok := other.(formStreamCacheKey); ok {
		return k == o
	}
	return false
}

func formOperatorCacheKey(xobj *entity.Stream) domaincache.CacheKey {
	return formStreamCacheKey(xobj.CacheID())
}

// Stats is an exported API.
func (c *formOperatorCache) Stats() formOperatorCacheStats {
	if c == nil {
		return formOperatorCacheStats{}
	}
	return formOperatorCacheStats{
		Hits:   c.hits.Load(),
		Misses: c.misses.Load(),
		Sets:   c.sets.Load(),
	}
}
