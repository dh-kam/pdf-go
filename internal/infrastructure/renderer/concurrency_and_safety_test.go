package renderer

import (
	"context"
	"math"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
	domainrenderer "github.com/dh-kam/pdf-go/internal/domain/renderer"
	"github.com/dh-kam/pdf-go/internal/infrastructure/canvas"
)

func TestConcurrentRendererStatsRaceFreeAndClosable(t *testing.T) {
	r := NewConcurrentRenderer(RendererOptions{
		MaxWorkers: 2,
		CacheSize:  4,
	})
	defer func() {
		require.NoError(t, r.Close())
	}()

	page := entity.NewTestPage()
	opts := domainrenderer.DefaultRenderOptions()
	opts.EnableCache = true

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, err := r.RenderPage(context.Background(), page, opts)
			assert.NoError(t, err)
		}()
		go func() {
			defer wg.Done()
			_ = r.Stats()
		}()
	}
	wg.Wait()
}

func TestAnnotationInheritedObjectHandlesParentCycle(t *testing.T) {
	dictA := entity.NewDict()
	dictB := entity.NewDict()
	dictA.Set(entity.Name("Parent"), dictB)
	dictB.Set(entity.Name("Parent"), dictA)

	got := annotationInheritedObject(nil, dictA, entity.Name("FT"))
	assert.Nil(t, got)
}

func TestSquigglyAnnotationGuardsNonFiniteAndHugeQuads(t *testing.T) {
	assert.False(t, annotationIsVisible(nil))
	assert.False(t, annotationIsVisible(entity.NewAnnotation(nil)))

	doc := entity.NewDocument(nil)
	page := entity.NewPage(doc, entity.NewDict(), entity.NewRef(1, 0), 0)
	dict := entity.NewDict()
	dict.Set(entity.Name("Rect"), entity.NewArray(
		entity.NewReal(0), entity.NewReal(0), entity.NewReal(100), entity.NewReal(20),
	))
	dict.Set(entity.Name("QuadPoints"), entity.NewArray(
		entity.NewReal(math.NaN()), entity.NewReal(10),
		entity.NewReal(100), entity.NewReal(10),
		entity.NewReal(0), entity.NewReal(0),
		entity.NewReal(math.Inf(1)), entity.NewReal(0),
	))
	annot := entity.NewAnnotation(dict)
	c := canvas.NewCanvas(100, 20, canvas.BackendSplash)
	assert.NotPanics(t, func() {
		_ = renderTextMarkupAnnotation(page, c, [6]float64{1, 0, 0, 1, 0, 0}, "Squiggly", annot)
	})
}
