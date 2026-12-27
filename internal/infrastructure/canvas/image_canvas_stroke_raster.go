//go:build !pdfgo_slim

//revive:disable:exported
//nolint:unused
package canvas

import (
	"image"
	"image/color"

	"math"
	"sort"
)

func drawLineSegment(dst *image.RGBA, x1, y1, x2, y2 float64, col color.RGBA, width float64, lineCap int) {
	// For thin axis-aligned strokes, snap center to nearest pixel center and
	// width to integer to match Cairo's hint_metrics behavior. For butt-capped
	// thin strokes we also snap endpoints in the stroke direction to match
	// Poppler's strokeAdjust-on behavior (eliminates sub-pixel AA at endpoints).
	const thinStrokeThreshold = 1.5
	// Track original (pre-snap) endpoints for axis-aligned BUTT bleed.
	origX1, origX2, origY1, origY2 := x1, y1, x2, y2
	thinAxisAlignedHorizontal := false
	thinAxisAlignedVertical := false
	if width < thinStrokeThreshold {
		dx := math.Abs(x2 - x1)
		dy := math.Abs(y2 - y1)
		if dy < 0.5 && dx > dy { // horizontal
			cy := (y1 + y2) / 2.0
			snapped := math.Round(cy-0.5) + 0.5
			y1, y2 = snapped, snapped
			width = math.Max(1.0, math.Round(width))
			if lineCap == 0 {
				x1 = math.Round(x1)
				x2 = math.Round(x2)
				thinAxisAlignedHorizontal = true
			}
		} else if dx < 0.5 && dy > dx { // vertical
			cx := (x1 + x2) / 2.0
			snapped := math.Round(cx-0.5) + 0.5
			x1, x2 = snapped, snapped
			width = math.Max(1.0, math.Round(width))
			if lineCap == 0 {
				y1 = math.Round(y1)
				y2 = math.Round(y2)
				thinAxisAlignedVertical = true
			}
		}
	}

	radius := width / 2
	if radius <= 0 {
		return
	}

	// Cap extension beyond endpoints: 0 for butt, radius for round/square.
	endExtend := radius
	if lineCap == 0 {
		endExtend = 0
	}
	minX := int(math.Floor(math.Min(x1, x2) - endExtend - 1))
	maxX := int(math.Ceil(math.Max(x1, x2) + endExtend + 1))
	minY := int(math.Floor(math.Min(y1, y2) - endExtend - 1))
	maxY := int(math.Ceil(math.Max(y1, y2) + endExtend + 1))

	b := dst.Bounds()
	if minX < b.Min.X {
		minX = b.Min.X
	}
	if minY < b.Min.Y {
		minY = b.Min.Y
	}
	if maxX > b.Max.X {
		maxX = b.Max.X
	}
	if maxY > b.Max.Y {
		maxY = b.Max.Y
	}
	if minX >= maxX || minY >= maxY {
		return
	}

	butt := lineCap == 0
	segDX := x2 - x1
	segDY := y2 - y1
	segLenSq := segDX*segDX + segDY*segDY
	for y := minY; y < maxY; y++ {
		for x := minX; x < maxX; x++ {
			const aaSize = 4
			coverageCount := 0
			for yy := 0; yy < aaSize; yy++ {
				py := float64(y) + (float64(yy)+0.5)/aaSize
				for xx := 0; xx < aaSize; xx++ {
					px := float64(x) + (float64(xx)+0.5)/aaSize
					if butt && segLenSq > 0 {
						t := ((px-x1)*segDX + (py-y1)*segDY) / segLenSq
						if t < 0 || t > 1 {
							continue
						}
					}
					if distancePointToSegment(px, py, x1, y1, x2, y2) <= radius {
						coverageCount++
					}
				}
			}
			if coverageCount == 0 {
				continue
			}

			src := col
			if coverageCount < aaSize*aaSize {
				src = applyPremultipliedAlpha(src, splashAAGamma[coverageCount])
			}
			if src.A == 0 {
				continue
			}
			if src.A == 255 {
				dst.SetRGBA(x, y, src)
				continue
			}
			dst.SetRGBA(x, y, splashCompositeOver(dst.RGBAAt(x, y), src))
		}
	}

	// Endpoint AA bleed for thin axis-aligned BUTT-capped strokes: when an
	// endpoint was rounded toward the segment interior (frac > 0.5 for left,
	// < 0.5 for right), Poppler renders a faint AA pixel one step outside the
	// snapped boundary. Approximate via LUT lookup proportional to the lost
	// sub-pixel extension width (empirically multiplier 12 matches Poppler's
	// gamma-corrected coverage for both small and medium extensions).
	if thinAxisAlignedHorizontal {
		px := int(y1 - 0.5) // snapped row
		if px >= b.Min.Y && px < b.Max.Y {
			leftFrac := origX1 - math.Floor(origX1)
			rightFrac := origX2 - math.Floor(origX2)
			if leftFrac > 0.5 {
				bleedX := int(math.Floor(origX1))
				if bleedX >= b.Min.X && bleedX < b.Max.X && bleedX < int(math.Min(x1, x2)) {
					applyEndpointBleed(dst, bleedX, px, col, 1.0-leftFrac)
				}
			}
			if rightFrac > 0.5 {
				bleedX := int(math.Round(origX2))
				if bleedX >= b.Min.X && bleedX < b.Max.X && bleedX > int(math.Max(x1, x2))-1 {
					applyEndpointBleed(dst, bleedX, px, col, 1.0-rightFrac)
				}
			}
			_ = origY1
			_ = origY2
		}
	}
	if thinAxisAlignedVertical {
		py := int(x1 - 0.5)
		if py >= b.Min.X && py < b.Max.X {
			topFrac := origY1 - math.Floor(origY1)
			bottomFrac := origY2 - math.Floor(origY2)
			if topFrac > 0.5 {
				bleedY := int(math.Floor(origY1))
				if bleedY >= b.Min.Y && bleedY < b.Max.Y && bleedY < int(math.Min(y1, y2)) {
					applyEndpointBleed(dst, py, bleedY, col, 1.0-topFrac)
				}
			}
			if bottomFrac > 0.5 {
				bleedY := int(math.Round(origY2))
				if bleedY >= b.Min.Y && bleedY < b.Max.Y && bleedY > int(math.Max(y1, y2))-1 {
					applyEndpointBleed(dst, py, bleedY, col, 1.0-bottomFrac)
				}
			}
			_ = origX1
			_ = origX2
		}
	}
}

// applyEndpointBleed paints a LUT-quantized alpha bleed at the given pixel.
// extension is the sub-pixel width (0..0.5) the original stroke extended past
// the snapped boundary. Empirically derived: any non-zero extension under
// 0.25 maps to LUT[1], 0.25..<0.5 maps to LUT[2]. This matches Poppler's
// gamma-corrected coverage at axis-aligned thin stroke endpoints.
func applyEndpointBleed(dst *image.RGBA, x, y int, col color.RGBA, extension float64) {
	if extension <= 0 {
		return
	}
	idx := int(math.Floor(extension*4)) + 1
	if idx > 16 {
		idx = 16
	}
	src := applyPremultipliedAlpha(col, splashAAGamma[idx])
	if src.A == 0 {
		return
	}
	dst.SetRGBA(x, y, splashCompositeOver(dst.RGBAAt(x, y), src))
}

func distancePointToSegment(px, py, x1, y1, x2, y2 float64) float64 {
	dx := x2 - x1
	dy := y2 - y1
	den := dx*dx + dy*dy
	if den == 0 {
		return math.Hypot(px-x1, py-y1)
	}

	t := ((px-x1)*dx + (py-y1)*dy) / den
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	cx := x1 + t*dx
	cy := y1 + t*dy
	return math.Hypot(px-cx, py-cy)
}

func removeDuplicateStrokeClosure(points []strokePoint) []strokePoint {
	if len(points) < 2 {
		return points
	}
	first := points[0]
	last := points[len(points)-1]
	if math.Abs(first.x-last.x) > 1e-9 || math.Abs(first.y-last.y) > 1e-9 {
		return points
	}
	return points[:len(points)-1]
}

func strokeMiterPoint(prev, cur, next strokePoint, halfWidth, side, miterLimit float64) (strokePoint, bool) {
	prevDir, ok := normalizedStrokeVector(cur.x-prev.x, cur.y-prev.y)
	if !ok {
		return strokePoint{}, false
	}
	nextDir, ok := normalizedStrokeVector(next.x-cur.x, next.y-cur.y)
	if !ok {
		return strokePoint{}, false
	}

	prevNormal := strokePoint{x: -prevDir.y * side * halfWidth, y: prevDir.x * side * halfWidth}
	nextNormal := strokePoint{x: -nextDir.y * side * halfWidth, y: nextDir.x * side * halfWidth}
	prevOffset := strokePoint{x: cur.x + prevNormal.x, y: cur.y + prevNormal.y}
	nextOffset := strokePoint{x: cur.x + nextNormal.x, y: cur.y + nextNormal.y}

	intersection, ok := strokeLineIntersection(prevOffset, prevDir, nextOffset, nextDir)
	if !ok || math.Hypot(intersection.x-cur.x, intersection.y-cur.y) > miterLimit*halfWidth {
		return nextOffset, true
	}
	return intersection, true
}

func normalizedStrokeVector(dx, dy float64) (strokePoint, bool) {
	length := math.Hypot(dx, dy)
	if length <= 1e-9 {
		return strokePoint{}, false
	}
	return strokePoint{x: dx / length, y: dy / length}, true
}

func strokeLineIntersection(p1, d1, p2, d2 strokePoint) (strokePoint, bool) {
	denom := strokeCross(d1, d2)
	if math.Abs(denom) <= 1e-9 {
		return strokePoint{}, false
	}
	delta := strokePoint{x: p2.x - p1.x, y: p2.y - p1.y}
	t := strokeCross(delta, d2) / denom
	return strokePoint{x: p1.x + d1.x*t, y: p1.y + d1.y*t}, true
}

func strokeCross(left, right strokePoint) float64 {
	return left.x*right.y - left.y*right.x
}

func strokePolygonArea(points []strokePoint) float64 {
	if len(points) < 3 {
		return 0
	}
	area := 0.0
	for index, point := range points {
		next := points[(index+1)%len(points)]
		area += point.x*next.y - next.x*point.y
	}
	return area / 2
}

func reverseStrokePoints(points []strokePoint) []strokePoint {
	out := make([]strokePoint, len(points))
	for index := range points {
		out[index] = points[len(points)-1-index]
	}
	return out
}

func strokePointBounds(points []strokePoint) (minX, minY, maxX, maxY float64) {
	if len(points) == 0 {
		return 0, 0, 0, 0
	}
	minX, maxX = points[0].x, points[0].x
	minY, maxY = points[0].y, points[0].y
	for _, point := range points[1:] {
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
	return minX, minY, maxX, maxY
}

func strokeAdjustAxisAlignedOutlines(outlines [][]strokePoint) [][]strokePoint {
	if !strokeOutlinesAreAxisAligned(outlines) {
		return outlines
	}

	adjusted := make([][]strokePoint, len(outlines))
	for outlineIndex, outline := range outlines {
		adjusted[outlineIndex] = make([]strokePoint, len(outline))
		for pointIndex, point := range outline {
			// Use round-half-to-even (banker's rounding) to match Poppler's
			// strokeAdjust tie-breaking. This affects the rare case where a
			// stroke outline coordinate lands exactly on an x.5 boundary
			// (e.g. 010 forms Submit widget outer y_top = 372.500 in device
			// space) — Poppler snaps such ties to the even integer (372)
			// while math.Round (round-half-away-from-zero) would snap to 373,
			// producing a 1-row mismatch in the bar.
			adjusted[outlineIndex][pointIndex] = strokePoint{
				x: math.RoundToEven(point.x),
				y: math.RoundToEven(point.y),
			}
		}
	}
	return adjusted
}

func strokePolylineIsAxisAligned(points []strokePoint) bool {
	const eps = 1e-9
	if len(points) < 2 {
		return false
	}
	for index, point := range points {
		next := points[(index+1)%len(points)]
		if math.Abs(point.x-next.x) > eps && math.Abs(point.y-next.y) > eps {
			return false
		}
	}
	return true
}

func strokeOutlinesAreAxisAligned(outlines [][]strokePoint) bool {
	const eps = 1e-9
	for _, outline := range outlines {
		if len(outline) < 2 {
			return false
		}
		for index, point := range outline {
			next := outline[(index+1)%len(outline)]
			if math.Abs(point.x-next.x) > eps && math.Abs(point.y-next.y) > eps {
				return false
			}
		}
	}
	return true
}

// rasterizeStrokeNarrowAxisAlignedQuads matches Poppler's strokeAdjust path
// for stroked axis-aligned rectangles. When the closed-stroke outline pair is
// an integer-aligned outer + inner rectangle (i.e. the strokeAdjust hint
// rounded all 8 corners to integer device coordinates), Poppler renders the
// resulting ring as four independent integer-aligned bars (top/right/bottom/
// left), each filled with full alpha. There is NO sub-pixel AA at any edge,
// so the corner cells avoid the faint AA tails the AA-supersampled scanner
// would otherwise produce when the inner top-edge horizontal segment lands
// on an integer supersample row and gets folded into a non-zero-winding span
// that briefly covers the entire interior.
//
// Returns (img, true) only when the outlines are exactly two integer-aligned
// axis-aligned rectangles with the inner strictly contained in the outer AND
// the pre-strokeAdjust outline rounding still yields distinct integer outer/
// inner edges (the snap doesn't degenerate the ring) — otherwise fall back
// to the AA scanner so we don't draw a misshapen 0/1-pixel ring.
func rasterizeStrokeNarrowAxisAlignedQuads(outlines, preAdjustOutlines [][]strokePoint, bounds image.Rectangle, stroke color.RGBA) (*image.RGBA, bool) {
	if bounds.Empty() {
		return nil, false
	}
	if len(outlines) != 2 {
		return nil, false
	}
	if len(preAdjustOutlines) != 2 {
		return nil, false
	}
	if !preStrokeAdjustOutlinesYieldDistinctIntegerEdges(preAdjustOutlines) {
		return nil, false
	}
	outerMinX, outerMinY, outerMaxX, outerMaxY, ok := axisAlignedIntegerRectFromOutline(outlines[0])
	if !ok {
		return nil, false
	}
	innerMinX, innerMinY, innerMaxX, innerMaxY, ok := axisAlignedIntegerRectFromOutline(outlines[1])
	if !ok {
		return nil, false
	}
	// Pick the larger as outer.
	if (outerMaxX-outerMinX)*(outerMaxY-outerMinY) < (innerMaxX-innerMinX)*(innerMaxY-innerMinY) {
		outerMinX, innerMinX = innerMinX, outerMinX
		outerMaxX, innerMaxX = innerMaxX, outerMaxX
		outerMinY, innerMinY = innerMinY, outerMinY
		outerMaxY, innerMaxY = innerMaxY, outerMaxY
	}
	// Inner must be strictly inside outer for the ring to make sense.
	if !(outerMinX < innerMinX && outerMinY < innerMinY && innerMaxX < outerMaxX && innerMaxY < outerMaxY) {
		return nil, false
	}

	tmpImg := image.NewRGBA(bounds)
	clip := func(minX, minY, maxX, maxY int) (int, int, int, int, bool) {
		if minX < bounds.Min.X {
			minX = bounds.Min.X
		}
		if minY < bounds.Min.Y {
			minY = bounds.Min.Y
		}
		if maxX > bounds.Max.X {
			maxX = bounds.Max.X
		}
		if maxY > bounds.Max.Y {
			maxY = bounds.Max.Y
		}
		return minX, minY, maxX, maxY, minX < maxX && minY < maxY
	}
	fillBar := func(minX, minY, maxX, maxY int) {
		minX, minY, maxX, maxY, valid := clip(minX, minY, maxX, maxY)
		if !valid {
			return
		}
		for y := minY; y < maxY; y++ {
			for x := minX; x < maxX; x++ {
				tmpImg.SetRGBA(x, y, stroke)
			}
		}
	}
	// Four bars covering the ring (corners are painted by both adjacent bars
	// — that's intentional and matches Poppler's overlapping per-segment
	// quads after strokeAdjust collapses each quad to an integer-aligned bar).
	fillBar(outerMinX, outerMinY, outerMaxX, innerMinY) // top
	fillBar(outerMinX, innerMaxY, outerMaxX, outerMaxY) // bottom
	fillBar(outerMinX, innerMinY, innerMinX, innerMaxY) // left (between top/bottom bars)
	fillBar(innerMaxX, innerMinY, outerMaxX, innerMaxY) // right
	return tmpImg, true
}

// preStrokeAdjustOutlinesYieldDistinctIntegerEdges reports whether every
// outline's coordinates round to a set of integers that keeps the outer and
// inner edges 1+ pixel apart in both axes. This mirrors Poppler's strokeAdjust
// behavior: when the snap rounds outer and inner to the same integer the
// adjuster forces them apart by 1, but otherwise the rounded ring is exactly
// what Poppler emits via the per-segment quad pipeline. Returns false when
// the rounded inner is not strictly inside the rounded outer (i.e. the snap
// would degenerate the ring), in which case we fall back to the AA scanner.
func preStrokeAdjustOutlinesYieldDistinctIntegerEdges(outlines [][]strokePoint) bool {
	if len(outlines) != 2 {
		return false
	}
	bbox := func(outline []strokePoint) (minX, minY, maxX, maxY int, ok bool) {
		if len(outline) < 4 {
			return 0, 0, 0, 0, false
		}
		minXf, minYf := outline[0].x, outline[0].y
		maxXf, maxYf := outline[0].x, outline[0].y
		for _, point := range outline[1:] {
			if point.x < minXf {
				minXf = point.x
			}
			if point.x > maxXf {
				maxXf = point.x
			}
			if point.y < minYf {
				minYf = point.y
			}
			if point.y > maxYf {
				maxYf = point.y
			}
		}
		return int(math.RoundToEven(minXf)), int(math.RoundToEven(minYf)), int(math.RoundToEven(maxXf)), int(math.RoundToEven(maxYf)), true
	}
	mnX0, mnY0, mxX0, mxY0, ok := bbox(outlines[0])
	if !ok {
		return false
	}
	mnX1, mnY1, mxX1, mxY1, ok := bbox(outlines[1])
	if !ok {
		return false
	}
	// Pick the larger as outer.
	if (mxX0-mnX0)*(mxY0-mnY0) < (mxX1-mnX1)*(mxY1-mnY1) {
		mnX0, mnX1 = mnX1, mnX0
		mxX0, mxX1 = mxX1, mxX0
		mnY0, mnY1 = mnY1, mnY0
		mxY0, mxY1 = mxY1, mxY0
	}
	return mnX0 < mnX1 && mnY0 < mnY1 && mxX1 < mxX0 && mxY1 < mxY0
}

// axisAlignedIntegerRectFromOutline returns the bounding rect of the outline
// when the outline is an axis-aligned closed rectangle whose every coordinate
// is integral (within a tight epsilon). The outline may have 4 or 5 points
// (5 = closed loop with duplicate first/last). Returns ok=false otherwise.
func axisAlignedIntegerRectFromOutline(outline []strokePoint) (minX, minY, maxX, maxY int, ok bool) {
	const eps = 1e-6
	if len(outline) < 4 {
		return 0, 0, 0, 0, false
	}
	// Drop trailing duplicate-of-first if present.
	pts := outline
	if len(pts) >= 2 {
		first := pts[0]
		last := pts[len(pts)-1]
		if math.Abs(first.x-last.x) <= eps && math.Abs(first.y-last.y) <= eps {
			pts = pts[:len(pts)-1]
		}
	}
	if len(pts) != 4 {
		return 0, 0, 0, 0, false
	}
	for _, point := range pts {
		if math.Abs(point.x-math.Round(point.x)) > eps || math.Abs(point.y-math.Round(point.y)) > eps {
			return 0, 0, 0, 0, false
		}
	}
	for index, point := range pts {
		next := pts[(index+1)%len(pts)]
		dx := math.Abs(point.x - next.x)
		dy := math.Abs(point.y - next.y)
		// Must be strictly axis-aligned (one of dx/dy zero, the other > 0).
		if !((dx <= eps && dy > eps) || (dy <= eps && dx > eps)) {
			return 0, 0, 0, 0, false
		}
	}
	xs := []float64{pts[0].x, pts[1].x, pts[2].x, pts[3].x}
	ys := []float64{pts[0].y, pts[1].y, pts[2].y, pts[3].y}
	mnX, mxX := xs[0], xs[0]
	mnY, mxY := ys[0], ys[0]
	for i := 1; i < 4; i++ {
		if xs[i] < mnX {
			mnX = xs[i]
		}
		if xs[i] > mxX {
			mxX = xs[i]
		}
		if ys[i] < mnY {
			mnY = ys[i]
		}
		if ys[i] > mxY {
			mxY = ys[i]
		}
	}
	if mxX-mnX < 1-eps || mxY-mnY < 1-eps {
		return 0, 0, 0, 0, false
	}
	// Each corner of the rect must appear exactly once among the 4 points.
	corners := [4][2]float64{{mnX, mnY}, {mxX, mnY}, {mxX, mxY}, {mnX, mxY}}
	for _, corner := range corners {
		found := false
		for _, point := range pts {
			if math.Abs(point.x-corner[0]) <= eps && math.Abs(point.y-corner[1]) <= eps {
				found = true
				break
			}
		}
		if !found {
			return 0, 0, 0, 0, false
		}
	}
	return int(math.Round(mnX)), int(math.Round(mnY)), int(math.Round(mxX)), int(math.Round(mxY)), true
}

func rasterizePopplerAAOutlines(outlines [][]strokePoint, bounds image.Rectangle, stroke color.RGBA, width, height int) (*image.RGBA, bool) {
	if bounds.Empty() || width <= 0 || height <= 0 {
		return nil, false
	}
	intersections, ok := popplerAAIntersections(outlines, height)
	if !ok || len(intersections) == 0 {
		return nil, false
	}

	tmpImg := image.NewRGBA(bounds)
	widthAA := width * 4
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		coverage := make([]uint8, bounds.Dx())
		for yy := 0; yy < 4; yy++ {
			line := intersections[y*4+yy]
			if len(line) == 0 {
				continue
			}
			for _, span := range popplerAASpans(line, widthAA) {
				start := max(span.x0, bounds.Min.X*4)
				end := min(span.x1, bounds.Max.X*4)
				for xx := start; xx < end; xx++ {
					index := xx/4 - bounds.Min.X
					if index >= 0 && index < len(coverage) {
						coverage[index]++
					}
				}
			}
		}
		for xOffset, count := range coverage {
			if count == 0 {
				continue
			}
			if count > 16 {
				count = 16
			}
			src := applyPremultipliedAlpha(stroke, splashAAGamma[count])
			if src.A != 0 {
				tmpImg.SetRGBA(bounds.Min.X+xOffset, y, src)
			}
		}
	}

	return tmpImg, true
}

func popplerAAIntersections(outlines [][]strokePoint, height int) (map[int][]popplerAAIntersection, bool) {
	intersections := make(map[int][]popplerAAIntersection)
	yMinClip := 0
	yMaxClip := height*4 - 1
	for _, outline := range outlines {
		if len(outline) < 2 {
			continue
		}
		for index, point := range outline {
			next := outline[(index+1)%len(outline)]
			if math.IsNaN(point.x) || math.IsNaN(point.y) || math.IsNaN(next.x) || math.IsNaN(next.y) {
				return nil, false
			}
			addPopplerAASegmentIntersection(intersections, point.x*4, point.y*4, next.x*4, next.y*4, yMinClip, yMaxClip)
		}
	}
	for y := range intersections {
		sort.Slice(intersections[y], func(i, j int) bool {
			return intersections[y][i].x0 < intersections[y][j].x0
		})
	}
	return intersections, true
}

func addPopplerAASegmentIntersection(
	intersections map[int][]popplerAAIntersection,
	x0, y0, x1, y1 float64,
	yMinClip, yMaxClip int,
) {
	const eps = 1e-12

	flip := y0 > y1
	segYMin := y0
	segYMax := y1
	if flip {
		segYMin, segYMax = y1, y0
	}
	count := -1
	if flip {
		count = 1
	}

	if math.Abs(y1-y0) <= eps {
		y := int(math.Floor(y0))
		if y >= yMinClip && y <= yMaxClip {
			appendPopplerAAIntersection(intersections, segYMin, segYMax, y, int(math.Floor(x0)), int(math.Floor(x1)), 0)
		}
		return
	}

	yStart := int(math.Floor(segYMin))
	if yStart < yMinClip {
		yStart = yMinClip
	}
	yEnd := int(math.Floor(segYMax))
	if yEnd > yMaxClip {
		yEnd = yMaxClip
	}
	if yStart > yEnd {
		return
	}

	if math.Abs(x1-x0) <= eps {
		x := int(math.Floor(x0))
		for y := yStart; y <= yEnd; y++ {
			appendPopplerAAIntersection(intersections, segYMin, segYMax, y, x, x, count)
		}
		return
	}

	segXMin, segXMax := x0, x1
	if segXMin > segXMax {
		segXMin, segXMax = segXMax, segXMin
	}
	dxdy := (x1 - x0) / (y1 - y0)
	xbase := x0 - y0*dxdy
	xx0 := xbase + float64(yStart)*dxdy
	if xx0 < segXMin {
		xx0 = segXMin
	} else if xx0 > segXMax {
		xx0 = segXMax
	}
	xStart := int(math.Floor(xx0))
	for y := yStart; y <= yEnd; y++ {
		xx1 := xbase + float64(y+1)*dxdy
		if xx1 < segXMin {
			xx1 = segXMin
		} else if xx1 > segXMax {
			xx1 = segXMax
		}
		xEnd := int(math.Floor(xx1))
		appendPopplerAAIntersection(intersections, segYMin, segYMax, y, xStart, xEnd, count)
		xx0 = xx1
		xStart = xEnd
	}
}

func appendPopplerAAIntersection(
	intersections map[int][]popplerAAIntersection,
	segYMin, segYMax float64,
	y, x0, x1, count int,
) {
	if x0 > x1 {
		x0, x1 = x1, x0
	}
	if !(segYMin <= float64(y) && float64(y) < segYMax) {
		count = 0
	}
	intersections[y] = append(intersections[y], popplerAAIntersection{x0: x0, x1: x1, count: count})
}

func popplerAASpans(line []popplerAAIntersection, widthAA int) []popplerAASpan {
	spans := make([]popplerAASpan, 0, len(line)/2)
	interIndex := 0
	interCount := 0
	for interIndex < len(line) {
		xx0 := line[interIndex].x0
		xx1 := line[interIndex].x1
		interCount += line[interIndex].count
		interIndex++
		for interIndex < len(line) && (line[interIndex].x0 <= xx1 || interCount != 0) {
			if line[interIndex].x1 > xx1 {
				xx1 = line[interIndex].x1
			}
			interCount += line[interIndex].count
			interIndex++
		}
		if xx0 < 0 {
			xx0 = 0
		}
		xx1++
		if xx1 > widthAA {
			xx1 = widthAA
		}
		if xx0 < xx1 {
			spans = append(spans, popplerAASpan{x0: xx0, x1: xx1})
		}
	}
	return spans
}

// drawLine draws a simple line (simplified implementation).
func (c *ImageCanvas) drawLine(x, y int, col color.Color) {
	bounds := c.img.Bounds()
	if x < 0 || x >= bounds.Dx() || y < 0 || y >= bounds.Dy() {
		return
	}
	c.img.Set(x, bounds.Dy()-1-y, col)
}
