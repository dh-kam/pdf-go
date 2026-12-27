//go:build !pdfgo_slim

//revive:disable:exported
//nolint:unused
package canvas

import (
	"image"
	"image/color"

	"math"

	"golang.org/x/image/vector"

	"github.com/dh-kam/pdf-go/internal/domain/graphics"
)

func (c *ImageCanvas) tracePathToRasterizer(
	ras *vector.Rasterizer,
	commands []graphics.PathCommand,
	offsetX int,
	offsetY int,
	applyTransform bool,
	bounds image.Rectangle,
) {
	heightF := c.canvasYOrigin()
	widthF := float64(bounds.Dx())
	traceHeightF := float64(bounds.Dy())
	ox := float64(offsetX)
	oy := float64(offsetY)
	hasCurrent := false

	toLocalXY := func(x, y float64) (float32, float32) {
		if applyTransform {
			tx, ty := c.transformPoint(x, y)
			localX := tx - ox
			localY := heightF - ty - oy
			if localX < 0 {
				localX = 0
			}
			if localX > widthF {
				localX = widthF
			}
			if localY < 0 {
				localY = 0
			}
			if localY > traceHeightF {
				localY = traceHeightF
			}
			return float32(localX), float32(localY)
		}
		// applyTransform=false: coordinates are already in canvas space (Y-down)
		// No Y-flip needed
		localX := x - ox
		localY := y - oy
		if localX < 0 {
			localX = 0
		}
		if localX > widthF {
			localX = widthF
		}
		if localY < 0 {
			localY = 0
		}
		if localY > traceHeightF {
			localY = traceHeightF
		}
		return float32(localX), float32(localY)
	}

	for _, command := range commands {
		switch cmd := command.(type) {
		case *graphics.MoveTo:
			x, y := toLocalXY(cmd.X, cmd.Y)
			ras.MoveTo(x, y)
			hasCurrent = true
		case *graphics.LineTo:
			if !hasCurrent {
				// Cairo behavior: lineto without current point acts as moveto
				x, y := toLocalXY(cmd.X, cmd.Y)
				ras.MoveTo(x, y)
				hasCurrent = true
				continue
			}
			x, y := toLocalXY(cmd.X, cmd.Y)
			ras.LineTo(x, y)
		case *graphics.CurveTo:
			if !hasCurrent {
				// Cairo behavior: curveto without current point uses first control point as implicit moveto
				c1x, c1y := toLocalXY(cmd.X1, cmd.Y1)
				ras.MoveTo(c1x, c1y)
				hasCurrent = true
			}
			c1x, c1y := toLocalXY(cmd.X1, cmd.Y1)
			c2x, c2y := toLocalXY(cmd.X2, cmd.Y2)
			endX, endY := toLocalXY(cmd.X3, cmd.Y3)
			ras.CubeTo(c1x, c1y, c2x, c2y, endX, endY)
		case *graphics.ClosePath:
			if !hasCurrent {
				continue
			}
			ras.ClosePath()
		}
	}
}

func (c *ImageCanvas) renderStrokeSegments(segments []lineSegment, stroke color.RGBA, lineWidth float64) {
	if lineWidth <= 0 {
		return
	}
	if len(segments) == 0 {
		return
	}
	if c.renderRoundCapJoinStrokeOutlines(segments, stroke, lineWidth) {
		return
	}

	subpaths := splitStrokeSegmentSubpaths(segments)
	fallbackSegments := make([]lineSegment, 0, len(segments))
	specializedOutlines := make([][]strokePoint, 0)
	for _, subpath := range subpaths {
		outlines := c.openMiterStrokeSubpathOutlines(subpath, lineWidth)
		if len(outlines) > 0 {
			specializedOutlines = append(specializedOutlines, outlines...)
			continue
		}
		fallbackSegments = append(fallbackSegments, subpath.segments...)
	}
	if len(specializedOutlines) > 0 {
		c.renderStrokeOutlines(specializedOutlines, stroke)
	}
	if len(fallbackSegments) == 0 {
		return
	}

	minX, minY, maxX, maxY := segmentBounds(fallbackSegments)
	pad := int(math.Ceil(lineWidth/2.0)) + 2
	minX -= pad
	minY -= pad
	maxX += pad
	maxY += pad
	if minX < 0 {
		minX = 0
	}
	if minY < 0 {
		minY = 0
	}
	if maxX > c.width {
		maxX = c.width
	}
	if maxY > c.height {
		maxY = c.height
	}
	if minX >= maxX || minY >= maxY {
		return
	}

	tmpRect := image.Rect(minX, minY, maxX, maxY)
	tmpImg := image.NewRGBA(tmpRect)
	stroke = premultiplyColor(stroke)

	// Track which fallback segments are 1-segment subpaths so butt-cap clipping
	// can be safely applied at both endpoints. For multi-segment subpaths the
	// internal join points must remain unclipped to avoid gaps at miter joins.
	soloEndpoint := make(map[int]bool, len(fallbackSegments))
	idx := 0
	for _, subpath := range subpaths {
		// Skip subpaths consumed by openMiterStrokeSubpathOutlines specialization.
		if c.openMiterStrokeSubpathOutlinesConsumed(subpath, lineWidth) {
			continue
		}
		if len(subpath.segments) == 1 {
			soloEndpoint[idx] = true
		}
		idx += len(subpath.segments)
	}
	for i, s := range fallbackSegments {
		cap := c.lineCap
		if !soloEndpoint[i] {
			// Treat segment as joined at both ends → use round-cap-equivalent
			// (which is harmless since adjacent segment overlaps it at the join).
			cap = 1
		}
		drawLineSegment(tmpImg, s.x1, s.y1, s.x2, s.y2, stroke, lineWidth, cap)
	}

	c.drawTempImageWithClip(tmpImg)
}

func (c *ImageCanvas) openMiterStrokeSubpathOutlines(subpath strokeSegmentSubpath, lineWidth float64) [][]strokePoint {
	if subpath.closed {
		return nil
	}
	if !c.shouldRenderOpenMiterStrokeOutlines(subpath.segments, lineWidth) {
		return nil
	}
	outline, ok := buildOpenMiterJoinStrokeOutline(subpath.segments, lineWidth/2, c.miterLimit)
	if !ok {
		return nil
	}
	return [][]strokePoint{outline}
}

func (c *ImageCanvas) openMiterStrokeSubpathOutlinesConsumed(subpath strokeSegmentSubpath, lineWidth float64) bool {
	if subpath.closed {
		return false
	}
	if !c.shouldRenderOpenMiterStrokeOutlines(subpath.segments, lineWidth) {
		return false
	}
	_, ok := buildOpenMiterJoinStrokeOutline(subpath.segments, lineWidth/2, c.miterLimit)
	return ok
}

func (c *ImageCanvas) renderRoundCapJoinStrokeOutlines(segments []lineSegment, stroke color.RGBA, lineWidth float64) bool {
	if !c.shouldRenderRoundCapJoinStrokeOutlines(segments, lineWidth) {
		return false
	}

	outlines := buildRoundCapJoinStrokeOutlines(segments, lineWidth/2)
	if len(outlines) == 0 {
		return false
	}
	return c.renderStrokeOutlines(outlines, stroke)
}

func (c *ImageCanvas) renderStrokeOutlines(outlines [][]strokePoint, stroke color.RGBA) bool {
	minX, minY := math.MaxFloat64, math.MaxFloat64
	maxX, maxY := -math.MaxFloat64, -math.MaxFloat64
	for _, outline := range outlines {
		for _, point := range outline {
			if point.x < minX {
				minX = point.x
			}
			if point.x > maxX {
				maxX = point.x
			}
			if point.y < minY {
				minY = point.y
			}
			if point.y > maxY {
				maxY = point.y
			}
		}
	}

	bounds := image.Rect(
		int(math.Max(0, math.Floor(minX-2))),
		int(math.Max(0, math.Floor(minY-2))),
		int(math.Min(float64(c.width), math.Ceil(maxX+2))),
		int(math.Min(float64(c.height), math.Ceil(maxY+2))),
	)
	if bounds.Empty() {
		return true
	}

	if tmpImg, ok := rasterizePopplerAAOutlines(outlines, bounds, stroke, c.width, c.height); ok {
		c.drawTempImageWithClip(tmpImg)
		return true
	}

	ras := vector.NewRasterizer(bounds.Dx(), bounds.Dy())
	for _, outline := range outlines {
		if len(outline) == 0 {
			continue
		}
		ras.MoveTo(float32(outline[0].x-float64(bounds.Min.X)), float32(outline[0].y-float64(bounds.Min.Y)))
		for _, point := range outline[1:] {
			ras.LineTo(float32(point.x-float64(bounds.Min.X)), float32(point.y-float64(bounds.Min.Y)))
		}
		ras.ClosePath()
	}

	tmpImg := image.NewRGBA(bounds)
	if !c.drawRasterPathSafe(ras, tmpImg, tmpImg.Bounds(), &image.Uniform{stroke}, image.Point{}, "renderRoundCapJoinStrokeOutlines") {
		return false
	}
	c.drawTempImageWithClip(tmpImg)
	return true
}

func (c *ImageCanvas) shouldRenderRoundCapJoinStrokeOutlines(segments []lineSegment, lineWidth float64) bool {
	if lineWidth <= 0 {
		return false
	}
	if len(segments) < 2 {
		return false
	}
	if len(c.dashPattern) != 0 {
		return false
	}
	if c.lineCap != 1 || c.lineJoin != 1 {
		return false
	}
	return !strokeSegmentsAreAxisAligned(segments)
}

func (c *ImageCanvas) shouldRenderOpenMiterStrokeOutlines(segments []lineSegment, lineWidth float64) bool {
	if lineWidth <= 0 {
		return false
	}
	if len(segments) < 2 {
		return false
	}
	if len(c.dashPattern) != 0 {
		return false
	}
	if c.lineCap != 0 || c.lineJoin != 0 {
		return false
	}
	return !strokeSegmentsAreAxisAligned(segments)
}

func (c *ImageCanvas) renderClosedStrokeOutlines(debugLabel string, commands []graphics.PathCommand, stroke color.RGBA, lineWidth float64) bool {
	if lineWidth <= 0 {
		return false
	}
	subpaths, ok := c.buildClosedLinearStrokeSubpaths(commands)
	if !ok || len(subpaths) == 0 {
		return false
	}

	outlines := make([][]strokePoint, 0, len(subpaths)*2)
	for _, subpath := range subpaths {
		left, right, ok := c.closedStrokeOutlineSides(subpath.points, lineWidth)
		if !ok {
			return false
		}
		left = c.transformStrokeOutlinePoints(left)
		right = c.transformStrokeOutlinePoints(right)
		if math.Abs(strokePolygonArea(right)) > math.Abs(strokePolygonArea(left)) {
			left, right = right, left
		}
		outlines = append(outlines, left, reverseStrokePoints(right))
	}
	if len(outlines) == 0 {
		return false
	}
	// Capture the pre-strokeAdjust outlines so the strokeNarrow integer-quad
	// fast path can verify the snap-rounding produces a non-degenerate ring
	// (outer strictly contains inner after rounding). When the original
	// outlines round to outer == inner the snap collapses the ring; we must
	// fall back to the AA scanner in that case.
	preAdjustOutlines := outlines
	outlines = strokeAdjustAxisAlignedOutlines(outlines)

	minX, minY := math.MaxFloat64, math.MaxFloat64
	maxX, maxY := -math.MaxFloat64, -math.MaxFloat64
	for _, outline := range outlines {
		for _, point := range outline {
			if point.x < minX {
				minX = point.x
			}
			if point.x > maxX {
				maxX = point.x
			}
			if point.y < minY {
				minY = point.y
			}
			if point.y > maxY {
				maxY = point.y
			}
		}
	}

	bounds := image.Rect(
		int(math.Max(0, math.Floor(minX-2))),
		int(math.Max(0, math.Floor(minY-2))),
		int(math.Min(float64(c.width), math.Ceil(maxX+2))),
		int(math.Min(float64(c.height), math.Ceil(maxY+2))),
	)
	if bounds.Empty() {
		return true
	}

	// Poppler strokeAdjust path: when the closed-stroke outlines describe a
	// pair of integer-aligned outer + inner axis-aligned rectangles (the
	// result of stroking a single rectangle after strokeAdjustAxisAlignedOutlines
	// rounded every point to integer device coordinates), Poppler renders the
	// ring as four independent integer-aligned bars (one per edge), each
	// filled with full alpha. There is no inner-edge AA bleed because every
	// boundary lies on an integer pixel row/column. Match that behavior with
	// a direct integer-rect fill instead of routing through the AA-supersampled
	// scanner, which otherwise emits a faint AA tail across the inside of the
	// ring at the supersample row coinciding with the inner top/bottom edge.
	if tmpImg, ok := rasterizeStrokeNarrowAxisAlignedQuads(outlines, preAdjustOutlines, bounds, stroke); ok {
		c.drawTempImageWithClip(tmpImg)
		return true
	}

	if tmpImg, ok := rasterizePopplerAAOutlines(outlines, bounds, stroke, c.width, c.height); ok {
		c.drawTempImageWithClip(tmpImg)
		return true
	}

	ras := vector.NewRasterizer(bounds.Dx(), bounds.Dy())
	for _, outline := range outlines {
		if len(outline) == 0 {
			continue
		}
		ras.MoveTo(float32(outline[0].x-float64(bounds.Min.X)), float32(outline[0].y-float64(bounds.Min.Y)))
		for _, point := range outline[1:] {
			ras.LineTo(float32(point.x-float64(bounds.Min.X)), float32(point.y-float64(bounds.Min.Y)))
		}
		ras.ClosePath()
	}

	tmpImg := image.NewRGBA(bounds)
	if !c.drawRasterPathSafe(ras, tmpImg, tmpImg.Bounds(), &image.Uniform{stroke}, image.Point{}, "renderClosedStrokeOutlines") {
		return false
	}
	c.drawTempImageWithClip(tmpImg)
	return true
}

func (c *ImageCanvas) buildClosedLinearStrokeSubpaths(commands []graphics.PathCommand) ([]closedStrokeSubpath, bool) {
	subpaths := make([]closedStrokeSubpath, 0, 1)
	current := make([]strokePoint, 0, len(commands))
	hasCurrent := false
	closed := false

	flush := func() bool {
		if len(current) == 0 {
			return true
		}
		if !closed || len(current) < 2 {
			return false
		}
		points := append([]strokePoint(nil), current...)
		subpaths = append(subpaths, closedStrokeSubpath{points: points})
		current = current[:0]
		hasCurrent = false
		closed = false
		return true
	}

	for _, command := range commands {
		switch cmd := command.(type) {
		case *graphics.MoveTo:
			if !flush() {
				return nil, false
			}
			current = append(current, strokePoint{x: cmd.X, y: cmd.Y})
			hasCurrent = true
		case *graphics.LineTo:
			point := strokePoint{x: cmd.X, y: cmd.Y}
			if !hasCurrent {
				current = append(current, point)
				hasCurrent = true
				continue
			}
			current = append(current, point)
		case *graphics.CurveTo:
			return nil, false
		case *graphics.ClosePath:
			if !hasCurrent {
				continue
			}
			if len(current) > 1 {
				closed = true
				if !flush() {
					return nil, false
				}
			}
		}
	}
	if !flush() {
		return nil, false
	}
	return subpaths, len(subpaths) > 0
}

func (c *ImageCanvas) transformStrokeOutlinePoints(points []strokePoint) []strokePoint {
	out := make([]strokePoint, len(points))
	yOrigin := c.canvasYOrigin()
	for index, point := range points {
		tx, ty := c.transformPoint(point.x, point.y)
		out[index] = strokePoint{x: tx, y: yOrigin - ty}
	}
	return out
}

func (c *ImageCanvas) closedStrokeOutlineSides(points []strokePoint, lineWidth float64) ([]strokePoint, []strokePoint, bool) {
	cleaned := removeDuplicateStrokeClosure(points)
	if len(cleaned) < 2 {
		return nil, nil, false
	}

	halfWidth := lineWidth / 2
	miterLimit := c.miterLimit
	if miterLimit <= 0 {
		miterLimit = 10
	}

	left := make([]strokePoint, len(cleaned))
	right := make([]strokePoint, len(cleaned))
	for index := range cleaned {
		prev := cleaned[(index+len(cleaned)-1)%len(cleaned)]
		cur := cleaned[index]
		next := cleaned[(index+1)%len(cleaned)]

		leftPoint, ok := strokeMiterPoint(prev, cur, next, halfWidth, 1, miterLimit)
		if !ok {
			return nil, nil, false
		}
		rightPoint, ok := strokeMiterPoint(prev, cur, next, halfWidth, -1, miterLimit)
		if !ok {
			return nil, nil, false
		}
		left[index] = leftPoint
		right[index] = rightPoint
	}
	return left, right, true
}

func (c *ImageCanvas) effectiveStrokeWidth() float64 {
	if c.lineWidth <= 0 {
		return c.lineWidth
	}
	return c.lineWidth * c.effectiveStrokeScale()
}

func (c *ImageCanvas) effectiveStrokeScale() float64 {
	scaleX := math.Hypot(c.transform[0], c.transform[1])
	scaleY := math.Hypot(c.transform[2], c.transform[3])

	switch {
	case scaleX > 0 && scaleY > 0:
		return (scaleX + scaleY) / 2
	case scaleX > 0:
		return scaleX
	case scaleY > 0:
		return scaleY
	default:
		return 1
	}
}

func (c *ImageCanvas) applyDashPattern(segments []lineSegment) []lineSegment {
	pattern, phase, ok := c.effectiveDashPattern()
	if !ok || len(segments) == 0 {
		return segments
	}

	index := 0
	draw := true
	remaining := pattern[index]
	advance := func() {
		index = (index + 1) % len(pattern)
		draw = !draw
		remaining = pattern[index]
	}

	for phase > 1e-9 {
		if remaining <= 1e-9 {
			advance()
			continue
		}
		step := math.Min(remaining, phase)
		remaining -= step
		phase -= step
		if remaining <= 1e-9 {
			advance()
		}
	}

	const maxDashedSegments = 1 << 20
	dashed := make([]lineSegment, 0, len(segments))
	for _, segment := range segments {
		length := segment.length()
		if math.IsNaN(length) || math.IsInf(length, 0) || length <= 1e-9 {
			continue
		}

		consumed := 0.0
		for consumed < length-1e-9 && len(dashed) < maxDashedSegments {
			if remaining <= 1e-9 {
				advance()
				continue
			}
			step := math.Min(remaining, length-consumed)
			nextConsumed := consumed + step
			if nextConsumed <= consumed {
				break
			}
			if draw && step > 1e-9 {
				startT := consumed / length
				endT := nextConsumed / length
				dashed = append(dashed, segment.slice(startT, endT))
			}
			consumed = nextConsumed
			remaining -= step
			if remaining <= 1e-9 {
				advance()
			}
		}
	}

	return dashed
}

func (c *ImageCanvas) effectiveDashPattern() ([]float64, float64, bool) {
	if len(c.dashPattern) == 0 {
		return nil, 0, false
	}

	scale := c.effectiveStrokeScale()
	if math.IsNaN(scale) || math.IsInf(scale, 0) || scale <= 0 {
		scale = 1
	}

	pattern := make([]float64, 0, len(c.dashPattern)*2)
	total := 0.0
	maxEntry := 0.0
	for _, entry := range c.dashPattern {
		if math.IsNaN(entry) || math.IsInf(entry, 0) {
			return nil, 0, false
		}
		length := math.Abs(entry) * scale
		if length > maxEntry {
			maxEntry = length
		}
		pattern = append(pattern, length)
		total += length
	}
	if len(pattern)%2 == 1 {
		dup := append([]float64(nil), pattern...)
		pattern = append(pattern, dup...)
		total *= 2
	}
	if total <= 1e-9 || maxEntry <= 1e-9 || math.IsInf(total, 0) {
		return nil, 0, false
	}

	phase := 0.0
	if !math.IsNaN(c.dashPhase) && !math.IsInf(c.dashPhase, 0) {
		phase = math.Mod(math.Abs(c.dashPhase)*scale, total)
	}
	return pattern, phase, true
}
