//go:build !pdfgo_slim

//nolint:revive,errcheck // Java legacy parity aliases intentionally keep original exported naming and best-effort side effects.
package pdf

import (
	"context"
	"fmt"
	"strings"
)

// GetRenderedBitmap returns the requested value.
func (d *Document) GetRenderedBitmap(args ...interface{}) interface{} {
	return d.renderLegacyBitmap(false, args...)
}

// GetRenderedBitmapIfNRDSCached returns the requested value.
func (d *Document) GetRenderedBitmapIfNRDSCached(args ...interface{}) interface{} {
	if key, ok := d.nrdsTileKeyFromArgs(args...); ok {
		d.mu.RLock()
		cached := d.nrdsTileBitmap[key]
		d.mu.RUnlock()
		if cached != nil {
			return cached
		}
	}

	rendered := d.renderLegacyBitmap(false, args...)
	if rendered == nil {
		return nil
	}

	if key, ok := d.nrdsTileKeyFromArgs(args...); ok {
		d.mu.Lock()
		d.nrdsTileBitmap[key] = rendered
		d.nrdsTileData[key] = []byte("cached")
		d.nrdsTrimToLimitLocked()
		d.mu.Unlock()
	}
	return rendered
}

// GetRenderedBitmapIfParserLibraryCached returns the requested value.
func (d *Document) GetRenderedBitmapIfParserLibraryCached(args ...interface{}) interface{} {
	return d.GetRenderedBitmapIfNRDSCached(args...)
}

// GetRenderedSinglePageBitmap returns the requested value.
func (d *Document) GetRenderedSinglePageBitmap(args ...interface{}) interface{} {
	return d.renderLegacyBitmap(false, args...)
}

// GetRenderingStateForThumbnailSL returns the requested value.
func (d *Document) GetRenderingStateForThumbnailSL() int {
	if d.IsNowRenderingForThumbnail() {
		return 1
	}
	return 0
}

// GetRenderingStateSL returns the requested value.
func (d *Document) GetRenderingStateSL() int {
	if d.IsNowRendering() {
		return 1
	}
	return 0
}

// GetSubThreadThumbnailedBitmap returns the requested value.
func (d *Document) GetSubThreadThumbnailedBitmap(args ...interface{}) interface{} {
	return d.renderLegacyBitmap(true, args...)
}

// NrdsClearTileRenderDataSL is an exported API.
func (d *Document) NrdsClearTileRenderDataSL(_ float64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.nrdsTileData = make(map[string][]byte)
	d.nrdsTileBitmap = make(map[string]interface{})
}

// NrdsContainsTileRenderDataSL is an exported API.
func (d *Document) NrdsContainsTileRenderDataSL(args ...interface{}) bool {
	key, ok := d.nrdsTileKeyFromArgs(args...)
	if !ok {
		return false
	}

	d.mu.RLock()
	defer d.mu.RUnlock()
	_, dataOK := d.nrdsTileData[key]
	_, bitmapOK := d.nrdsTileBitmap[key]
	return dataOK || bitmapOK
}

// NrdsLookupTileRenderBitmapSL is an exported API.
func (d *Document) NrdsLookupTileRenderBitmapSL(args ...interface{}) bool {
	key, ok := d.nrdsTileKeyFromArgs(args...)
	if !ok {
		return false
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	_, exists := d.nrdsTileBitmap[key]
	return exists
}

// NrdsLookupTileRenderDataSL is an exported API.
func (d *Document) NrdsLookupTileRenderDataSL(args ...interface{}) bool {
	key, ok := d.nrdsTileKeyFromArgs(args...)
	if !ok {
		return false
	}
	d.mu.RLock()
	data, exists := d.nrdsTileData[key]
	d.mu.RUnlock()
	if !exists {
		return false
	}

	for i := range args {
		switch target := args[i].(type) {
		case []byte:
			copy(target, data)
		case *[]byte:
			if target != nil {
				*target = append((*target)[:0], data...)
			}
		}
	}
	return true
}

// NrdsRemoveTileRenderDataSL is an exported API.
func (d *Document) NrdsRemoveTileRenderDataSL(_ float64, pageNumber int) {
	d.mu.Lock()
	defer d.mu.Unlock()

	for key := range d.nrdsTileData {
		if strings.HasPrefix(key, fmt.Sprintf("p=%d|", pageNumber)) {
			delete(d.nrdsTileData, key)
			delete(d.nrdsTileBitmap, key)
		}
	}
}

// NrdsSetCacheCount is an exported API.
func (d *Document) NrdsSetCacheCount(primary, secondary, tertiary int) {
	limit := primary
	if secondary > limit {
		limit = secondary
	}
	if tertiary > limit {
		limit = tertiary
	}
	if limit < 0 {
		limit = 0
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	d.nrdsCacheLimit = limit
	d.nrdsTrimToLimitLocked()
}

// RenderSliceAndRegistNativeManageSL is an exported API.
func (d *Document) RenderSliceAndRegistNativeManageSL(args ...interface{}) {
	_ = d.GetRenderedBitmapIfNRDSCached(args...)
}

func (d *Document) renderLegacyBitmap(thumbnail bool, args ...interface{}) interface{} {
	pageIndex, ok := d.legacyRenderPageIndex(args...)
	if !ok {
		return nil
	}

	page, err := d.Page(pageIndex)
	if err != nil || page == nil {
		return nil
	}

	scale := 1.0
	for _, arg := range args {
		if value, ok := arg.(float64); ok && value > 0 {
			scale = value
			break
		}
	}

	d.startLegacyRendering(thumbnail)
	defer d.finishLegacyRendering(thumbnail)

	renderer := NewRenderer(DefaultRendererOptions())
	options := DefaultRenderOptions()
	options.Scale = scale
	image, err := renderer.RenderPage(context.Background(), page, options)
	if err != nil {
		return nil
	}
	return image
}

func (d *Document) legacyRenderPageIndex(args ...interface{}) (int, bool) {
	pageCount, err := d.PageCount()
	if err != nil || pageCount <= 0 {
		return 0, false
	}

	pageIndex := 0
	for _, arg := range args {
		value, ok := arg.(int)
		if !ok {
			continue
		}
		if value > 0 && value <= pageCount {
			pageIndex = value - 1
			return pageIndex, true
		}
		if value >= 0 && value < pageCount {
			pageIndex = value
			return pageIndex, true
		}
	}

	return pageIndex, true
}

func (d *Document) startLegacyRendering(thumbnail bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.nowRenderingCount++
	if thumbnail {
		d.nowThumbnailRenderCount++
	}
}

func (d *Document) finishLegacyRendering(thumbnail bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.nowRenderingCount > 0 {
		d.nowRenderingCount--
	}
	if thumbnail && d.nowThumbnailRenderCount > 0 {
		d.nowThumbnailRenderCount--
	}
}

func (d *Document) nrdsTileKeyFromArgs(args ...interface{}) (string, bool) {
	if len(args) == 0 {
		return "", false
	}

	pageNumber := 0
	zoom := 1.0
	coords := make([]int, 0, 4)

	for i := range args {
		switch value := args[i].(type) {
		case int:
			if pageNumber == 0 {
				pageNumber = value
				continue
			}
			coords = append(coords, value)
		case float64:
			if zoom == 1.0 {
				zoom = value
			}
		}
	}
	if pageNumber == 0 {
		return "", false
	}

	if zoom <= 0 {
		zoom = 1
	}
	for len(coords) < 4 {
		coords = append(coords, 0)
	}
	return fmt.Sprintf(
		"p=%d|z=%.4f|x=%d|y=%d|w=%d|h=%d",
		pageNumber,
		zoom,
		coords[0], coords[1], coords[2], coords[3],
	), true
}

func (d *Document) nrdsTrimToLimitLocked() {
	limit := d.nrdsCacheLimit
	if limit <= 0 {
		return
	}

	for len(d.nrdsTileBitmap) > limit {
		for key := range d.nrdsTileBitmap {
			delete(d.nrdsTileBitmap, key)
			delete(d.nrdsTileData, key)
			break
		}
	}
}
