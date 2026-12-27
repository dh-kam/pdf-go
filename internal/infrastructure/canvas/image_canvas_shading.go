//go:build !pdfgo_slim

//revive:disable:exported
//nolint:unused
package canvas

import (
	"fmt"
	"image"
	"image/color"

	"math"

	domaincolorspace "github.com/dh-kam/pdf-go/internal/domain/colorspace"
	"github.com/dh-kam/pdf-go/internal/domain/entity"
	"github.com/dh-kam/pdf-go/internal/domain/graphics"
)

// DrawShadingPattern draws a shading pattern (gradient) to fill the specified bounding box.
func (c *ImageCanvas) DrawShadingPattern(pattern *entity.ShadingPattern, bbox [4]float64) error {
	shading := pattern.GetShading()
	if shading == nil {
		return fmt.Errorf("shading pattern has no shading object")
	}

	// Get the pattern transformation matrix
	matrix := pattern.Matrix()

	// Save current state
	c.Save()

	// Apply pattern transformation
	c.Transform(matrix)

	// Render based on shading type
	switch shading.GetShadingType() {
	case entity.ShadingAxial:
		err := c.drawAxialShading(shading, bbox)
		if err != nil {
			c.Restore()
			return err
		}
	case entity.ShadingRadial:
		err := c.drawRadialShading(shading, bbox)
		if err != nil {
			c.Restore()
			return err
		}
	case entity.ShadingFunctionBased:
		err := c.drawFunctionBasedShading(shading, bbox)
		if err != nil {
			c.Restore()
			return err
		}
	case entity.ShadingFreeFormGouraud, entity.ShadingLatticeGouraud:
		err := c.drawGouraudShading(shading, bbox)
		if err != nil {
			c.Restore()
			return err
		}
	case entity.ShadingCoonsPatch, entity.ShadingTensorProductPatch:
		err := c.drawPatchMeshShading(shading, bbox)
		if err != nil {
			c.Restore()
			return err
		}
	default:
		c.Restore()
		return fmt.Errorf("unsupported shading type: %d", shading.GetShadingType())
	}

	// Restore state
	c.Restore()

	return nil
}

func normalizePDFBBox(bbox [4]float64) ([4]float64, bool) {
	minX := math.Min(bbox[0], bbox[2])
	maxX := math.Max(bbox[0], bbox[2])
	minY := math.Min(bbox[1], bbox[3])
	maxY := math.Max(bbox[1], bbox[3])
	if maxX <= minX || maxY <= minY {
		return [4]float64{}, false
	}
	return [4]float64{minX, minY, maxX, maxY}, true
}

func pdfBBoxToPixelBounds(bbox [4]float64, width, height int) (image.Rectangle, bool) {
	normalizedBBox, ok := normalizePDFBBox(bbox)
	if !ok {
		return image.Rectangle{}, false
	}

	minX := int(math.Max(0, math.Floor(normalizedBBox[0])))
	minY := int(math.Max(0, math.Floor(normalizedBBox[1])))
	maxX := int(math.Min(float64(width), math.Ceil(normalizedBBox[2])))
	maxY := int(math.Min(float64(height), math.Ceil(normalizedBBox[3])))
	if maxX <= minX || maxY <= minY {
		return image.Rectangle{}, false
	}

	return image.Rect(minX, minY, maxX, maxY), true
}

func (c *ImageCanvas) transformedShadingPixelBounds(shading *entity.Shading) (image.Rectangle, bool) {
	shadingBBox, ok := normalizePDFBBox(shading.GetBBox())
	if !ok {
		return image.Rect(0, 0, c.width, c.height), true
	}

	corners := [4][2]float64{
		{shadingBBox[0], shadingBBox[1]},
		{shadingBBox[0], shadingBBox[3]},
		{shadingBBox[2], shadingBBox[1]},
		{shadingBBox[2], shadingBBox[3]},
	}

	minX := math.MaxFloat64
	minY := math.MaxFloat64
	maxX := -math.MaxFloat64
	maxY := -math.MaxFloat64
	yOrigin := c.glyphYOrigin()
	for _, corner := range corners {
		tx, ty := c.transformPoint(corner[0], corner[1])
		canvasY := yOrigin - ty
		if tx < minX {
			minX = tx
		}
		if tx > maxX {
			maxX = tx
		}
		if canvasY < minY {
			minY = canvasY
		}
		if canvasY > maxY {
			maxY = canvasY
		}
	}

	return pdfBBoxToPixelBounds([4]float64{minX, minY, maxX, maxY}, c.width, c.height)
}

func (c *ImageCanvas) shadingPatternPoint(x, y float64, inverse [6]float64) (float64, float64) {
	return graphics.TransformPoint(inverse, x, y)
}

func (c *ImageCanvas) shadingPatternInverseMatrix() ([6]float64, error) {
	return graphics.InverseMatrix(c.transform)
}

func (c *ImageCanvas) transformShadingVertex(v entity.Vertex) entity.Vertex {
	tx, ty := c.transformPoint(v.X, v.Y)
	// Splash rounds Gouraud vertices after converting them to Y-down canvas space.
	ty = c.glyphYOrigin() - ty
	colors := append([]float64(nil), v.Colors...)
	return entity.NewVertex(tx, ty, colors)
}

// drawAxialShading draws an axial (linear) shading.
func (c *ImageCanvas) drawAxialShading(shading *entity.Shading, bbox [4]float64) error {
	coords := shading.GetCoords()
	if len(coords) < 4 {
		return fmt.Errorf("invalid axial shading coordinates")
	}

	x0, y0 := coords[0], coords[1]
	x1, y1 := coords[2], coords[3]

	// Calculate gradient direction
	dx := x1 - x0
	dy := y1 - y0
	length := math.Sqrt(dx*dx + dy*dy)

	if length == 0 {
		return fmt.Errorf("zero-length axial shading")
	}

	// Normalize direction
	dirX := dx / length
	dirY := dy / length

	// Get the shading function
	functions := shading.GetFunctions()
	if len(functions) == 0 {
		return fmt.Errorf("axial shading has no function")
	}

	// Get extend flags
	extend := shading.GetExtend()

	inverse, err := c.shadingPatternInverseMatrix()
	if err != nil {
		return err
	}

	domainMin, domainMax := shadingUnivariateDomain(shading)
	colorCache := c.newUnivariateShadingColorCache(shading, math.Hypot(dx, dy), bbox)

	// Rasterize the bounding box clamped to canvas bounds.
	xMin := max(0, int(math.Floor(bbox[0])))
	yMin := max(0, int(math.Floor(bbox[1])))
	xMax := min(c.width, int(math.Ceil(bbox[2])))
	yMax := min(c.height, int(math.Ceil(bbox[3])))
	if xMin >= xMax || yMin >= yMax {
		return nil
	}

	var inputBuf [1]float64
	// Sample at y-down top-left corner (Poppler convention). See drawRadialShading
	// for the y-up/y-down derivation: integer device-pixel index in y-down maps
	// to (x, y+1) in our y-up iteration.
	for y := yMin; y < yMax; y++ {
		for x := xMin; x < xMax; x++ {
			px, py := c.shadingPatternPoint(float64(x), float64(y)+1, inverse)

			// Calculate projection onto gradient line
			t := ((px-x0)*dirX + (py-y0)*dirY) / length

			// Apply extend flags
			if t < 0 {
				if !extend[0] {
					continue
				}
				t = 0
			} else if t > 1 {
				if !extend[1] {
					continue
				}
				t = 1
			}

			fnInput := domainMin + t*(domainMax-domainMin)

			colors, ok := colorCache.Evaluate(fnInput)
			if !ok {
				var err error
				inputBuf[0] = fnInput
				colors, err = evaluateShadingColorFunctions(functions, inputBuf[:])
				if err != nil {
					continue
				}
			}
			if len(colors) == 0 {
				continue
			}

			// Convert to RGBA color
			col := c.colorArrayToRGBA(colors)

			c.setPixelWithClip(x, y, col)
		}
	}

	return nil
}

// drawRadialShading draws a radial shading.
func (c *ImageCanvas) drawRadialShading(shading *entity.Shading, bbox [4]float64) error {
	coords := shading.GetCoords()
	if len(coords) < 6 {
		return fmt.Errorf("invalid radial shading coordinates")
	}

	x0, y0, r0 := coords[0], coords[1], coords[2]
	x1, y1, r1 := coords[3], coords[4], coords[5]

	// Get the shading function
	functions := shading.GetFunctions()
	if len(functions) == 0 {
		return fmt.Errorf("radial shading has no function")
	}

	// Get extend flags
	extend := shading.GetExtend()

	inverse, err := c.shadingPatternInverseMatrix()
	if err != nil {
		return err
	}

	// Calculate distance between centers
	dx := x1 - x0
	dy := y1 - y0
	d := math.Sqrt(dx*dx + dy*dy)
	dr := r1 - r0

	// Rasterize the bounding box clamped to canvas bounds.
	xMin := max(0, int(math.Floor(bbox[0])))
	yMin := max(0, int(math.Floor(bbox[1])))
	xMax := min(c.width, int(math.Ceil(bbox[2])))
	yMax := min(c.height, int(math.Ceil(bbox[3])))
	if xMin >= xMax || yMin >= yMax {
		return nil
	}

	domainMin, domainMax := shadingUnivariateDomain(shading)
	colorCache := c.newUnivariateShadingColorCache(shading, d+math.Abs(dr), bbox)

	// Precompute quadratic coefficients for PDF radial shading t-parameter.
	// For point P=(px,py) find the largest t in [0,1] such that:
	//   |P - C(t)|^2 = R(t)^2  where C(t)=C0+t*(C1-C0), R(t)=r0+t*(r1-r0)
	// Expanding: A*t^2 + B*t + C = 0 where:
	//   A = (dx^2+dy^2) - dr^2
	//   B(px,py) = -2*( (px-x0)*dx + (py-y0)*dy + r0*dr )
	//   C(px,py) = (px-x0)^2 + (py-y0)^2 - r0^2
	A := d*d - dr*dr

	// Sample at the pixel's y-down top-left corner. Poppler's
	// SplashUnivariatePattern::getColor uses integer device-pixel indices, which
	// in our y-up iteration (where setPixelWithClip flips dstY = c.height-1-y)
	// becomes (x, y+1). Matters for radial shadings where iso-t curves bend
	// around the center.
	for y := yMin; y < yMax; y++ {
		for x := xMin; x < xMax; x++ {
			px, py := c.shadingPatternPoint(float64(x), float64(y)+1, inverse)

			fnInput, valid := popplerRadialParameter(
				px,
				py,
				x0,
				y0,
				r0,
				dx,
				dy,
				dr,
				A,
				extend,
				domainMin,
				domainMax,
			)
			if !valid {
				continue
			}

			colors, ok := colorCache.Evaluate(fnInput)
			if !ok {
				var err error
				colors, err = evaluateShadingColorFunctions(functions, []float64{fnInput})
				if err != nil {
					continue
				}
			}
			if len(colors) == 0 {
				continue
			}

			// Convert to RGBA color
			col := c.colorArrayToRGBA(colors)

			c.setPixelWithClip(x, y, col)
		}
	}

	return nil
}

func shadingUnivariateDomain(shading *entity.Shading) (float64, float64) {
	domain := shading.GetDomain()
	if domain[0] != 0 || domain[1] != 0 {
		return domain[0], domain[1]
	}
	return 0, 1
}

type univariateShadingColorCache struct {
	bounds []float64
	coeff  float64
	values [][]float64
	last   int
}

func (c *ImageCanvas) newUnivariateShadingColorCache(shading *entity.Shading, distance float64, bbox [4]float64) *univariateShadingColorCache {
	if shading == nil || distance <= 0 {
		return nil
	}
	functions := shading.GetFunctions()
	if len(functions) == 0 {
		return nil
	}
	domainMin, domainMax := shadingUnivariateDomain(shading)
	if domainMin == domainMax {
		return nil
	}

	area := math.Abs((bbox[2] - bbox[0]) * (bbox[3] - bbox[1]))
	if area <= 0 {
		return nil
	}

	const maxShadingColorCacheSize = 65536
	maxSizeF := math.Ceil(matrixNorm(c.transform) * distance)
	if math.IsNaN(maxSizeF) || math.IsInf(maxSizeF, 0) || maxSizeF > float64(maxShadingColorCacheSize) {
		return nil
	}
	maxSize := int(maxSizeF)
	if maxSize < 2 {
		maxSize = 2
	}
	if float64(maxSize) > area {
		return nil
	}

	cache := &univariateShadingColorCache{
		bounds: make([]float64, maxSize),
		coeff:  float64(maxSize-1) / (domainMax - domainMin),
		values: make([][]float64, maxSize),
		last:   1,
	}
	step := (domainMax - domainMin) / float64(maxSize-1)
	for i := 0; i < maxSize; i++ {
		t := domainMin + float64(i)*step
		colors, err := evaluateShadingColorFunctions(functions, []float64{t})
		if err != nil || len(colors) == 0 {
			return nil
		}
		cache.bounds[i] = t
		cache.values[i] = colors
	}
	return cache
}

func (c *univariateShadingColorCache) Evaluate(t float64) ([]float64, bool) {
	if c == nil || len(c.bounds) < 2 || len(c.values) != len(c.bounds) {
		return nil, false
	}
	last := c.last
	if last <= 0 || last >= len(c.bounds) {
		last = 1
	}
	if c.bounds[last-1] >= t {
		last = lowerBoundFloat64(c.bounds[:last], t)
	} else if c.bounds[last] < t {
		last = last + 1 + lowerBoundFloat64(c.bounds[last+1:], t)
	}
	if last < 1 {
		last = 1
	}
	if last >= len(c.bounds) {
		last = len(c.bounds) - 1
	}
	c.last = last

	upper := c.values[last]
	lower := c.values[last-1]
	if len(upper) != len(lower) {
		return nil, false
	}
	x := (t - c.bounds[last-1]) * c.coeff
	ix := 1.0 - x
	out := make([]float64, len(upper))
	for i := range out {
		out[i] = ix*lower[i] + x*upper[i]
	}
	return out, true
}

func lowerBoundFloat64(values []float64, target float64) int {
	lo, hi := 0, len(values)
	for lo < hi {
		mid := lo + (hi-lo)/2
		if values[mid] < target {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo
}

func matrixNorm(m [6]float64) float64 {
	i := m[0]*m[0] + m[1]*m[1]
	j := m[2]*m[2] + m[3]*m[3]
	f := 0.5 * (i + j)
	g := 0.5 * (i - j)
	h := m[0]*m[2] + m[1]*m[3]
	return math.Sqrt(f + math.Hypot(g, h))
}

func evaluateShadingColorFunctions(functions []entity.Function, inputs []float64) ([]float64, error) {
	if len(functions) == 0 {
		return nil, fmt.Errorf("shading has no function")
	}
	if len(functions) == 1 {
		return functions[0].Evaluate(inputs)
	}

	colors := make([]float64, 0, len(functions))
	for _, function := range functions {
		values, err := function.Evaluate(inputs)
		if err != nil {
			return nil, err
		}
		if len(values) == 0 {
			return nil, fmt.Errorf("shading function returned no values")
		}
		colors = append(colors, values[0])
	}
	return colors, nil
}

const radialEpsilon = 1.0 / 1024.0 / 1024.0

func popplerRadialParameter(
	px, py float64,
	x0, y0, r0 float64,
	dx, dy, dr float64,
	a float64,
	extend [2]bool,
	domainMin, domainMax float64,
) (float64, bool) {
	xs := px - x0
	ys := py - y0
	b := xs*dx + ys*dy + r0*dr
	c := xs*xs + ys*ys - r0*r0

	var s0, s1 float64
	if math.Abs(a) <= radialEpsilon {
		if math.Abs(b) <= radialEpsilon {
			return 0, false
		}
		s0 = 0.5 * c / b
		s1 = s0
	} else {
		d := b*b - a*c
		if d < 0 {
			return 0, false
		}
		sqrtD := math.Sqrt(d)
		invA := 1 / a
		s0 = (b + sqrtD) * invA
		s1 = (b - sqrtD) * invA
	}

	if value, ok := acceptPopplerRadialParameter(s0, r0, dr, extend, domainMin, domainMax); ok {
		return value, true
	}
	return acceptPopplerRadialParameter(s1, r0, dr, extend, domainMin, domainMax)
}

func acceptPopplerRadialParameter(
	s float64,
	r0 float64,
	dr float64,
	extend [2]bool,
	domainMin float64,
	domainMax float64,
) (float64, bool) {
	if r0+s*dr < 0 {
		return 0, false
	}
	switch {
	case s >= 0 && s <= 1:
		return domainMin + (domainMax-domainMin)*s, true
	case s < 0 && extend[0]:
		return domainMin, true
	case s > 1 && extend[1]:
		return domainMax, true
	default:
		return 0, false
	}
}

// drawFunctionBasedShading draws a function-based shading.
func (c *ImageCanvas) drawFunctionBasedShading(shading *entity.Shading, bbox [4]float64) error {
	domain := shading.GetDomain()
	matrix := shading.GetMatrix()

	functions := shading.GetFunctions()
	if len(functions) == 0 {
		return fmt.Errorf("function-based shading has no function")
	}

	inverse, err := c.shadingPatternInverseMatrix()
	if err != nil {
		return err
	}

	if domain[1] == domain[0] || domain[3] == domain[2] {
		return nil
	}
	// Rasterize the bounding box clamped to canvas bounds.
	xMin := max(0, int(math.Floor(bbox[0])))
	yMin := max(0, int(math.Floor(bbox[1])))
	xMax := min(c.width, int(math.Ceil(bbox[2])))
	yMax := min(c.height, int(math.Ceil(bbox[3])))
	if xMin >= xMax || yMin >= yMax {
		return nil
	}

	var uvBuf [2]float64
	for y := yMin; y < yMax; y++ {
		for x := xMin; x < xMax; x++ {
			// Map the device pixel center into shading space.
			px, py := c.shadingPatternPoint(float64(x)+0.5, float64(y)+0.5, inverse)

			// Apply matrix transformation
			sx := matrix[0]*px + matrix[2]*py + matrix[4]
			sy := matrix[1]*px + matrix[3]*py + matrix[5]

			// Check if point is in domain
			if sx < domain[0] || sx > domain[1] || sy < domain[2] || sy > domain[3] {
				continue
			}

			// Normalize to [0, 1]
			uvBuf[0] = (sx - domain[0]) / (domain[1] - domain[0])
			uvBuf[1] = (sy - domain[2]) / (domain[3] - domain[2])

			// Evaluate the shading function.
			colors, err := evaluateShadingColorFunctions(functions, uvBuf[:])
			if err != nil {
				continue
			}

			// Convert to RGBA color
			col := c.colorArrayToRGBA(colors)

			c.setPixelWithClip(x, y, col)
		}
	}

	return nil
}

// drawGouraudShading draws a Gouraud-shaded triangle mesh.
func (c *ImageCanvas) drawGouraudShading(shading *entity.Shading, bbox [4]float64) error {
	vertices := shading.GetVertices()
	if len(vertices) < 3 {
		return fmt.Errorf("gouraud shading requires at least 3 vertices")
	}

	clipBounds, ok := c.transformedShadingPixelBounds(shading)
	if !ok {
		return nil
	}

	// Simple triangle rendering with color interpolation
	// For proper implementation, would use scanline rasterization
	// with barycentric interpolation
	for i := 0; i < len(vertices)-2; i += 3 {
		if i+2 >= len(vertices) {
			break
		}

		v0 := c.transformShadingVertex(vertices[i])
		v1 := c.transformShadingVertex(vertices[i+1])
		v2 := c.transformShadingVertex(vertices[i+2])

		// Draw triangle with interpolated colors
		c.drawGouraudTriangle(v0, v1, v2, shading.GetFunctions(), clipBounds)
	}

	return nil
}

type gouraudScanVertex struct {
	x      int
	y      int
	colors []float64
}

type gouraudScanEdge struct {
	edge           [2]int
	limitMap       [2]float64
	colorSlope     []float64
	colorIntercept []float64
}

// drawGouraudTriangle draws a triangle with Gouraud shading.
func (c *ImageCanvas) drawGouraudTriangle(v0, v1, v2 entity.Vertex, functions []entity.Function, clipBounds image.Rectangle) {
	if c.drawGouraudTriangleScanline(v0, v1, v2, functions, clipBounds) {
		return
	}

	// Fall back to the older barycentric rasterizer for unsupported color layouts.
	c.drawGouraudTriangleBarycentric(v0, v1, v2, functions, clipBounds)
}

func (c *ImageCanvas) drawGouraudTriangleScanline(v0, v1, v2 entity.Vertex, functions []entity.Function, clipBounds image.Rectangle) bool {
	if len(v0.Colors) == 0 || len(v0.Colors) != len(v1.Colors) || len(v0.Colors) != len(v2.Colors) {
		return false
	}

	vertices := [3]gouraudScanVertex{
		c.newGouraudScanVertex(v0),
		c.newGouraudScanVertex(v1),
		c.newGouraudScanVertex(v2),
	}
	sortGouraudScanVertices(vertices[:])

	if (vertices[0].x-vertices[2].x)*(vertices[1].y-vertices[2].y)-(vertices[1].x-vertices[2].x)*(vertices[0].y-vertices[2].y) == 0 {
		return true
	}

	colorComps := len(vertices[0].colors)
	left := gouraudScanEdge{
		colorSlope:     make([]float64, colorComps),
		colorIntercept: make([]float64, colorComps),
	}
	right := gouraudScanEdge{
		colorSlope:     make([]float64, colorComps),
		colorIntercept: make([]float64, colorComps),
	}

	left.edge[0] = 0
	right.edge[0] = 0
	if vertices[0].y == vertices[1].y {
		left.edge[0] = 1
		left.edge[1] = 2
		right.edge[1] = 2
	} else {
		left.edge[1] = 1
		right.edge[1] = 2
	}
	if !configureGouraudScanEdge(vertices[:], &left) || !configureGouraudScanEdge(vertices[:], &right) {
		return true
	}

	xa := float64(vertices[1].y)*left.limitMap[0] + left.limitMap[1]
	xt := float64(vertices[1].y)*right.limitMap[0] + right.limitMap[1]
	if xa > xt {
		left, right = right, left
	}

	hasFurtherSegment := vertices[1].y < vertices[2].y
	leftColors := make([]float64, colorComps)
	rightColors := make([]float64, colorComps)
	curColors := make([]float64, colorComps)

	for y := vertices[0].y; y <= vertices[2].y; y++ {
		if hasFurtherSegment && y == vertices[1].y {
			if left.edge[1] == 1 {
				left.edge = [2]int{1, 2}
				if !configureGouraudScanEdge(vertices[:], &left) {
					return true
				}
			} else if right.edge[1] == 1 {
				right.edge = [2]int{1, 2}
				if !configureGouraudScanEdge(vertices[:], &right) {
					return true
				}
			}
			hasFurtherSegment = false
		}

		yf := float64(y)
		xa = yf*left.limitMap[0] + left.limitMap[1]
		xt = yf*right.limitMap[0] + right.limitMap[1]
		scanLimitL := splashRoundCoord(xa)
		scanLimitR := splashRoundCoord(xt)
		if scanLimitL > scanLimitR {
			continue
		}

		evaluateGouraudEdgeColors(left, y, leftColors)
		evaluateGouraudEdgeColors(right, y, rightColors)
		scanLeftColors := leftColors
		scanRightColors := rightColors

		if y < clipBounds.Min.Y || y >= clipBounds.Max.Y {
			continue
		}

		startX := scanLimitL
		if startX < clipBounds.Min.X {
			startX = clipBounds.Min.X
		}
		endX := scanLimitR
		if endX >= clipBounds.Max.X {
			endX = clipBounds.Max.X - 1
		}
		if startX > endX {
			continue
		}

		spanWidth := scanLimitR - scanLimitL
		for x := startX; x <= endX; x++ {
			if spanWidth == 0 {
				copy(curColors, scanLeftColors)
			} else {
				t := float64(x-scanLimitL) / float64(spanWidth)
				for i := 0; i < colorComps; i++ {
					curColors[i] = scanLeftColors[i] + (scanRightColors[i]-scanLeftColors[i])*t
				}
			}

			evaluatedColors, ok := evaluateGouraudTriangleColors(curColors, functions)
			if !ok {
				continue
			}
			if len(functions) > 0 {
				evaluatedColors = quantizeGouraudFunctionOutput(evaluatedColors)
			}
			c.setCanvasPixelWithClip(x, y, c.colorArrayToRGBA(evaluatedColors))
		}
	}

	return true
}

func (c *ImageCanvas) drawGouraudTriangleBarycentric(v0, v1, v2 entity.Vertex, functions []entity.Function, clipBounds image.Rectangle) {
	// Calculate bounding box of triangle
	xMin := int(math.Min(math.Min(v0.X, v1.X), v2.X))
	xMax := int(math.Max(math.Max(v0.X, v1.X), v2.X))
	yMin := int(math.Min(math.Min(v0.Y, v1.Y), v2.Y))
	yMax := int(math.Max(math.Max(v0.Y, v1.Y), v2.Y))

	if xMin < clipBounds.Min.X {
		xMin = clipBounds.Min.X
	}
	if yMin < clipBounds.Min.Y {
		yMin = clipBounds.Min.Y
	}
	if xMax >= clipBounds.Max.X {
		xMax = clipBounds.Max.X - 1
	}
	if yMax >= clipBounds.Max.Y {
		yMax = clipBounds.Max.Y - 1
	}
	if xMin > xMax || yMin > yMax {
		return
	}

	// Iterate over pixels in bounding box
	denom := (v1.Y-v2.Y)*(v0.X-v2.X) + (v2.X-v1.X)*(v0.Y-v2.Y)
	if denom == 0 || math.IsNaN(denom) || math.IsInf(denom, 0) {
		return
	}
	numComps := min(len(v0.Colors), min(len(v1.Colors), len(v2.Colors)))
	if numComps == 0 {
		return
	}
	var colorScratch [4]float64
	var colors []float64
	if numComps <= len(colorScratch) {
		colors = colorScratch[:numComps]
	} else {
		colors = make([]float64, numComps)
	}

	for y := yMin; y <= yMax; y++ {
		py := float64(y)
		for x := xMin; x <= xMax; x++ {
			px := float64(x)

			w0 := ((v1.Y-v2.Y)*(px-v2.X) + (v2.X-v1.X)*(py-v2.Y)) / denom
			w1 := ((v2.Y-v0.Y)*(px-v2.X) + (v0.X-v2.X)*(py-v2.Y)) / denom
			w2 := 1 - w0 - w1

			// Check if point is inside triangle
			if w0 < 0 || w1 < 0 || w2 < 0 {
				continue
			}

			for i := 0; i < numComps; i++ {
				colors[i] = w0*v0.Colors[i] + w1*v1.Colors[i] + w2*v2.Colors[i]
			}

			evaluatedColors, ok := evaluateGouraudTriangleColors(colors, functions)
			if !ok {
				continue
			}

			// Convert to RGBA color
			col := c.colorArrayToRGBA(evaluatedColors)

			c.setCanvasPixelWithClip(x, y, col)
		}
	}
}

func (c *ImageCanvas) newGouraudScanVertex(v entity.Vertex) gouraudScanVertex {
	return gouraudScanVertex{
		x:      splashRoundCoord(v.X),
		y:      splashRoundCoord(v.Y),
		colors: append([]float64(nil), v.Colors...),
	}
}

func splashRoundCoord(value float64) int {
	return int(math.Floor(value + 0.5))
}

func sortGouraudScanVertices(vertices []gouraudScanVertex) {
	if vertices[0].y > vertices[1].y {
		vertices[0], vertices[1] = vertices[1], vertices[0]
	}
	if vertices[1].y > vertices[2].y {
		vertices[1], vertices[2] = vertices[2], vertices[1]
		if vertices[0].y > vertices[1].y {
			vertices[0], vertices[1] = vertices[1], vertices[0]
		}
	}
}

func configureGouraudScanEdge(vertices []gouraudScanVertex, edge *gouraudScanEdge) bool {
	from := vertices[edge.edge[0]]
	to := vertices[edge.edge[1]]
	dy := to.y - from.y
	if dy == 0 {
		return false
	}

	edge.limitMap[0] = float64(to.x-from.x) / float64(dy)
	edge.limitMap[1] = float64(from.x) - float64(from.y)*edge.limitMap[0]
	for i := range edge.colorSlope {
		edge.colorSlope[i] = (to.colors[i] - from.colors[i]) / float64(dy)
		edge.colorIntercept[i] = from.colors[i] - float64(from.y)*edge.colorSlope[i]
	}

	return true
}

func evaluateGouraudEdgeColors(edge gouraudScanEdge, y int, out []float64) {
	yf := float64(y)
	for i := range out {
		out[i] = yf*edge.colorSlope[i] + edge.colorIntercept[i]
	}
}

func evaluateGouraudTriangleColors(colors []float64, functions []entity.Function) ([]float64, bool) {
	if len(functions) == 0 {
		return colors, true
	}

	switch {
	case len(functions) == 1:
		functionColors, err := functions[0].Evaluate(colors)
		if err != nil {
			return nil, false
		}
		return functionColors, true
	case len(colors) == 1:
		evaluatedColors := make([]float64, 0, len(functions))
		for _, function := range functions {
			functionColor, err := function.Evaluate([]float64{colors[0]})
			if err != nil || len(functionColor) == 0 {
				return nil, false
			}
			evaluatedColors = append(evaluatedColors, functionColor[0])
		}
		return evaluatedColors, true
	default:
		return nil, false
	}
}

func quantizeGouraudFunctionOutput(colors []float64) []float64 {
	const gfxColorComp1 = 0x10000

	out := make([]float64, len(colors))
	for i, component := range colors {
		out[i] = float64(int(component*gfxColorComp1)) / gfxColorComp1
	}
	return out
}

// drawPatchMeshShading draws a patch mesh shading.
func (c *ImageCanvas) drawPatchMeshShading(shading *entity.Shading, bbox [4]float64) error {
	vertices := shading.GetVertices()
	if len(vertices) < 4 {
		return fmt.Errorf("patch mesh shading requires at least 4 vertices")
	}

	clipBounds, ok := c.transformedShadingPixelBounds(shading)
	if !ok {
		return nil
	}

	// Simplified implementation - render patches as quads
	// Full implementation would render Coons or tensor-product patches
	for i := 0; i < len(vertices)-3; i += 4 {
		if i+3 >= len(vertices) {
			break
		}

		v0 := c.transformShadingVertex(vertices[i])
		v1 := c.transformShadingVertex(vertices[i+1])
		v2 := c.transformShadingVertex(vertices[i+2])
		v3 := c.transformShadingVertex(vertices[i+3])

		// Render as two triangles
		c.drawGouraudTriangle(v0, v1, v2, shading.GetFunctions(), clipBounds)
		c.drawGouraudTriangle(v0, v2, v3, shading.GetFunctions(), clipBounds)
	}

	return nil
}

// colorArrayToRGBA converts a color array to color.RGBA.
func (c *ImageCanvas) colorArrayToRGBA(colors []float64) color.RGBA {
	// Assume RGB color space
	var r, g, b, a uint8

	switch len(colors) {
	case 1:
		// Grayscale
		val := colorComponentToByte(colors[0])
		return color.RGBA{R: val, G: val, B: val, A: 255}
	case 3:
		// RGB
		r = colorComponentToByte(colors[0])
		g = colorComponentToByte(colors[1])
		b = colorComponentToByte(colors[2])
		a = 255
	case 4:
		return domaincolorspace.ConvertDeviceCMYKToRGBA(colors)
	default:
		return color.RGBA{R: 0, G: 0, B: 0, A: 255}
	}

	return color.RGBA{R: r, G: g, B: b, A: a}
}

func colorComponentToByte(component float64) uint8 {
	return domaincolorspace.ConvertComponentToByte(component)
}
