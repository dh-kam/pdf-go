//go:build !pdfgo_slim

//revive:disable:exported
//nolint:unused
package canvas

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"

	"math"

	"golang.org/x/image/vector"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
	"github.com/dh-kam/pdf-go/internal/domain/graphics"
)

// renderPath renders the current path (either filled or stroked).
func (c *ImageCanvas) renderPath(fill bool) {
	commands := c.currentPath.GetCommands()
	if len(commands) == 0 {
		return
	}
	if !fill {
		if len(c.dashPattern) == 0 && c.lineJoin == 0 {
			if c.renderClosedStrokeOutlines("StrokeClosedOutlines", commands, colorToRGBA(c.strokeColor), c.lineWidth) {
				return
			}
		}
		segments := c.applyDashPattern(c.buildTransformedStrokeSegments(commands))
		if len(segments) == 0 {
			return
		}
		c.renderStrokeSegments(segments, colorToRGBA(c.strokeColor), c.effectiveStrokeWidth())
		return
	}

	if c.fillPattern != nil {
		if c.renderPathFillPattern(commands, false) {
			return
		}
	}

	bounds, ok := c.pathBounds(commands, true)
	if !ok {
		return
	}
	ras := vector.NewRasterizer(bounds.Dx(), bounds.Dy())
	c.tracePathToRasterizer(ras, commands, bounds.Min.X, bounds.Min.Y, true, bounds)

	// Convert to RGBA if needed
	rgba := colorToRGBA(c.fillColor)

	// Apply clipping if set
	if c.clipMask != nil {
		// Render only the local path region, then apply clip mask on the same region.
		tmpImg := image.NewRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
		if !c.drawRasterPathSafe(
			ras,
			tmpImg,
			tmpImg.Bounds(),
			&image.Uniform{rgba},
			image.Point{},
			"renderPath fill (clip path)",
		) {
			return
		}

		canvasBounds := c.img.Bounds()
		for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
			localY := y - bounds.Min.Y
			for x := bounds.Min.X; x < bounds.Max.X; x++ {
				localX := x - bounds.Min.X
				// Get the alpha from clip mask
				maskAlpha := c.clipMask.AlphaAt(x, y).A
				if maskAlpha == 0 {
					continue // Skip pixels outside clip region
				}

				// Get the color from the temporary image
				srcColor := tmpImg.RGBAAt(localX, localY)
				if srcColor.A == 0 {
					continue // Skip transparent pixels
				}

				srcMasked := applyPremultipliedAlpha(srcColor, maskAlpha)
				if srcMasked.A == 0 {
					continue
				}
				if x < canvasBounds.Min.X || x >= canvasBounds.Max.X ||
					y < canvasBounds.Min.Y || y >= canvasBounds.Max.Y {
					continue
				}
				dstColor := c.img.RGBAAt(x, y)
				c.img.SetRGBA(x, y, compositeOver(dstColor, srcMasked))
			}
		}
	} else {
		// No clipping, draw directly
		c.drawRasterPathSafe(
			ras,
			c.img,
			bounds,
			&image.Uniform{rgba},
			image.Point{},
			"renderPath fill",
		)
	}
}

func (c *ImageCanvas) drawRasterPathSafe(
	ras *vector.Rasterizer,
	dst draw.Image,
	bounds image.Rectangle,
	src image.Image,
	sp image.Point,
	context string,
) (ok bool) {
	if dst == nil || bounds.Empty() {
		return false
	}

	// Rasterizer internally expects destination-origin aligned paths.
	// For canvases with non-zero bounds origin (e.g. tiling pattern cells),
	// render into a temporary raster and then copy into the destination.
	if dst.Bounds().Min != (image.Point{}) {
		scratchBounds := image.Rect(0, 0, bounds.Dx(), bounds.Dy())
		scratch := image.NewRGBA(scratchBounds)
		if tmpOK := c.drawRasterPathSafeWithScratch(ras, scratch, scratchBounds, src, sp, context); !tmpOK {
			return false
		}

		for y := 0; y < bounds.Dy(); y++ {
			for x := 0; x < bounds.Dx(); x++ {
				tmpColor := scratch.RGBAAt(x, y)
				if tmpColor.A == 0 {
					continue
				}

				dstX := bounds.Min.X + x
				dstY := bounds.Min.Y + y
				if dstX < dst.Bounds().Min.X || dstX >= dst.Bounds().Max.X ||
					dstY < dst.Bounds().Min.Y || dstY >= dst.Bounds().Max.Y {
					continue
				}
				dst.Set(dstX, dstY, tmpColor)
			}
		}

		return true
	}

	ok = true
	defer func() {
		if rec := recover(); rec != nil {
			ok = false
			fmt.Printf("Warning: rasterizer draw panic in %s (dst=%v bounds=%v): %v\n", context, dst.Bounds(), bounds, rec)
		}
	}()

	ras.Draw(dst, bounds, src, sp)
	return
}

func (c *ImageCanvas) drawRasterPathSafeWithScratch(
	ras *vector.Rasterizer,
	dst *image.RGBA,
	bounds image.Rectangle,
	src image.Image,
	sp image.Point,
	context string,
) (ok bool) {
	if dst == nil || bounds.Empty() {
		return false
	}

	ok = true
	defer func() {
		if rec := recover(); rec != nil {
			ok = false
			fmt.Printf("Warning: rasterizer draw panic in %s (scratch dst=%v bounds=%v): %v\n", context, dst.Bounds(), bounds, rec)
		}
	}()

	ras.Draw(dst, bounds, src, sp)
	return
}

func (c *ImageCanvas) renderPathFillPattern(commands []graphics.PathCommand, evenOdd bool) bool {
	if c.fillPattern == nil {
		return false
	}
	binaryClipAlpha := c.usesPopplerBinaryClipAlphaForPatternFill()

	rect, rectOK := c.transformedAxisAlignedRect(commands)
	var bounds image.Rectangle
	var ok bool
	var mask *image.Alpha
	if rectOK && !evenOdd {
		bounds = rect.pixelBounds
		ok = !bounds.Empty()
	} else {
		bounds, ok = c.pathBounds(commands, true)
		if !ok {
			return false
		}
		mask = c.createPathMask(commands, bounds, evenOdd)
		if mask == nil {
			return false
		}
	}

	patternCanvas := NewImageCanvas(c.img.Bounds()).(*ImageCanvas)
	patternCanvas.fillColor = c.fillColor
	patternCanvas.strokeColor = c.strokeColor
	patternCanvas.fillPattern = c.fillPattern
	patternCanvas.strokePattern = c.strokePattern
	patternCanvas.pageYOriginPx = c.glyphYOrigin()

	patternBBox := [4]float64{
		float64(bounds.Min.X),
		float64(bounds.Min.Y),
		float64(bounds.Max.X),
		float64(bounds.Max.Y),
	}

	switch pattern := c.fillPattern.(type) {
	case *entity.TilingPattern:
		if err := patternCanvas.DrawTilingPattern(pattern, patternBBox); err != nil {
			return false
		}
	case *entity.ShadingPattern:
		effectivePattern := entity.NewShadingPattern(pattern.Name(), pattern.GetShading())
		effectivePattern.SetMatrix(graphics.MultiplyMatrix(c.transform, pattern.Matrix()))
		if err := patternCanvas.DrawShadingPattern(effectivePattern, patternBBox); err != nil {
			return false
		}
	default:
		return false
	}

	patternImage, ok := patternCanvas.Image().(*image.RGBA)
	if !ok {
		return false
	}
	alphaRect := rect
	alphaRectOK := rectOK
	clipMask := c.clipMask
	if rectOK && c.clipRect != nil {
		intersectedRect, ok := c.intersectTransformedAxisAlignedRects(rect, *c.clipRect)
		if !ok {
			return true
		}
		alphaRect = intersectedRect
		bounds = bounds.Intersect(intersectedRect.pixelBounds)
		if bounds.Empty() {
			return true
		}
		clipMask = nil
	}

	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			alpha := c.patternFillPixelAlpha(x, y, alphaRect, alphaRectOK, mask)
			if alpha == 0 {
				continue
			}
			if clipMask != nil {
				clipAlpha := clipMask.AlphaAt(x, y).A
				if clipAlpha == 0 {
					continue
				}
				alpha = intersectClipMaskAlpha(alpha, clipAlpha)
			}
			if binaryClipAlpha && alpha > 0 {
				alpha = 255
			}

			srcColor := patternImage.RGBAAt(x, y)
			dstColor := c.img.RGBAAt(x, y)
			srcColor = applyPremultipliedAlpha(srcColor, alpha)
			if srcColor.A == 0 {
				continue
			}
			c.img.SetRGBA(x, y, c.applyColorTransfer(compositeOver(dstColor, srcColor)))
		}
	}
	return true
}

func (c *ImageCanvas) usesPopplerBinaryClipAlphaForPatternFill() bool {
	_, _, _, fillAlpha := c.fillColor.RGBA()
	if fillAlpha != 0xffff {
		return false
	}
	pattern, ok := c.fillPattern.(*entity.ShadingPattern)
	if !ok {
		return false
	}
	shading := pattern.GetShading()
	if shading == nil {
		return false
	}
	switch shading.GetShadingType() {
	case entity.ShadingFreeFormGouraud, entity.ShadingLatticeGouraud:
		return true
	default:
		return false
	}
}

type transformedAxisAlignedRect struct {
	minX        float64
	minY        float64
	maxX        float64
	maxY        float64
	pixelBounds image.Rectangle
}

func (c *ImageCanvas) pathBounds(commands []graphics.PathCommand, applyTransform bool) (image.Rectangle, bool) {
	minX := math.MaxFloat64
	minY := math.MaxFloat64
	maxX := -math.MaxFloat64
	maxY := -math.MaxFloat64
	hasPoint := false
	heightF := c.canvasYOrigin()
	boundsOffsetX := float64(c.img.Bounds().Min.X)
	boundsOffsetY := float64(c.img.Bounds().Min.Y)

	updateBounds := func(x, y float64) {
		if x < minX {
			minX = x
		}
		if x > maxX {
			maxX = x
		}
		if y < minY {
			minY = y
		}
		if y > maxY {
			maxY = y
		}
		hasPoint = true
	}

	var startX, startY float64
	hasCurrent := false

	toCanvasXY := func(x, y float64) (float64, float64) {
		if applyTransform {
			tx, ty := c.transformPoint(x, y)
			return tx - boundsOffsetX, heightF - ty + boundsOffsetY
		}
		// applyTransform=false: coordinates are already in canvas space (Y-down)
		// No Y-flip needed
		return x - boundsOffsetX, y + boundsOffsetY
	}

	for _, command := range commands {
		switch cmd := command.(type) {
		case *graphics.MoveTo:
			startX, startY = toCanvasXY(cmd.X, cmd.Y)
			hasCurrent = true
			updateBounds(startX, startY)
		case *graphics.LineTo:
			if !hasCurrent {
				// Cairo behavior: lineto without current point acts as moveto
				startX, startY = toCanvasXY(cmd.X, cmd.Y)
				hasCurrent = true
				updateBounds(startX, startY)
				continue
			}
			nextX, nextY := toCanvasXY(cmd.X, cmd.Y)
			updateBounds(nextX, nextY)
		case *graphics.CurveTo:
			if !hasCurrent {
				// Cairo behavior: curveto without current point uses first control point as implicit moveto
				startX, startY = toCanvasXY(cmd.X1, cmd.Y1)
				hasCurrent = true
				updateBounds(startX, startY)
			}
			c1x, c1y := toCanvasXY(cmd.X1, cmd.Y1)
			c2x, c2y := toCanvasXY(cmd.X2, cmd.Y2)
			endX, endY := toCanvasXY(cmd.X3, cmd.Y3)
			updateBounds(c1x, c1y)
			updateBounds(c2x, c2y)
			updateBounds(endX, endY)
		case *graphics.ClosePath:
			if !hasCurrent {
				continue
			}
			updateBounds(startX, startY)
		}
	}

	if !hasPoint {
		return image.Rectangle{}, false
	}

	clampedMinX := math.Max(0, math.Floor(minX))
	clampedMinY := math.Max(0, math.Floor(minY))
	clampedMaxX := math.Min(float64(c.width), math.Ceil(maxX))
	clampedMaxY := math.Min(float64(c.height), math.Ceil(maxY))
	if clampedMaxX <= clampedMinX || clampedMaxY <= clampedMinY {
		return image.Rectangle{}, false
	}

	return image.Rect(int(clampedMinX), int(clampedMinY), int(clampedMaxX), int(clampedMaxY)), true
}

func (c *ImageCanvas) transformedAxisAlignedRect(commands []graphics.PathCommand) (transformedAxisAlignedRect, bool) {
	if len(commands) != 5 {
		return transformedAxisAlignedRect{}, false
	}

	move, ok := commands[0].(*graphics.MoveTo)
	if !ok {
		return transformedAxisAlignedRect{}, false
	}
	line1, ok := commands[1].(*graphics.LineTo)
	if !ok {
		return transformedAxisAlignedRect{}, false
	}
	line2, ok := commands[2].(*graphics.LineTo)
	if !ok {
		return transformedAxisAlignedRect{}, false
	}
	line3, ok := commands[3].(*graphics.LineTo)
	if !ok {
		return transformedAxisAlignedRect{}, false
	}
	if _, ok := commands[4].(*graphics.ClosePath); !ok {
		return transformedAxisAlignedRect{}, false
	}

	p0x, p0y := c.toImageSpacePoint(move.X, move.Y)
	p1x, p1y := c.toImageSpacePoint(line1.X, line1.Y)
	p2x, p2y := c.toImageSpacePoint(line2.X, line2.Y)
	p3x, p3y := c.toImageSpacePoint(line3.X, line3.Y)
	points := [4][2]float64{
		{p0x, p0y},
		{p1x, p1y},
		{p2x, p2y},
		{p3x, p3y},
	}

	const eps = 1e-6
	if !approxEqual(points[0][1], points[1][1], eps) ||
		!approxEqual(points[1][0], points[2][0], eps) ||
		!approxEqual(points[2][1], points[3][1], eps) ||
		!approxEqual(points[3][0], points[0][0], eps) {
		return transformedAxisAlignedRect{}, false
	}

	minX := math.Min(points[0][0], points[2][0])
	maxX := math.Max(points[0][0], points[2][0])
	minY := math.Min(points[0][1], points[2][1])
	maxY := math.Max(points[0][1], points[2][1])
	if maxX <= minX || maxY <= minY {
		return transformedAxisAlignedRect{}, false
	}

	pixelBounds := image.Rect(
		int(math.Max(0, math.Floor(minX))),
		int(math.Max(0, math.Floor(minY))),
		int(math.Min(float64(c.width), math.Ceil(maxX))),
		int(math.Min(float64(c.height), math.Ceil(maxY))),
	)
	if pixelBounds.Empty() {
		return transformedAxisAlignedRect{}, false
	}

	return transformedAxisAlignedRect{
		minX:        minX,
		minY:        minY,
		maxX:        maxX,
		maxY:        maxY,
		pixelBounds: pixelBounds,
	}, true
}

func (c *ImageCanvas) intersectTransformedAxisAlignedRects(
	left transformedAxisAlignedRect,
	right transformedAxisAlignedRect,
) (transformedAxisAlignedRect, bool) {
	minX := math.Max(left.minX, right.minX)
	minY := math.Max(left.minY, right.minY)
	maxX := math.Min(left.maxX, right.maxX)
	maxY := math.Min(left.maxY, right.maxY)
	if maxX <= minX || maxY <= minY {
		return transformedAxisAlignedRect{}, false
	}

	pixelBounds := image.Rect(
		int(math.Max(0, math.Floor(minX))),
		int(math.Max(0, math.Floor(minY))),
		int(math.Min(float64(c.width), math.Ceil(maxX))),
		int(math.Min(float64(c.height), math.Ceil(maxY))),
	)
	if pixelBounds.Empty() {
		return transformedAxisAlignedRect{}, false
	}

	return transformedAxisAlignedRect{
		minX:        minX,
		minY:        minY,
		maxX:        maxX,
		maxY:        maxY,
		pixelBounds: pixelBounds,
	}, true
}

func (c *ImageCanvas) maskForTransformedRect(rect transformedAxisAlignedRect) *image.Alpha {
	mask := image.NewAlpha(image.Rect(0, 0, c.width, c.height))
	bounds := rect.pixelBounds.Intersect(mask.Bounds())
	if bounds.Empty() {
		return mask
	}

	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			alpha := c.patternFillPixelAlpha(x, y, rect, true, nil)
			if alpha == 0 {
				continue
			}
			mask.SetAlpha(x, y, color.Alpha{A: alpha})
		}
	}

	return mask
}

func (c *ImageCanvas) toImageSpacePoint(x, y float64) (float64, float64) {
	tx, ty := c.transformPoint(x, y)
	return tx - float64(c.img.Bounds().Min.X), c.canvasYOrigin() - ty + float64(c.img.Bounds().Min.Y)
}

func (c *ImageCanvas) patternFillPixelAlpha(
	x, y int,
	rect transformedAxisAlignedRect,
	rectOK bool,
	mask *image.Alpha,
) uint8 {
	if rectOK {
		return splashRectCoverageAlpha(x, y, rect)
	}
	if mask == nil {
		return 0
	}
	return mask.AlphaAt(x, y).A
}

var splashAAGamma = [...]uint8{0, 4, 11, 21, 32, 45, 59, 74, 90, 108, 126, 145, 166, 187, 209, 231, 255}

func splashRectCoverageAlpha(x, y int, rect transformedAxisAlignedRect) uint8 {
	const aaSize = 4

	yMinI := int(math.Floor(rect.minY))
	yMaxI := int(math.Ceil(rect.maxY)) - 1
	if y < yMinI || y > yMaxI {
		return 0
	}

	firstSubpixel := x * aaSize
	lastSubpixel := firstSubpixel + aaSize - 1
	rectFirstSubpixel := int(math.Floor(rect.minX * aaSize))
	rectLastSubpixel := int(math.Floor(rect.maxX * aaSize))
	if rectFirstSubpixel > firstSubpixel {
		firstSubpixel = rectFirstSubpixel
	}
	if rectLastSubpixel < lastSubpixel {
		lastSubpixel = rectLastSubpixel
	}
	if lastSubpixel < firstSubpixel {
		return 0
	}

	xCoverage := lastSubpixel - firstSubpixel + 1
	if xCoverage > aaSize {
		xCoverage = aaSize
	}
	return splashAAGamma[xCoverage*aaSize]
}

func approxEqual(left, right, eps float64) bool {
	return math.Abs(left-right) <= eps
}
