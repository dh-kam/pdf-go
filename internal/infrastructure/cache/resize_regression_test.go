package cache

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	domaincache "github.com/dh-kam/pdf-go/internal/domain/cache"
)

func TestLRUCacheResizeNegativeCapacityDoesNotHang(t *testing.T) {
	c := NewLRUCache(domaincache.CacheConfig{
		MaxSize:         8,
		TTL:             time.Minute,
		CleanupInterval: -1,
	})
	require.NoError(t, c.Set(context.Background(), domaincache.StringKey("k1"), []byte("hello")))
	require.NoError(t, c.Resize(context.Background(), -100))
	require.Equal(t, 0, c.Size())
}

func TestBytePoolCustomPutBytesReusesPool(t *testing.T) {
	calls := 0
	p := NewBytePool(domaincache.PoolConfig{
		NewFunc: func() interface{} {
			calls++
			return make([]byte, 128)
		},
	})
	buf := p.GetBytes(64)
	require.Len(t, buf, 64)
	p.PutBytes(buf)
	buf2 := p.GetBytes(64)
	require.Len(t, buf2, 64)
	require.Equal(t, 1, calls, "expected returned custom buffer to be reused")
}
