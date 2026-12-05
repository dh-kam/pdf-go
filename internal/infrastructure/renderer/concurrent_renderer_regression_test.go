package renderer

import (
	"context"
	"runtime"
	"testing"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
	domainrenderer "github.com/dh-kam/pdf-go/internal/domain/renderer"
)

func TestConcurrentRendererBoundedGoroutineFanout(t *testing.T) {
	r := NewConcurrentRenderer(RendererOptions{MaxWorkers: 4})
	doc := &entity.Document{}

	// Empty slice returns an immediately closed channel.
	emptyCh := r.RenderPages(context.Background(), doc, nil, domainrenderer.RenderOptions{})
	count := 0
	for range emptyCh {
		count++
	}
	if count != 0 {
		t.Fatalf("expected 0 results for empty pageNumbers, got %d", count)
	}

	// Cancelled context across 500 pages must NOT spawn 500 goroutines.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	pages := make([]int, 500)
	for i := range pages {
		pages[i] = i + 1
	}

	beforeG := runtime.NumGoroutine()
	resCh := r.RenderPages(ctx, doc, pages, domainrenderer.RenderOptions{})
	peakDelta := runtime.NumGoroutine() - beforeG

	got := 0
	for res := range resCh {
		got++
		if res.Error == nil {
			t.Fatalf("expected context canceled error for page %d", res.PageNum)
		}
	}
	if got != len(pages) {
		t.Fatalf("expected %d results, got %d", len(pages), got)
	}
	if peakDelta > 32 {
		t.Fatalf("unbounded goroutine fan-out detected: delta=%d for maxWorkers=4", peakDelta)
	}
}
