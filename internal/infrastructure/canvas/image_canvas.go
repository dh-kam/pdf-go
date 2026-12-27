//go:build !pdfgo_slim

// Package canvas provides canvas implementations for PDF rendering.
//
//revive:disable:exported
//nolint:unused
package canvas

import (
	"image"
	"image/color"
	"image/draw"

	"math"
	"reflect"

	"golang.org/x/image/vector"

	"github.com/dh-kam/pdf-go/internal/domain/canvas"
	"github.com/dh-kam/pdf-go/internal/domain/entity"
	"github.com/dh-kam/pdf-go/internal/domain/graphics"
	"github.com/dh-kam/pdf-go/internal/domain/renderer"
)

const (
	imageDirectCopyEpsilon = 1e-6
	maxPatternCellPixels   = 16 * 1024 * 1024
	maxPatternCellSize     = 8192
)

func shouldReplayTilingPatternPerTile(ops []renderer.Operator, cellWidth int, cellHeight int, stepMismatch bool) bool {
	// Stamp loses device-phase on small PGF cells. GeoTopo hatch cells are
	// ceil(2.98883*150/72)=7px — just above the old <=6 cutoff — so raise the
	// bound and also force replay for stroke-only micro-tiles.
	if cellWidth <= 8 || cellHeight <= 8 {
		return true
	}
	if stepMismatch && tilingPatternOperatorsContainFill(ops) {
		return true
	}
	if tilingPatternOperatorsContainStroke(ops) && (cellWidth <= 16 || cellHeight <= 16) {
		return true
	}
	return false
}

func tilingPatternOperatorsContainFill(ops []renderer.Operator) bool {
	for _, op := range ops {
		switch op.Opcode {
		case "f", "F", "f*", "B", "B*", "b", "b*":
			return true
		}
	}
	return false
}

func tilingPatternOperatorsContainStroke(ops []renderer.Operator) bool {
	for _, op := range ops {
		switch op.Opcode {
		case "S", "s", "B", "B*", "b", "b*":
			return true
		}
	}
	return false
}

func tilingPatternStepMismatch(cellWidth, cellHeight, xStep, yStep float64) bool {
	const eps = 1e-6
	return math.Abs(cellWidth-xStep) > eps || math.Abs(cellHeight-yStep) > eps
}

// ImageCanvas implements the Canvas interface using Go's image package.
type ImageCanvas struct {
	strokePattern       entity.Pattern
	fillPattern         entity.Pattern
	fillColor           color.Color
	strokeColor         color.Color
	transferRed         [256]uint8
	transferGreen       [256]uint8
	transferBlue        [256]uint8
	transferGray        [256]uint8
	transferActive      bool
	clipPath            *graphics.Path
	clipRect            *transformedAxisAlignedRect
	img                 *image.RGBA
	paperColor          color.RGBA
	clipMask            *image.Alpha
	currentPath         *graphics.Path
	stateStack          []*canvasState
	dashPattern         []float64
	transform           [6]float64
	textPosition        [2]float64
	lineWidth           float64
	dashPhase           float64
	miterLimit          float64
	lineJoin            int
	lineCap             int
	glyphRasterStrategy GlyphRasterStrategy
	height              int
	width               int
	inTextBlock         bool
	paperColorActive    bool
	// glyphTransform is the linear part of the text rendering matrix [a,b,c,d].
	// It scales/rotates glyph paths from user space to device space.
	glyphTransform [4]float64
	// pageYOriginPx is the exact float page height in canvas pixels (pageHeight_pt * scaleY).
	// Used for Y-coordinate baseline computation instead of the integer c.height, which
	// may differ by up to 1 pixel from the true float value due to ceiling rounding.
	pageYOriginPx float64
}

type canvasState struct {
	fillColor      color.Color
	strokeColor    color.Color
	strokePattern  entity.Pattern
	fillPattern    entity.Pattern
	transferRed    [256]uint8
	transferGreen  [256]uint8
	transferBlue   [256]uint8
	transferGray   [256]uint8
	transferActive bool
	clipPath       *graphics.Path
	clipRect       *transformedAxisAlignedRect
	clipMask       *image.Alpha
	dashPattern    []float64
	transform      [6]float64
	lineWidth      float64
	dashPhase      float64
	miterLimit     float64
	lineJoin       int
	lineCap        int
}

type glyphDrawCommand struct {
	kind entity.PathCmdType
	x    float64
	y    float64
	c1x  float64
	c1y  float64
	c2x  float64
	c2y  float64
}

// NewImageCanvas creates a new image canvas with the specified bounds.
func NewImageCanvas(bounds image.Rectangle) canvas.Canvas {
	width := bounds.Dx()
	height := bounds.Dy()

	return &ImageCanvas{
		img:            image.NewRGBA(bounds),
		width:          width,
		height:         height,
		fillColor:      color.Black,
		strokeColor:    color.Black,
		lineWidth:      1.0,
		lineCap:        0,
		lineJoin:       0,
		miterLimit:     10.0,
		dashPattern:    nil,
		dashPhase:      0,
		currentPath:    graphics.NewPath(),
		transform:      [6]float64{1, 0, 0, 1, 0, 0},
		glyphTransform: [4]float64{1, 0, 0, 1},
		textPosition:   [2]float64{0, 0},
		inTextBlock:    false,
	}
}

// SetColorTransfer sets Poppler-style RGB/gray transfer lookup tables.
func (c *ImageCanvas) SetColorTransfer(red, green, blue, gray [256]uint8, active bool) {
	c.transferRed = red
	c.transferGreen = green
	c.transferBlue = blue
	c.transferGray = gray
	c.transferActive = active
}

// SetOpaquePaperBackground initializes the Poppler paper backdrop.
func (c *ImageCanvas) SetOpaquePaperBackground(bg color.Color) {
	rgba := colorToRGBA(bg)
	rgba.A = 255
	draw.Draw(c.img, c.img.Bounds(), &image.Uniform{C: rgba}, image.Point{}, draw.Src)
	c.paperColor = rgba
	c.paperColorActive = true
}

// Width returns the canvas width.
func (c *ImageCanvas) Width() int {
	return c.width
}

// Height returns the canvas height.
func (c *ImageCanvas) Height() int {
	return c.height
}

// Bounds returns the canvas bounds.
func (c *ImageCanvas) Bounds() image.Rectangle {
	return c.img.Bounds()
}

// MoveTo moves the current position to (x, y).
func (c *ImageCanvas) MoveTo(x, y float64) {
	c.currentPath.AddCommand(&graphics.MoveTo{X: x, Y: y})
}

// LineTo draws a line to the specified position.
func (c *ImageCanvas) LineTo(x, y float64) {
	c.currentPath.AddCommand(&graphics.LineTo{X: x, Y: y})
}

// CurveTo draws a cubic Bézier curve.
func (c *ImageCanvas) CurveTo(c1x, c1y, c2x, c2y, x, y float64) {
	c.currentPath.AddCommand(&graphics.CurveTo{
		X1: c1x, Y1: c1y,
		X2: c2x, Y2: c2y,
		X3: x, Y3: y,
	})
}

// Rectangle draws a rectangle.
func (c *ImageCanvas) Rectangle(x, y, width, height float64) {
	c.currentPath.AddCommand(&graphics.MoveTo{X: x, Y: y})
	c.currentPath.AddCommand(&graphics.LineTo{X: x + width, Y: y})
	c.currentPath.AddCommand(&graphics.LineTo{X: x + width, Y: y + height})
	c.currentPath.AddCommand(&graphics.LineTo{X: x, Y: y + height})
	c.currentPath.AddCommand(&graphics.ClosePath{})
}

// ClosePath closes the current path.
func (c *ImageCanvas) ClosePath() {
	c.currentPath.AddCommand(&graphics.ClosePath{})
}

// Fill fills the current path using the fill color.
func (c *ImageCanvas) Fill() {
	c.renderPath(true)
	c.currentPath = graphics.NewPath()
}

// FillEvenOdd fills the current path using the even-odd rule.
func (c *ImageCanvas) FillEvenOdd() {
	c.renderPathEvenOdd()
	c.currentPath = graphics.NewPath()
}

// Stroke strokes the current path using the stroke color.
func (c *ImageCanvas) Stroke() {
	c.renderPath(false)
	c.currentPath = graphics.NewPath()
}

// FillAndStroke fills and strokes the current path while reusing transformed segments.
func (c *ImageCanvas) FillAndStroke() {
	commands := c.currentPath.GetCommands()
	if len(commands) == 0 {
		c.currentPath = graphics.NewPath()
		return
	}

	c.renderPath(true)
	stroke := colorToRGBA(c.strokeColor)
	strokeWidth := c.effectiveStrokeWidth()
	if len(c.dashPattern) == 0 && c.lineJoin == 0 {
		if c.renderClosedStrokeOutlines("FillAndStrokeClosedOutlines", commands, stroke, c.lineWidth) {
			c.currentPath = graphics.NewPath()
			return
		}
	}
	segments := c.applyDashPattern(c.buildTransformedStrokeSegments(commands))
	if len(segments) > 0 {
		c.renderStrokeSegments(segments, stroke, strokeWidth)
	}
	c.currentPath = graphics.NewPath()
}

// FillEvenOddAndStroke fills (even-odd) and strokes the current path while reusing transformed segments.
func (c *ImageCanvas) FillEvenOddAndStroke() {
	commands := c.currentPath.GetCommands()
	if len(commands) == 0 {
		c.currentPath = graphics.NewPath()
		return
	}

	segments := c.buildTransformedStrokeSegments(commands)
	if len(segments) == 0 {
		c.currentPath = graphics.NewPath()
		return
	}

	if c.fillPattern != nil {
		if c.renderPathFillPattern(commands, true) {
			stroke := colorToRGBA(c.strokeColor)
			strokeWidth := c.effectiveStrokeWidth()
			if len(c.dashPattern) == 0 && c.lineJoin == 0 {
				if c.renderClosedStrokeOutlines("FillEvenOddAndStrokePatternClosedOutlines", commands, stroke, c.lineWidth) {
					c.currentPath = graphics.NewPath()
					return
				}
			}
			dashedSegments := c.applyDashPattern(segments)
			c.renderStrokeSegments(dashedSegments, stroke, strokeWidth)
			c.currentPath = graphics.NewPath()
			return
		}
	}

	c.renderPathEvenOddFromSegments(segments, colorToRGBA(c.fillColor))
	stroke := colorToRGBA(c.strokeColor)
	strokeWidth := c.effectiveStrokeWidth()
	if len(c.dashPattern) == 0 && c.lineJoin == 0 {
		if c.renderClosedStrokeOutlines("FillEvenOddAndStrokeClosedOutlines", commands, stroke, c.lineWidth) {
			c.currentPath = graphics.NewPath()
			return
		}
	}
	dashedSegments := c.applyDashPattern(segments)
	c.renderStrokeSegments(dashedSegments, stroke, strokeWidth)
	c.currentPath = graphics.NewPath()
}

// Clip sets the current path as a clipping path (nonzero winding rule).
func (c *ImageCanvas) Clip() {
	previousClipPath := c.clipPath
	c.clipPath = c.currentPath.Clone()
	c.clipPath.SetFillRule(graphics.FillRuleNonZero)
	c.currentPath = graphics.NewPath()
	c.updateClipMask(previousClipPath)
}

// SetClipPathDirect sets a clipping path from evaluator path elements.
// Uses reflection to handle evaluator path types without circular imports.
func (c *ImageCanvas) SetClipPathDirect(elements []interface{}, fillRule graphics.FillRule) {
	previousClipPath := c.clipPath
	clipPath := graphics.NewPath()
	for _, elem := range elements {
		// Use reflection to extract X, Y fields from evaluator path elements
		val := reflect.ValueOf(elem)
		if val.Kind() == reflect.Ptr {
			val = val.Elem()
		}
		if val.Kind() == reflect.Struct {
			// Try to match by field names
			xField := val.FieldByName("X")
			yField := val.FieldByName("Y")
			x1Field := val.FieldByName("X1")
			y1Field := val.FieldByName("Y1")
			x2Field := val.FieldByName("X2")
			y2Field := val.FieldByName("Y2")

			// Check if this is a MoveTo/LineTo type (has X, Y)
			if xField.IsValid() && yField.IsValid() {
				xVal := xField.Float()
				yVal := yField.Float()

				// Check if there are more fields (CurveTo has X1, Y1, X2, Y2, X, Y)
				if x1Field.IsValid() && y1Field.IsValid() && x2Field.IsValid() && y2Field.IsValid() {
					// This is CurveTo
					clipPath.AddCommand(&graphics.CurveTo{
						X1: x1Field.Float(),
						Y1: y1Field.Float(),
						X2: x2Field.Float(),
						Y2: y2Field.Float(),
						X3: xVal,
						Y3: yVal,
					})
				} else {
					// Use type name to distinguish MoveTo from LineTo
					// Types from renderer package have names like "renderer.MoveTo"
					typeName := val.Type().Name()
					fullTypeName := val.Type().String() // Includes package name
					switch typeName {
					case "MoveTo", "renderer.MoveTo":
						clipPath.AddCommand(&graphics.MoveTo{X: xVal, Y: yVal})
					case "LineTo", "renderer.LineTo":
						clipPath.AddCommand(&graphics.LineTo{X: xVal, Y: yVal})
					default:
						// Fallback: check full type name for package-prefixed versions
						if fullTypeName == "renderer.MoveTo" {
							clipPath.AddCommand(&graphics.MoveTo{X: xVal, Y: yVal})
						} else if fullTypeName == "renderer.LineTo" {
							clipPath.AddCommand(&graphics.LineTo{X: xVal, Y: yVal})
						} else {
							// Unknown type - use MoveTo as fallback
							clipPath.AddCommand(&graphics.MoveTo{X: xVal, Y: yVal})
						}
					}
				}
			} else if val.NumField() == 0 {
				// Empty struct - Close
				clipPath.AddCommand(&graphics.ClosePath{})
			}
		} else if cmd, ok := elem.(graphics.PathCommand); ok {
			clipPath.AddCommand(cmd)
		}
	}
	clipPath.SetFillRule(fillRule)
	c.clipPath = clipPath
	c.currentPath = graphics.NewPath()
	c.updateClipMask(previousClipPath)
}

// SetClipPathObject sets a clipping path directly from an evaluator *renderer.Path
// without boxing path elements into []interface{} or using reflection.
func (c *ImageCanvas) SetClipPathObject(path *renderer.Path, fillRule graphics.FillRule) {
	if path == nil {
		return
	}
	previousClipPath := c.clipPath
	clipPath := graphics.NewPath()
	n := path.ElementCount()
	for i := 0; i < n; i++ {
		typ, x1, y1, x2, y2, x, y, ok := path.ElementAt(i)
		if !ok {
			continue
		}
		switch typ {
		case renderer.PathMoveTo:
			clipPath.AddCommand(&graphics.MoveTo{X: x, Y: y})
		case renderer.PathLineTo:
			clipPath.AddCommand(&graphics.LineTo{X: x, Y: y})
		case renderer.PathCurveTo:
			clipPath.AddCommand(&graphics.CurveTo{
				X1: x1, Y1: y1, X2: x2, Y2: y2, X3: x, Y3: y,
			})
		case renderer.PathClose:
			clipPath.AddCommand(&graphics.ClosePath{})
		}
	}
	clipPath.SetFillRule(fillRule)
	c.clipPath = clipPath
	c.currentPath = graphics.NewPath()
	c.updateClipMask(previousClipPath)
}

// EoClip sets the current path as a clipping path (even-odd rule).
func (c *ImageCanvas) EoClip() {
	previousClipPath := c.clipPath
	path := c.currentPath.Clone()
	path.SetFillRule(graphics.FillRuleEvenOdd)
	c.clipPath = path
	c.currentPath = graphics.NewPath()
	c.updateClipMask(previousClipPath)
}

// updateClipMask updates the clip mask based on the current clip path.
func (c *ImageCanvas) updateClipMask(previousClipPath *graphics.Path) {
	if c.clipPath == nil {
		c.clipMask = nil
		c.clipRect = nil
		return
	}

	commands := c.clipPath.GetCommands()
	if len(commands) == 0 {
		c.clipMask = nil
		c.clipRect = nil
		return
	}

	// Note: clipping path coordinates are in PDF space (Y-up), need Y-flip
	bounds, ok := c.pathBounds(commands, true)
	if !ok {
		return
	}

	// Check if we need even-odd fill rule
	useEvenOdd := c.clipPath.GetFillRule() == graphics.FillRuleEvenOdd

	previousMask := c.clipMask
	previousRect := c.clipRect
	if previousMask != nil && clipPathsEqual(previousClipPath, c.clipPath) {
		return
	}
	nextMask := image.NewAlpha(image.Rect(0, 0, c.width, c.height))

	if !useEvenOdd {
		if nextRect, rectOK := c.transformedAxisAlignedRect(commands); rectOK && (previousMask == nil || previousRect != nil) {
			if previousRect != nil {
				intersectedRect, ok := c.intersectTransformedAxisAlignedRects(*previousRect, nextRect)
				if !ok {
					c.clipMask = nextMask
					c.clipRect = nil
					return
				}
				nextRect = intersectedRect
			}
			c.clipMask = c.maskForTransformedRect(nextRect)
			c.clipRect = &nextRect
			return
		}
	}

	if useEvenOdd {
		// For even-odd rule: rasterize each subpath separately and XOR them
		// This simulates the even-odd winding rule
		subpaths := c.splitIntoSubpaths(commands)

		for _, subpathCmds := range subpaths {
			if len(subpathCmds) == 0 {
				continue
			}

			// Get bounds for this subpath
			subBounds, ok := c.pathBounds(subpathCmds, true)
			if !ok {
				continue
			}

			// Size temporary mask to subBounds (not full page) and XOR directly via Pix.
			subMask := image.NewAlpha(subBounds)

			// Rasterize this subpath
			ras := vector.NewRasterizer(subBounds.Dx(), subBounds.Dy())
			c.tracePathToRasterizer(ras, subpathCmds, subBounds.Min.X, subBounds.Min.Y, true, subBounds)
			c.drawRasterPathSafe(
				ras,
				subMask,
				subBounds,
				image.Opaque,
				image.Point{},
				"updateClipMask (subpath)",
			)

			// XOR with main clip mask over the intersection region.
			overlap := subBounds.Intersect(nextMask.Bounds())
			if overlap.Empty() {
				continue
			}
			w := overlap.Dx()
			for y := overlap.Min.Y; y < overlap.Max.Y; y++ {
				dstRow := nextMask.Pix[(y-nextMask.Rect.Min.Y)*nextMask.Stride+(overlap.Min.X-nextMask.Rect.Min.X):]
				srcRow := subMask.Pix[(y-subMask.Rect.Min.Y)*subMask.Stride+(overlap.Min.X-subMask.Rect.Min.X):]
				for x := 0; x < w; x++ {
					if srcRow[x] > 128 {
						if dstRow[x] > 0 {
							dstRow[x] = 0
						} else {
							dstRow[x] = 255
						}
					}
				}
			}
		}
	} else {
		// For nonzero rule: rasterize all paths normally
		ras := vector.NewRasterizer(bounds.Dx(), bounds.Dy())
		c.tracePathToRasterizer(ras, commands, bounds.Min.X, bounds.Min.Y, true, bounds)
		c.drawRasterPathSafe(
			ras,
			nextMask,
			bounds,
			image.Opaque,
			image.Point{},
			"updateClipMask",
		)
	}

	// PDF clipping path semantics intersect the new clip with the existing clip.
	if previousMask != nil {
		maskBounds := nextMask.Bounds()
		prevBounds := previousMask.Bounds()
		if maskBounds == prevBounds && nextMask.Stride == previousMask.Stride {
			for i, nextAlpha := range nextMask.Pix {
				nextMask.Pix[i] = intersectClipMaskAlpha(previousMask.Pix[i], nextAlpha)
			}
		} else {
			for y := maskBounds.Min.Y; y < maskBounds.Max.Y; y++ {
				dstRow := nextMask.Pix[(y-maskBounds.Min.Y)*nextMask.Stride:]
				for x := maskBounds.Min.X; x < maskBounds.Max.X; x++ {
					prevAlpha := previousMask.AlphaAt(x, y).A
					dstRow[x-maskBounds.Min.X] = intersectClipMaskAlpha(prevAlpha, dstRow[x-maskBounds.Min.X])
				}
			}
		}
	}

	c.clipMask = nextMask
	c.clipRect = nil
}

func clipPathsEqual(left, right *graphics.Path) bool {
	if left == nil || right == nil {
		return left == right
	}
	if left.GetFillRule() != right.GetFillRule() {
		return false
	}
	leftCommands := left.GetCommands()
	rightCommands := right.GetCommands()
	if len(leftCommands) != len(rightCommands) {
		return false
	}
	for i := range leftCommands {
		if !pathCommandsEqual(leftCommands[i], rightCommands[i]) {
			return false
		}
	}
	return true
}

func pathCommandsEqual(a, b graphics.PathCommand) bool {
	switch ca := a.(type) {
	case *graphics.MoveTo:
		cb, ok := b.(*graphics.MoveTo)
		return ok && ca != nil && cb != nil && *ca == *cb
	case *graphics.LineTo:
		cb, ok := b.(*graphics.LineTo)
		return ok && ca != nil && cb != nil && *ca == *cb
	case *graphics.CurveTo:
		cb, ok := b.(*graphics.CurveTo)
		return ok && ca != nil && cb != nil && *ca == *cb
	case *graphics.ClosePath:
		_, ok := b.(*graphics.ClosePath)
		return ok
	default:
		return reflect.DeepEqual(a, b)
	}
}

func intersectClipMaskAlpha(previousAlpha, nextAlpha uint8) uint8 {
	switch {
	case previousAlpha == 0 || nextAlpha == 0:
		return 0
	case previousAlpha == 255:
		return nextAlpha
	case nextAlpha == 255:
		return previousAlpha
	default:
		if previousAlpha < nextAlpha {
			return previousAlpha
		}
		return nextAlpha
	}
}

// splitIntoSubpaths splits path commands into subpaths (separated by MoveTo)
func (c *ImageCanvas) splitIntoSubpaths(commands []graphics.PathCommand) [][]graphics.PathCommand {
	var subpaths [][]graphics.PathCommand
	var currentSubpath []graphics.PathCommand

	for _, cmd := range commands {
		switch cmd.(type) {
		case *graphics.MoveTo:
			// Start a new subpath
			if len(currentSubpath) > 0 {
				subpaths = append(subpaths, currentSubpath)
			}
			currentSubpath = []graphics.PathCommand{cmd}
		default:
			if len(currentSubpath) > 0 {
				currentSubpath = append(currentSubpath, cmd)
			}
		}
	}

	if len(currentSubpath) > 0 {
		subpaths = append(subpaths, currentSubpath)
	}

	return subpaths
}

// Save saves the current canvas state.
func (c *ImageCanvas) Save() {
	state := &canvasState{
		transform:      c.transform,
		fillColor:      c.fillColor,
		strokeColor:    c.strokeColor,
		fillPattern:    c.fillPattern,
		strokePattern:  c.strokePattern,
		transferRed:    c.transferRed,
		transferGreen:  c.transferGreen,
		transferBlue:   c.transferBlue,
		transferGray:   c.transferGray,
		transferActive: c.transferActive,
		lineWidth:      c.lineWidth,
		lineCap:        c.lineCap,
		lineJoin:       c.lineJoin,
		miterLimit:     c.miterLimit,
		dashPattern:    c.dashPattern,
		dashPhase:      c.dashPhase,
		clipPath:       c.clipPath,
		clipRect:       c.clipRect,
		clipMask:       c.clipMask,
	}
	c.stateStack = append(c.stateStack, state)
}

// Restore restores the previous canvas state.
func (c *ImageCanvas) Restore() {
	if len(c.stateStack) == 0 {
		return
	}
	state := c.stateStack[len(c.stateStack)-1]
	c.stateStack = c.stateStack[:len(c.stateStack)-1]

	c.transform = state.transform
	c.fillColor = state.fillColor
	c.strokeColor = state.strokeColor
	c.transferRed = state.transferRed
	c.transferGreen = state.transferGreen
	c.transferBlue = state.transferBlue
	c.transferGray = state.transferGray
	c.transferActive = state.transferActive
	c.lineWidth = state.lineWidth
	c.lineCap = state.lineCap
	c.lineJoin = state.lineJoin
	c.miterLimit = state.miterLimit
	c.fillPattern = state.fillPattern
	c.strokePattern = state.strokePattern
	c.dashPattern = state.dashPattern
	c.dashPhase = state.dashPhase
	c.clipPath = state.clipPath
	c.clipRect = state.clipRect
	c.clipMask = state.clipMask
}

// Transform applies a transformation matrix.
func (c *ImageCanvas) Transform(matrix [6]float64) {
	// Multiply current transform by new transform
	newTransform := [6]float64{
		matrix[0]*c.transform[0] + matrix[2]*c.transform[1],
		matrix[1]*c.transform[0] + matrix[3]*c.transform[1],
		matrix[0]*c.transform[2] + matrix[2]*c.transform[3],
		matrix[1]*c.transform[2] + matrix[3]*c.transform[3],
		matrix[0]*c.transform[4] + matrix[2]*c.transform[5] + matrix[4],
		matrix[1]*c.transform[4] + matrix[3]*c.transform[5] + matrix[5],
	}
	c.transform = newTransform
}

// SetGlyphTransform sets the linear part [a,b,c,d] of the text rendering matrix
// for scaling/rotating glyph path coordinates from user space to device space.
func (c *ImageCanvas) SetGlyphTransform(t [4]float64) {
	c.glyphTransform = t
}

// SetPageYOriginPx sets the exact floating-point page height in canvas pixels
// (pageHeight_pt * scaleY). This is used for Y baseline calculation instead of
// the integer c.height, which may differ by a sub-pixel due to ceiling rounding.
func (c *ImageCanvas) SetPageYOriginPx(yOrigin float64) {
	c.pageYOriginPx = yOrigin
}

// canvasYOrigin returns the exact Y-down canvas origin when available.
// Poppler transforms paths and shadings in canvas space before integer clipping,
// so all PDF-space Y flips need the same origin.
func (c *ImageCanvas) canvasYOrigin() float64 {
	if c.pageYOriginPx > 0 {
		return c.pageYOriginPx
	}
	return float64(c.height)
}

// glyphYOrigin returns the float Y origin for glyph baseline computations.
func (c *ImageCanvas) glyphYOrigin() float64 {
	return c.canvasYOrigin()
}

// SetFillColor sets the fill color.
func (c *ImageCanvas) SetFillColor(c2 color.Color) {
	c.fillColor = c2
}

// SetStrokeColor sets the stroke color.
func (c *ImageCanvas) SetStrokeColor(c2 color.Color) {
	c.strokeColor = c2
}

// SetLineWidth sets the line width.
func (c *ImageCanvas) SetLineWidth(width float64) {
	c.lineWidth = width
}

// SetLineCap sets the line cap style (0=butt, 1=round, 2=square).
func (c *ImageCanvas) SetLineCap(cap int) {
	c.lineCap = cap
}

// SetLineJoin sets the line join style (0=miter, 1=round, 2=bevel).
func (c *ImageCanvas) SetLineJoin(join int) {
	c.lineJoin = join
}

// SetMiterLimit sets the miter limit.
func (c *ImageCanvas) SetMiterLimit(limit float64) {
	c.miterLimit = limit
}

// SetDashPattern sets the dash pattern.
func (c *ImageCanvas) SetDashPattern(dash []float64, phase float64) {
	c.dashPattern = dash
	c.dashPhase = phase
}

// Image returns the rendered image.
func (c *ImageCanvas) Image() image.Image {
	return c.img
}

// Reset clears the canvas and resets all state.
func (c *ImageCanvas) Reset() {
	draw.Draw(c.img, c.img.Bounds(), image.Transparent, image.Point{}, draw.Src)
	c.currentPath = graphics.NewPath()
	c.clipPath = nil
	c.clipRect = nil
	c.clipMask = nil
	c.stateStack = nil
	c.transform = [6]float64{1, 0, 0, 1, 0, 0}
	c.fillColor = color.Black
	c.strokeColor = color.Black
	c.transferRed = [256]uint8{}
	c.transferGreen = [256]uint8{}
	c.transferBlue = [256]uint8{}
	c.transferGray = [256]uint8{}
	c.transferActive = false
	c.paperColor = color.RGBA{}
	c.paperColorActive = false
	c.lineWidth = 1.0
	c.lineCap = 0
	c.lineJoin = 0
	c.miterLimit = 10.0
	c.dashPattern = nil
	c.dashPhase = 0
	c.textPosition = [2]float64{0, 0}
	c.inTextBlock = false
}

// transformPoint transforms a point using the current transform matrix.
func (c *ImageCanvas) transformPoint(x, y float64) (float64, float64) {
	tx := c.transform[0]*x + c.transform[2]*y + c.transform[4]
	ty := c.transform[1]*x + c.transform[3]*y + c.transform[5]
	return tx, ty
}
