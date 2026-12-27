//go:build !pdfgo_slim

//revive:disable:exported
//nolint:unused
package canvas

import (
	"math"
)

type lineSegment struct {
	x1 float64
	y1 float64
	x2 float64
	y2 float64
}

type strokePoint struct {
	x float64
	y float64
}

type closedStrokeSubpath struct {
	points []strokePoint
}

type strokeSegmentSubpath struct {
	segments []lineSegment
	closed   bool
}

type popplerAAIntersection struct {
	x0    int
	x1    int
	count int
}

type popplerAASpan struct {
	x0 int
	x1 int
}

func (s lineSegment) length() float64 {
	return math.Hypot(s.x2-s.x1, s.y2-s.y1)
}

func (s lineSegment) slice(startT, endT float64) lineSegment {
	return lineSegment{
		x1: s.x1 + (s.x2-s.x1)*startT,
		y1: s.y1 + (s.y2-s.y1)*startT,
		x2: s.x1 + (s.x2-s.x1)*endT,
		y2: s.y1 + (s.y2-s.y1)*endT,
	}
}

func splitStrokeSegmentSubpaths(segments []lineSegment) []strokeSegmentSubpath {
	if len(segments) == 0 {
		return nil
	}

	subpaths := make([]strokeSegmentSubpath, 0, 1)
	start := 0
	for index := 1; index < len(segments); index++ {
		prev := segments[index-1]
		cur := segments[index]
		if strokePointsNear(prev.x2, prev.y2, cur.x1, cur.y1) {
			continue
		}
		subpaths = append(subpaths, buildStrokeSegmentSubpath(segments[start:index]))
		start = index
	}
	subpaths = append(subpaths, buildStrokeSegmentSubpath(segments[start:]))
	return subpaths
}

func buildStrokeSegmentSubpath(segments []lineSegment) strokeSegmentSubpath {
	subpath := strokeSegmentSubpath{segments: segments}
	if len(segments) == 0 {
		return subpath
	}
	first := segments[0]
	last := segments[len(segments)-1]
	subpath.closed = len(segments) > 1 && strokePointsNear(first.x1, first.y1, last.x2, last.y2)
	return subpath
}

func buildRoundCapJoinStrokeOutlines(segments []lineSegment, radius float64) [][]strokePoint {
	if radius <= 0 || len(segments) == 0 {
		return nil
	}

	subpaths := splitStrokeSegmentSubpaths(segments)
	outlines := make([][]strokePoint, 0, len(segments)*2)
	for _, subpath := range subpaths {
		outlines = append(outlines, buildRoundCapJoinStrokeSubpathOutlines(subpath, radius)...)
	}
	return outlines
}

func buildRoundCapJoinStrokeSubpathOutlines(subpath strokeSegmentSubpath, radius float64) [][]strokePoint {
	if radius <= 0 || len(subpath.segments) == 0 {
		return nil
	}

	outlines := make([][]strokePoint, 0, len(subpath.segments)*2)
	dirs := make([]strokePoint, 0, len(subpath.segments))
	for _, segment := range subpath.segments {
		if outline, ok := strokeSegmentRectangleOutline(segment, radius); ok {
			outlines = append(outlines, outline)
		}
		dir, ok := normalizedStrokeVector(segment.x2-segment.x1, segment.y2-segment.y1)
		if !ok {
			dirs = append(dirs, strokePoint{})
			continue
		}
		dirs = append(dirs, dir)
	}

	points := strokeSegmentSubpathPoints(subpath.segments)
	if len(points) == 0 {
		return outlines
	}
	if subpath.closed {
		points = removeDuplicateStrokeClosure(points)
	}
	if len(points) == 1 {
		if outline := strokeCircleOutline(points[0], radius); len(outline) > 0 {
			outlines = append(outlines, outline)
		}
		return outlines
	}

	if !subpath.closed {
		if outline := strokeRoundStartCapOutline(points[0], dirs[0], radius); len(outline) > 0 {
			outlines = append(outlines, outline)
		}
		if outline := strokeRoundEndCapOutline(points[len(points)-1], dirs[len(dirs)-1], radius); len(outline) > 0 {
			outlines = append(outlines, outline)
		}
	}

	joinCount := len(points)
	if !subpath.closed {
		joinCount--
	}
	for index := 1; index < joinCount; index++ {
		prevDir := dirs[index-1]
		nextDir := dirs[index%len(dirs)]
		if outline := strokeRoundJoinOutline(points[index], prevDir, nextDir, radius); len(outline) > 0 {
			outlines = append(outlines, outline)
		}
	}

	return outlines
}

func buildOpenMiterJoinStrokeOutline(segments []lineSegment, radius, miterLimit float64) ([]strokePoint, bool) {
	if radius <= 0 || len(segments) < 2 {
		return nil, false
	}
	points := strokeSegmentSubpathPoints(segments)
	if len(points) < 3 {
		return nil, false
	}
	if miterLimit <= 0 {
		miterLimit = 10
	}

	left := make([]strokePoint, len(points))
	right := make([]strokePoint, len(points))

	startDir, ok := normalizedStrokeVector(points[1].x-points[0].x, points[1].y-points[0].y)
	if !ok {
		return nil, false
	}
	startNormal := strokePoint{x: -startDir.y * radius, y: startDir.x * radius}
	left[0] = strokePoint{x: points[0].x + startNormal.x, y: points[0].y + startNormal.y}
	right[0] = strokePoint{x: points[0].x - startNormal.x, y: points[0].y - startNormal.y}

	for index := 1; index < len(points)-1; index++ {
		leftPoint, ok := strokeMiterPoint(points[index-1], points[index], points[index+1], radius, 1, miterLimit)
		if !ok {
			return nil, false
		}
		rightPoint, ok := strokeMiterPoint(points[index-1], points[index], points[index+1], radius, -1, miterLimit)
		if !ok {
			return nil, false
		}
		left[index] = leftPoint
		right[index] = rightPoint
	}

	lastIndex := len(points) - 1
	endDir, ok := normalizedStrokeVector(
		points[lastIndex].x-points[lastIndex-1].x,
		points[lastIndex].y-points[lastIndex-1].y,
	)
	if !ok {
		return nil, false
	}
	endNormal := strokePoint{x: -endDir.y * radius, y: endDir.x * radius}
	left[lastIndex] = strokePoint{x: points[lastIndex].x + endNormal.x, y: points[lastIndex].y + endNormal.y}
	right[lastIndex] = strokePoint{x: points[lastIndex].x - endNormal.x, y: points[lastIndex].y - endNormal.y}

	outline := make([]strokePoint, 0, len(left)+len(right))
	outline = append(outline, left...)
	for index := len(right) - 1; index >= 0; index-- {
		outline = append(outline, right[index])
	}
	area := strokePolygonArea(outline)
	if math.Abs(area) <= 1e-9 {
		return nil, false
	}
	if area > 0 {
		outline = reverseStrokePoints(outline)
	}
	return outline, true
}

func strokeSegmentRectangleOutline(segment lineSegment, radius float64) ([]strokePoint, bool) {
	dir, ok := normalizedStrokeVector(segment.x2-segment.x1, segment.y2-segment.y1)
	if !ok {
		return nil, false
	}

	normal := strokePoint{x: -dir.y * radius, y: dir.x * radius}
	outline := []strokePoint{
		{x: segment.x1 + normal.x, y: segment.y1 + normal.y},
		{x: segment.x2 + normal.x, y: segment.y2 + normal.y},
		{x: segment.x2 - normal.x, y: segment.y2 - normal.y},
		{x: segment.x1 - normal.x, y: segment.y1 - normal.y},
	}
	if math.Abs(strokePolygonArea(outline)) <= 1e-9 {
		return nil, false
	}
	if strokePolygonArea(outline) > 0 {
		outline = reverseStrokePoints(outline)
	}
	return outline, true
}

func strokeCircleOutline(center strokePoint, radius float64) []strokePoint {
	if radius <= 0 {
		return nil
	}

	steps := 16
	switch {
	case radius >= 3:
		steps = 32
	case radius >= 1.5:
		steps = 24
	}

	outline := make([]strokePoint, 0, steps)
	for index := 0; index < steps; index++ {
		angle := 2 * math.Pi * (1 - float64(index)/float64(steps))
		outline = append(outline, strokePoint{
			x: center.x + math.Cos(angle)*radius,
			y: center.y + math.Sin(angle)*radius,
		})
	}
	if strokePolygonArea(outline) > 0 {
		outline = reverseStrokePoints(outline)
	}
	return outline
}

func strokeRoundStartCapOutline(center, dir strokePoint, radius float64) []strokePoint {
	left := strokePoint{x: center.x - dir.y*radius, y: center.y + dir.x*radius}
	right := strokePoint{x: center.x + dir.y*radius, y: center.y - dir.x*radius}
	through := strokePoint{x: center.x - dir.x*radius, y: center.y - dir.y*radius}
	return strokeSectorOutline(center, radius, left, right, through)
}

func strokeRoundEndCapOutline(center, dir strokePoint, radius float64) []strokePoint {
	left := strokePoint{x: center.x - dir.y*radius, y: center.y + dir.x*radius}
	right := strokePoint{x: center.x + dir.y*radius, y: center.y - dir.x*radius}
	through := strokePoint{x: center.x + dir.x*radius, y: center.y + dir.y*radius}
	return strokeSectorOutline(center, radius, left, right, through)
}

func strokeRoundJoinOutline(center, prevDir, nextDir strokePoint, radius float64) []strokePoint {
	const eps = 1e-9

	cross := strokeCross(prevDir, nextDir)
	hasAngle := math.Abs(cross) > eps || prevDir.x*nextDir.x < 0 || prevDir.y*nextDir.y < 0
	if !hasAngle {
		return nil
	}

	if cross < 0 {
		start := strokePoint{x: center.x - nextDir.y*radius, y: center.y + nextDir.x*radius}
		end := strokePoint{x: center.x - prevDir.y*radius, y: center.y + prevDir.x*radius}
		throughDir := strokePoint{x: -(prevDir.y + nextDir.y), y: prevDir.x + nextDir.x}
		throughDir, ok := normalizedStrokeVector(throughDir.x, throughDir.y)
		if !ok {
			throughDir = strokePoint{x: -prevDir.y, y: prevDir.x}
		}
		through := strokePoint{x: center.x + throughDir.x*radius, y: center.y + throughDir.y*radius}
		return strokeSectorOutline(center, radius, start, end, through)
	}

	start := strokePoint{x: center.x + prevDir.y*radius, y: center.y - prevDir.x*radius}
	end := strokePoint{x: center.x + nextDir.y*radius, y: center.y - nextDir.x*radius}
	throughDir := strokePoint{x: prevDir.y + nextDir.y, y: -(prevDir.x + nextDir.x)}
	throughDir, ok := normalizedStrokeVector(throughDir.x, throughDir.y)
	if !ok {
		throughDir = strokePoint{x: prevDir.y, y: -prevDir.x}
	}
	through := strokePoint{x: center.x + throughDir.x*radius, y: center.y + throughDir.y*radius}
	return strokeSectorOutline(center, radius, start, end, through)
}

func strokeSectorOutline(center strokePoint, radius float64, start, end, through strokePoint) []strokePoint {
	arc := strokeArcPointsThrough(center, radius, start, end, through)
	if len(arc) < 2 {
		return nil
	}
	outline := make([]strokePoint, 0, len(arc)+1)
	outline = append(outline, center)
	outline = append(outline, arc...)
	return strokeOutlineClockwise(outline)
}

func strokeArcPointsThrough(center strokePoint, radius float64, start, end, through strokePoint) []strokePoint {
	const maxArcStep = math.Pi / 12

	startAngle := math.Atan2(start.y-center.y, start.x-center.x)
	endAngle := math.Atan2(end.y-center.y, end.x-center.x)
	throughAngle := math.Atan2(through.y-center.y, through.x-center.x)

	ccwEnd := strokeNormalizeAngleDelta(endAngle - startAngle)
	if ccwEnd < 0 {
		ccwEnd += 2 * math.Pi
	}
	ccwThrough := strokeNormalizeAngleDelta(throughAngle - startAngle)
	if ccwThrough < 0 {
		ccwThrough += 2 * math.Pi
	}

	delta := ccwEnd
	if ccwThrough > ccwEnd+1e-9 {
		delta = ccwEnd - 2*math.Pi
	}
	if math.Abs(delta) <= 1e-9 {
		return []strokePoint{start, end}
	}

	steps := int(math.Ceil(math.Abs(delta) / maxArcStep))
	if steps < 1 {
		steps = 1
	}
	points := make([]strokePoint, 0, steps+1)
	for index := 0; index <= steps; index++ {
		angle := startAngle + delta*float64(index)/float64(steps)
		points = append(points, strokePoint{
			x: center.x + math.Cos(angle)*radius,
			y: center.y + math.Sin(angle)*radius,
		})
	}
	return points
}

func strokeNormalizeAngleDelta(delta float64) float64 {
	for delta <= -math.Pi {
		delta += 2 * math.Pi
	}
	for delta > math.Pi {
		delta -= 2 * math.Pi
	}
	return delta
}

func strokeOutlineClockwise(points []strokePoint) []strokePoint {
	if len(points) < 3 || math.Abs(strokePolygonArea(points)) <= 1e-9 {
		return nil
	}
	if strokePolygonArea(points) > 0 {
		return reverseStrokePoints(points)
	}
	return points
}

func strokeSegmentSubpathPoints(segments []lineSegment) []strokePoint {
	if len(segments) == 0 {
		return nil
	}

	points := make([]strokePoint, 0, len(segments)+1)
	points = append(points, strokePoint{x: segments[0].x1, y: segments[0].y1})
	points = append(points, strokePoint{x: segments[0].x2, y: segments[0].y2})
	for _, segment := range segments[1:] {
		if !strokePointsNear(points[len(points)-1].x, points[len(points)-1].y, segment.x1, segment.y1) {
			return nil
		}
		points = append(points, strokePoint{x: segment.x2, y: segment.y2})
	}
	return points
}

func strokePointsNear(x1, y1, x2, y2 float64) bool {
	const eps = 1e-6
	return math.Abs(x1-x2) <= eps && math.Abs(y1-y2) <= eps
}

func strokeSegmentsAreAxisAligned(segments []lineSegment) bool {
	const eps = 1e-6

	for _, segment := range segments {
		dx := math.Abs(segment.x2 - segment.x1)
		dy := math.Abs(segment.y2 - segment.y1)
		if dx > eps && dy > eps {
			return false
		}
	}
	return true
}
