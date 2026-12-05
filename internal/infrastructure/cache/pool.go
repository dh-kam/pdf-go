// Package cache provides object pool implementations.
package cache

import (
	"sync"

	domaincache "github.com/dh-kam/pdf-go/internal/domain/cache"
)

var bytePoolBucketSizes = [...]int{
	4 << 10,   // 4KB
	16 << 10,  // 16KB
	64 << 10,  // 64KB
	256 << 10, // 256KB
	1 << 20,   // 1MB
}

type pooledBytes struct {
	b []byte
}

func bytePoolBucketIndexForSize(size int) int {
	for i, capSize := range bytePoolBucketSizes {
		if size <= capSize {
			return i
		}
	}
	return -1
}

func bytePoolBucketIndexForCap(c int) int {
	for i := len(bytePoolBucketSizes) - 1; i >= 0; i-- {
		if c >= bytePoolBucketSizes[i] {
			if c > bytePoolBucketSizes[len(bytePoolBucketSizes)-1] {
				return -1
			}
			return i
		}
	}
	return -1
}

// bytePool implements a size-classed pool of byte slices without per-Put slice-header escapes.
type bytePool struct {
	customPool  sync.Pool
	hasCustom   bool
	buckets     [len(bytePoolBucketSizes)]sync.Pool
	wrapperPool sync.Pool
	minSize     int
	maxSize     int
}

// NewBytePool creates a new byte pool.
func NewBytePool(config domaincache.PoolConfig) domaincache.BytePool {
	if config.MinSize <= 0 {
		config.MinSize = 10
	}
	if config.MaxSize <= 0 {
		config.MaxSize = 1000
	}

	p := &bytePool{
		hasCustom: config.NewFunc != nil,
		minSize:   config.MinSize,
		maxSize:   config.MaxSize,
	}

	p.wrapperPool.New = func() interface{} {
		return &pooledBytes{}
	}

	if config.NewFunc != nil {
		p.customPool.New = config.NewFunc
	} else {
		p.customPool.New = func() interface{} {
			return make([]byte, bytePoolBucketSizes[0])
		}
	}

	return p
}

// Get retrieves a byte slice from the pool.
func (p *bytePool) Get() interface{} {
	return p.customPool.Get()
}

// Put returns an item to the pool.
func (p *bytePool) Put(item interface{}) {
	if item == nil {
		return
	}
	p.customPool.Put(item)
}

// New creates a new byte slice.
func (p *bytePool) New() interface{} {
	return make([]byte, bytePoolBucketSizes[0])
}

// Size returns -1 because sync.Pool does not expose exact item counts.
func (p *bytePool) Size() int {
	return -1
}

// GetBytes retrieves a byte slice of at least the given size from the matching size class.
func (p *bytePool) GetBytes(size int) []byte {
	if size < 0 {
		size = 0
	}
	if p.hasCustom {
		buf := p.customPool.Get()
		if b, ok := buf.([]byte); ok && cap(b) >= size {
			return b[:size]
		}
		if b, ok := buf.(*[]byte); ok && b != nil && cap(*b) >= size {
			return (*b)[:size]
		}
		return make([]byte, size)
	}

	idx := bytePoolBucketIndexForSize(size)
	if idx < 0 {
		return make([]byte, size)
	}
	if v := p.buckets[idx].Get(); v != nil {
		w := v.(*pooledBytes)
		b := w.b
		w.b = nil
		p.wrapperPool.Put(w)
		if cap(b) >= size {
			return b[:size]
		}
	}
	return make([]byte, size, bytePoolBucketSizes[idx])
}

// PutBytes returns a byte slice to its matching size-class bucket without heap-escaping &buf.
func (p *bytePool) PutBytes(buf []byte) {
	c := cap(buf)
	if c < bytePoolBucketSizes[0] || c > bytePoolBucketSizes[len(bytePoolBucketSizes)-1] {
		return
	}
	if p.hasCustom {
		w := p.wrapperPool.Get().(*pooledBytes)
		w.b = buf[:0]
		p.buckets[bytePoolBucketIndexForCap(c)].Put(w)
		return
	}
	idx := bytePoolBucketIndexForCap(c)
	if idx < 0 {
		return
	}
	w := p.wrapperPool.Get().(*pooledBytes)
	w.b = buf[:0]
	p.buckets[idx].Put(w)
}

// bufferPool implements a sync.Pool wrapper for buffer slices.
type bufferPool struct {
	pool sync.Pool
}

// NewBufferPool creates a new buffer pool.
func NewBufferPool() domaincache.Pool {
	return &bufferPool{
		pool: sync.Pool{
			New: func() interface{} {
				return make([]byte, 0, 4096)
			},
		},
	}
}

// Get retrieves an object from the pool.
func (p *bufferPool) Get() interface{} {
	return p.pool.Get()
}

// Put returns an object to the pool.
func (p *bufferPool) Put(item interface{}) {
	p.pool.Put(item)
}

// New creates a new object.
func (p *bufferPool) New() interface{} {
	return make([]byte, 0, 4096)
}

// Size returns the number of objects in the pool.
func (p *bufferPool) Size() int {
	// sync.Pool doesn't expose size
	return -1
}
