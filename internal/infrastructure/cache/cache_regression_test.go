package cache

import (
	"context"
	"image"
	"io"
	"runtime"
	"sync"
	"testing"
	"time"

	domaincache "github.com/dh-kam/pdf-go/internal/domain/cache"
)

func TestLRUCacheCloseStopsCleanupGoroutine(t *testing.T) {
	runtime.GC()
	before := runtime.NumGoroutine()

	const count = 20
	caches := make([]domaincache.LRUCache, 0, count)
	for i := 0; i < count; i++ {
		caches = append(caches, NewLRUCache(domaincache.CacheConfig{
			MaxSize:         16,
			TTL:             time.Minute,
			CleanupInterval: 50 * time.Millisecond,
		}))
	}

	for _, c := range caches {
		closer, ok := c.(io.Closer)
		if !ok {
			t.Fatalf("expected lruCache to implement io.Closer")
		}
		if err := closer.Close(); err != nil {
			t.Fatalf("Close failed: %v", err)
		}
		// Idempotent double-close must not panic.
		if err := closer.Close(); err != nil {
			t.Fatalf("second Close failed: %v", err)
		}
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= before+2 {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("cleanup goroutines leaked after Close: before=%d after=%d", before, runtime.NumGoroutine())
}

func TestLRUCacheOverwriteUpdatesBytesAndEnforcesMaxBytes(t *testing.T) {
	c := NewLRUCache(domaincache.CacheConfig{
		MaxSize:         10,
		MaxBytes:        1024,
		TTL:             time.Minute,
		CleanupInterval: time.Minute,
	})
	defer c.(io.Closer).Close()

	ctx := context.Background()
	k1 := domaincache.StringKey("p1")
	k2 := domaincache.StringKey("p2")

	_ = c.Set(ctx, k1, make([]byte, 400))
	_ = c.Set(ctx, k2, make([]byte, 400))
	// Overwrite k2 with 900 bytes: total would be 1300 > 1024, so k1 must be evicted!
	_ = c.Set(ctx, k2, make([]byte, 900))

	if _, ok := c.Get(ctx, k1); ok {
		t.Fatalf("expected older entry k1 to be evicted when k2 overwrite exceeded maxBytes")
	}
	if _, ok := c.Get(ctx, k2); !ok {
		t.Fatalf("expected overwritten entry k2 to remain cached")
	}
	if got := c.(*lruCache).currentBytes; got != 900 {
		t.Fatalf("currentBytes mismatch after overwrite: got %d, want 900", got)
	}
}

func TestLRUCacheEstimateSizeImages(t *testing.T) {
	c := NewLRUCache(domaincache.CacheConfig{
		MaxSize:         10,
		MaxBytes:        10 << 20,
		TTL:             time.Minute,
		CleanupInterval: time.Minute,
	})
	defer c.(io.Closer).Close()

	rgba := image.NewRGBA(image.Rect(0, 0, 100, 100)) // 40,000 bytes
	_ = c.Set(context.Background(), domaincache.StringKey("img1"), rgba)
	if got := c.(*lruCache).currentBytes; got != 40000 {
		t.Fatalf("expected *image.RGBA size 40000, got %d", got)
	}
}

func TestBytePoolConcurrentStress(t *testing.T) {
	p := NewBytePool(domaincache.PoolConfig{})
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			sizes := []int{1024, 8192, 32768, 131072}
			for i := 0; i < 200; i++ {
				sz := sizes[(id+i)%len(sizes)]
				buf := p.GetBytes(sz)
				if len(buf) != sz {
					t.Errorf("got len %d want %d", len(buf), sz)
					return
				}
				buf[0] = byte(id)
				p.PutBytes(buf)
			}
		}(g)
	}
	wg.Wait()
}

func BenchmarkBytePoolGetPut4KB(b *testing.B) {
	p := NewBytePool(domaincache.PoolConfig{})
	// Warm one entry in the pool.
	p.PutBytes(p.GetBytes(4096))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		buf := p.GetBytes(4096)
		p.PutBytes(buf)
	}
}

func BenchmarkBytePoolGetPut64KB(b *testing.B) {
	p := NewBytePool(domaincache.PoolConfig{})
	p.PutBytes(p.GetBytes(65536))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		buf := p.GetBytes(65536)
		p.PutBytes(buf)
	}
}
