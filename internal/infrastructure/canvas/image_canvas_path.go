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

func (c *ImageCanvas) renderPathEvenOdd() {
	commands := c.currentPath.GetCommands()
	if len(commands) == 0 {
		return
	}

	if c.fillPattern != nil {
		if c.renderPathFillPattern(commands, true) {
			return
		}
	}

	segments := c.buildTransformedPathSegments(commands)
	if len(segments) == 0 {
		return
	}

	c.renderPathEvenOddFromSegments(segments, colorToRGBA(c.fillColor))
}

func (c *ImageCanvas) renderPathEvenOddFromSegments(segments []lineSegment, fillColor color.RGBA) {
	minX, minY, maxX, maxY := segmentBounds(segments)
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

	tmpImg := image.NewRGBA(image.Rect(minX, minY, maxX, maxY))
	xs := make([]float64, 0, 16)
	for y := minY; y < maxY; y++ {
		xs = scanlineEvenOddCrossings(float64(y)+0.5, segments, xs[:0])
		if len(xs) < 2 {
			continue
		}
		dstRow := tmpImg.Pix[(y-minY)*tmpImg.Stride:]
		for i := 0; i+1 < len(xs); i += 2 {
			xStart := int(math.Ceil(xs[i] - 0.5))
			xEnd := int(math.Ceil(xs[i+1] - 0.5))
			if xStart < minX {
				xStart = minX
			}
			if xEnd > maxX {
				xEnd = maxX
			}
			for x := xStart; x < xEnd; x++ {
				di := (x - minX) * 4
				dstRow[di] = fillColor.R
				dstRow[di+1] = fillColor.G
				dstRow[di+2] = fillColor.B
				dstRow[di+3] = fillColor.A
			}
		}
	}

	c.drawTempImageWithClip(tmpImg)
}

func (c *ImageCanvas) createPathMask(commands []graphics.PathCommand, bounds image.Rectangle, evenOdd bool) *image.Alpha {
	if bounds.Dx() <= 0 || bounds.Dy() <= 0 {
		return nil
	}

	if evenOdd {
		segments := c.buildTransformedPathSegments(commands)
		if len(segments) == 0 {
			return nil
		}

		mask := image.NewAlpha(bounds)
		xs := make([]float64, 0, 16)
		for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
			xs = scanlineEvenOddCrossings(float64(y)+0.5, segments, xs[:0])
			if len(xs) < 2 {
				continue
			}
			dstRow := mask.Pix[(y-bounds.Min.Y)*mask.Stride:]
			for i := 0; i+1 < len(xs); i += 2 {
				xStart := int(math.Ceil(xs[i] - 0.5))
				xEnd := int(math.Ceil(xs[i+1] - 0.5))
				if xStart < bounds.Min.X {
					xStart = bounds.Min.X
				}
				if xEnd > bounds.Max.X {
					xEnd = bounds.Max.X
				}
				for x := xStart; x < xEnd; x++ {
					dstRow[x-bounds.Min.X] = 255
				}
			}
		}
		return mask
	}

	ras := vector.NewRasterizer(bounds.Dx(), bounds.Dy())
	c.tracePathToRasterizer(ras, commands, bounds.Min.X, bounds.Min.Y, true, bounds)
	mask := image.NewAlpha(bounds)
	if !c.drawRasterPathSafe(ras, mask, bounds, image.Opaque, image.Point{}, "createPathMask") {
		return nil
	}
	return mask
}

func scanlineEvenOddCrossings(py float64, segments []lineSegment, dst []float64) []float64 {
	for _, seg := range segments {
		y1 := seg.y1
		y2 := seg.y2
		if (y1 > py) == (y2 > py) {
			continue
		}
		xIntersect := seg.x1 + (py-y1)*(seg.x2-seg.x1)/(y2-y1)
		dst = append(dst, xIntersect)
	}
	// Insertion sort (tiny per-row crossing count)
	for i := 1; i < len(dst); i++ {
		v := dst[i]
		j := i - 1
		for j >= 0 && dst[j] > v {
			dst[j+1] = dst[j]
			j--
		}
		dst[j+1] = v
	}
	return dst
}

func (c *ImageCanvas) buildTransformedPathSegmentsWithTolerance(commands []graphics.PathCommand, tolerance float64) []lineSegment {
	segments := make([]lineSegment, 0, len(commands))
	yOrigin := c.canvasYOrigin()

	var curX, curY float64
	var startX, startY float64
	hasCurrent := false

	for _, command := range commands {
		switch cmd := command.(type) {
		case *graphics.MoveTo:
			tx, ty := c.transformPoint(cmd.X, cmd.Y)
			curX, curY = tx, yOrigin-ty
			startX, startY = curX, curY
			hasCurrent = true
		case *graphics.LineTo:
			if !hasCurrent {
				// Cairo behavior: lineto without current point acts as moveto
				tx, ty := c.transformPoint(cmd.X, cmd.Y)
				curX, curY = tx, yOrigin-ty
				startX, startY = curX, curY
				hasCurrent = true
				continue
			}
			tx, ty := c.transformPoint(cmd.X, cmd.Y)
			nextX, nextY := tx, yOrigin-ty
			segments = append(segments, lineSegment{x1: curX, y1: curY, x2: nextX, y2: nextY})
			curX, curY = nextX, nextY
		case *graphics.CurveTo:
			if !hasCurrent {
				// Cairo behavior: curveto without current point uses first control point as implicit moveto
				tx1, ty1 := c.transformPoint(cmd.X1, cmd.Y1)
				curX, curY = tx1, yOrigin-ty1
				startX, startY = curX, curY
				hasCurrent = true
			}
			tx1, ty1 := c.transformPoint(cmd.X1, cmd.Y1)
			tx2, ty2 := c.transformPoint(cmd.X2, cmd.Y2)
			tx3, ty3 := c.transformPoint(cmd.X3, cmd.Y3)
			c1x, c1y := tx1, yOrigin-ty1
			c2x, c2y := tx2, yOrigin-ty2
			endX, endY := tx3, yOrigin-ty3

			// Use adaptive flatness-based subdivision (à la Cairo) for accurate
			// curve positioning. Recursively subdivide until each sub-segment
			// deviates less than flatnessTolerance pixels from a straight line.
			segments = flattenCubicBezier(segments, curX, curY, c1x, c1y, c2x, c2y, endX, endY, tolerance, 0)
			curX, curY = endX, endY
		case *graphics.ClosePath:
			if !hasCurrent {
				continue
			}
			if curX != startX || curY != startY {
				segments = append(segments, lineSegment{x1: curX, y1: curY, x2: startX, y2: startY})
			}
			curX, curY = startX, startY
		}
	}

	return segments
}

// flatnessTolerance controls the maximum deviation (in pixels) allowed when
// approximating a cubic Bézier curve with line segments. Lower values produce
// more accurate curves at the cost of more segments. Cairo uses 0.1.
const flatnessTolerance = 0.1

// roundStrokeFlatnessTolerance tightens curve flattening for the round stroke
// outline path, which otherwise compounds approximation error at every join.
const roundStrokeFlatnessTolerance = 0.025

func (c *ImageCanvas) buildTransformedStrokeSegments(commands []graphics.PathCommand) []lineSegment {
	tolerance := flatnessTolerance
	if c.lineCap == 1 && c.lineJoin == 1 {
		tolerance = roundStrokeFlatnessTolerance
	}
	return c.buildTransformedPathSegmentsWithTolerance(commands, tolerance)
}

func (c *ImageCanvas) buildTransformedPathSegments(commands []graphics.PathCommand) []lineSegment {
	return c.buildTransformedPathSegmentsWithTolerance(commands, flatnessTolerance)
}

// flattenCubicBezier appends line segments approximating the cubic Bézier
// P0=(x0,y0), P1=(c1x,c1y), P2=(c2x,c2y), P3=(x3,y3) to segs, using
// recursive midpoint subdivision until the curve is flat enough.
// tolerance is the maximum allowed pixel deviation from a straight line.
// depth is capped at 16 (max 65,536 segments per curve) to prevent exponential OOM.
func flattenCubicBezier(segs []lineSegment, x0, y0, c1x, c1y, c2x, c2y, x3, y3, tolerance float64, depth int) []lineSegment {
	if math.IsNaN(x0) || math.IsInf(x0, 0) || math.IsNaN(y0) || math.IsInf(y0, 0) ||
		math.IsNaN(c1x) || math.IsInf(c1x, 0) || math.IsNaN(c1y) || math.IsInf(c1y, 0) ||
		math.IsNaN(c2x) || math.IsInf(c2x, 0) || math.IsNaN(c2y) || math.IsInf(c2y, 0) ||
		math.IsNaN(x3) || math.IsInf(x3, 0) || math.IsNaN(y3) || math.IsInf(y3, 0) {
		return segs
	}
	if depth >= 16 {
		segs = append(segs, lineSegment{x1: x0, y1: y0, x2: x3, y2: y3})
		return segs
	}

	// Cairo flatness test: measure deviation of control points from the chord.
	// ux, uy: deviation of P1 from the chord endpoint estimate
	// vx, vy: deviation of P2 from the chord endpoint estimate
	ux := 3*c1x - 2*x0 - x3
	uy := 3*c1y - 2*y0 - y3
	vx := 3*c2x - 2*x3 - x0
	vy := 3*c2y - 2*y3 - y0

	// Check flatness: if max(|u|², |v|²) ≤ 16 * tol², the curve is flat enough.
	uSq := ux*ux + uy*uy
	vSq := vx*vx + vy*vy
	maxSq := uSq
	if vSq > maxSq {
		maxSq = vSq
	}
	threshold := 16 * tolerance * tolerance
	if maxSq <= threshold {
		segs = append(segs, lineSegment{x1: x0, y1: y0, x2: x3, y2: y3})
		return segs
	}

	// Subdivide at t=0.5 using de Casteljau's algorithm.
	m01x := (x0 + c1x) * 0.5
	m01y := (y0 + c1y) * 0.5
	m12x := (c1x + c2x) * 0.5
	m12y := (c1y + c2y) * 0.5
	m23x := (c2x + x3) * 0.5
	m23y := (c2y + y3) * 0.5
	m012x := (m01x + m12x) * 0.5
	m012y := (m01y + m12y) * 0.5
	m123x := (m12x + m23x) * 0.5
	m123y := (m12y + m23y) * 0.5
	midX := (m012x + m123x) * 0.5
	midY := (m012y + m123y) * 0.5

	segs = flattenCubicBezier(segs, x0, y0, m01x, m01y, m012x, m012y, midX, midY, tolerance, depth+1)
	segs = flattenCubicBezier(segs, midX, midY, m123x, m123y, m23x, m23y, x3, y3, tolerance, depth+1)
	return segs
}

func pointInPathEvenOdd(px, py float64, segments []lineSegment) bool {
	inside := false

	for _, segment := range segments {
		y1 := segment.y1
		y2 := segment.y2
		if (y1 > py) == (y2 > py) {
			continue
		}
		xIntersect := segment.x1 + (py-y1)*(segment.x2-segment.x1)/(segment.y2-segment.y1)
		if px < xIntersect {
			inside = !inside
		}
	}

	return inside
}

func segmentBounds(segments []lineSegment) (minX, minY, maxX, maxY int) {
	if len(segments) == 0 {
		return 0, 0, 0, 0
	}

	minXF, minYF := segments[0].x1, segments[0].y1
	maxXF, maxYF := minXF, minYF

	for _, segment := range segments {
		for _, point := range [][2]float64{{segment.x1, segment.y1}, {segment.x2, segment.y2}} {
			if point[0] < minXF {
				minXF = point[0]
			}
			if point[0] > maxXF {
				maxXF = point[0]
			}
			if point[1] < minYF {
				minYF = point[1]
			}
			if point[1] > maxYF {
				maxYF = point[1]
			}
		}
	}

	return int(math.Floor(minXF)), int(math.Floor(minYF)), int(math.Ceil(maxXF)), int(math.Ceil(maxYF))
}
