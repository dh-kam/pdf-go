package splash

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"os"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
	"github.com/dh-kam/pdf-go/internal/domain/renderer"
	"github.com/dh-kam/pdf-go/internal/infrastructure/splash/xpath"
)

// SetFillPattern installs a domain Pattern as the fill source for subsequent
// Fill calls (Splash::setFillPattern, Splash.cc:1601).
//
// Patterns flow through two paths in the renderer:
//   - Shading patterns invoked by the `sh` operator come straight to
//     DrawShadingPattern below, which routes to FillAxialShading /
//     FillRadialShading / FillGouraudTriangleShadedFill directly — they do
//     NOT pass through SetFillPattern.
//   - Tiling patterns invoked by `scn` + `f` set the pattern here and rely on
//     the next Fill() to honour it. We translate axial/radial shading patterns
//     into splash shaders here as well.
//
// IMPORTANT (P4 hotfix 2026-04-27): when pattern == nil this MUST be a no-op.
// renderer.Evaluator.syncCanvasColors calls SetFillPattern unconditionally
// after SetFillColor; passing nil here used to fall through and overwrite the
// fillPattern with a BLACK solid, producing the all-black 011-google-doc and
// 022-pdfkit pages observed in the corpus. Mirror image_canvas's nil
// passthrough so the SetFillColor solid we just installed survives.
func (c *splashCanvas) SetFillPattern(pattern entity.Pattern) {
	if c.s == nil || c.s.bitmap == nil {
		return
	}
	if pattern == nil {
		// Preserve the fillPattern installed by SetFillColor — image_canvas
		// stores nil here as a marker; for splash the equivalent is "leave the
		// solid color pattern untouched".
		c.pendingFillTilingPattern = nil
		c.pendingFillTilingTint = Color{}
		c.pendingFillShadingPattern = nil
		return
	}
	mode := c.s.bitmap.Mode()
	if tp, ok := pattern.(*entity.TilingPattern); ok && tp != nil {
		tint := c.currentFillPatternColor(mode)
		c.pendingFillTilingPattern = tp
		c.pendingFillTilingTint = tint
		c.pendingFillShadingPattern = nil
		if splashPattern := c.buildSplashTilingPattern(tp, tint); splashPattern != nil {
			c.s.SetFillPattern(splashPattern)
		}
		return
	}
	c.pendingFillTilingPattern = nil
	c.pendingFillTilingTint = Color{}
	c.pendingFillShadingPattern = nil
	if shp, ok := pattern.(*entity.ShadingPattern); ok && shp != nil {
		if shading := shp.GetShading(); shading != nil {
			switch shading.GetShadingType() {
			case entity.ShadingAxial:
				if shader, err := c.buildAxialPatternShader(shp.Name(), shading, shp.Matrix(), mode); err == nil {
					c.s.SetFillPattern(shader)
					if c.shouldUsePattern2SCNShadedFill(shading) {
						c.pendingFillShadingPattern = shp
					}
					return
				}
			case entity.ShadingRadial:
				if shader, err := c.buildRadialPatternShader(shp.Name(), shading, shp.Matrix(), mode); err == nil {
					c.s.SetFillPattern(shader)
					if c.shouldUsePattern2SCNShadedFill(shading) {
						c.pendingFillShadingPattern = shp
					}
					return
				}
			case entity.ShadingCoonsPatch, entity.ShadingTensorProductPatch:
				if len(shading.GetPatches()) > 0 {
					c.pendingFillShadingPattern = shp
					return
				}
			case entity.ShadingFreeFormGouraud, entity.ShadingLatticeGouraud:
				if shader, err := c.buildGouraudPatternShader(shading, shp.Matrix(), mode); err == nil {
					c.pendingFillShadingPattern = shp
					c.s.SetFillPattern(shader)
					return
				}
			}
		}
	}
	// Unknown non-nil patterns leave the solid fill pattern from SetFillColor in
	// place. Clobbering with black-solid here would lose the user's color for any
	// subsequent solid Fill() that races the pattern install.
}

// SetStrokePattern mirrors SetFillPattern for stroke ops (Splash.cc:1595).
//
// Same routing logic as SetFillPattern: shading patterns get translated into
// splash shaders; nil and other pattern kinds leave the SetStrokeColor solid
// in place.
func (c *splashCanvas) SetStrokePattern(pattern entity.Pattern) {
	if c.s == nil || c.s.bitmap == nil {
		return
	}
	if pattern == nil {
		return
	}
	mode := c.s.bitmap.Mode()
	if shp, ok := pattern.(*entity.ShadingPattern); ok && shp != nil {
		if shading := shp.GetShading(); shading != nil {
			switch shading.GetShadingType() {
			case entity.ShadingAxial:
				if shader, err := c.buildAxialPatternShader(shp.Name(), shading, shp.Matrix(), mode); err == nil {
					c.s.SetStrokePattern(shader)
					return
				}
			case entity.ShadingRadial:
				if shader, err := c.buildRadialPatternShader(shp.Name(), shading, shp.Matrix(), mode); err == nil {
					c.s.SetStrokePattern(shader)
					return
				}
			case entity.ShadingFreeFormGouraud, entity.ShadingLatticeGouraud,
				entity.ShadingCoonsPatch, entity.ShadingTensorProductPatch:
				if shader, err := c.buildGouraudPatternShader(shading, shp.Matrix(), mode); err == nil {
					c.s.SetStrokePattern(shader)
					return
				}
			}
		}
	}
}

// DrawTilingPattern wires entity.TilingPattern → Splash.FillWithTilingPattern
// (PDF 1.7 §8.7.3.3, Splash.cc:2324 fill driver; SplashOutputDev.cc:doTiling).
//
// P4-Dev4 (Phase 4): the cell content stream is now executed by recursing
// through a fresh renderer.Evaluator into a sub-splashCanvas. The resulting
// cell bitmap is wrapped as splash.TilingPattern and the bbox is filled by
// FillWithTilingPattern. When the pattern carries no content (or evaluation
// fails) we fall back to the diagonal-stripe synth cell from Phase 3 so the
// fill remains visible.
func (c *splashCanvas) currentFillPatternColor(mode ColorMode) Color {
	if c != nil && c.s != nil {
		if solid, ok := c.s.state.fillPattern.(*SolidColor); ok && solid != nil {
			var tint Color
			if solid.GetColor(0, 0, &tint) {
				return tint
			}
		}
	}
	return convertColor(color.Black, mode)
}

func isFiniteMatrix6(m [6]float64) bool {
	for _, v := range m {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	return true
}

// fillPendingTilingPatternPoppler mirrors Poppler's SplashOutputDev::tilingPatternFill
// (SplashOutputDev.cc:4213-4436) and Gfx::doTilingPatternFill tile range computation
// (Gfx.cc:2098-2217). When xStep == bboxWidth, yStep == bboxHeight, and
// repeatX*repeatY > 4, it rasterizes one tile into a temporary SplashBitmap at the
// exact Poppler surface_width x surface_height and composites the tiled bitmap via
// Splash::blitImage (doFastBlit) or Splash::drawImage with tilingBitmapSrc.
func (c *splashCanvas) fillPendingTilingPatternPoppler(evenOdd bool) bool {
	if c == nil || c.s == nil || c.s.bitmap == nil || c.path == nil || c.path.Length() == 0 {
		return false
	}
	pattern := c.pendingFillTilingPattern
	if pattern == nil || len(pattern.GetContent()) == 0 {
		return false
	}

	bbox := pattern.GetBBox()
	width := bbox[2] - bbox[0]
	height := bbox[3] - bbox[1]
	xStep := math.Abs(pattern.GetXStep())
	yStep := math.Abs(pattern.GetYStep())
	if xStep == 0 || yStep == 0 || width <= 0 || height <= 0 || xStep != width || yStep != height {
		return false
	}

	ctmBase := pattern.Matrix()
	if !c.yDownBase {
		ctmBase = flipYMatrix(ctmBase, c.canvasYOrigin())
	}
	if !isFiniteMatrix6(ctmBase) {
		return false
	}
	invCTM, ok := invertAffine(ctmBase)
	if !ok || !isFiniteMatrix6(invCTM) {
		return false
	}

	ops, err := newTilingPatternEvaluator(pattern).ParseContentOperators(pattern.GetContent())
	if err != nil || len(ops) == 0 {
		return false
	}

	origPath := c.path
	c.s.SaveState()
	// Mirror Poppler's GfxState::clip() updating the vector clip bbox alongside
	// SplashOutputDev::clip() so VectorEffectiveBounds() returns the true
	// path-intersected clip bbox (and small-repeat patterns like 1x1 fall back
	// to drawForm replay per SplashOutputDev.cc:4344).
	c.intersectCurrentPathVectorClipBounds()
	if err := c.s.ClipToPath(origPath, evenOdd); err != nil {
		_ = c.s.RestoreState()
		return false
	}

	cxMin, cyMin, cxMax, cyMax, ok := c.s.ensureClip().VectorEffectiveBounds()
	if !ok || cxMin > cxMax || cyMin > cyMax {
		_ = c.s.RestoreState()
		return true
	}

	// Transform device clip bbox into pattern space (Gfx.cc:2118-2179).
	pXMin, pYMin, pXMax, pYMax := transformedBBoxBounds([4]float64{cxMin, cyMin, cxMax, cyMax}, invCTM)
	x0 := int(math.Ceil((pXMin - bbox[2]) / xStep))
	x1 := int(math.Floor((pXMax - bbox[0]) / xStep)) + 1
	y0 := int(math.Ceil((pYMin - bbox[3]) / yStep))
	y1 := int(math.Floor((pYMax - bbox[1]) / yStep)) + 1
	if x1 <= x0 || y1 <= y0 {
		_ = c.s.RestoreState()
		return true
	}

	// SplashOutputDev::tilingPatternFill (SplashOutputDev.cc:4244-4377).
	ctm := composeMatrix(ctmBase, [6]float64{1, 0, 0, 1, bbox[0], bbox[1]})
	if !isFiniteMatrix6(ctm) || (ctm[0] == 0 && ctm[1] == 0) {
		_ = c.s.RestoreState()
		return false
	}

	var matc [6]float64
	matc[4] = float64(x0)*xStep*ctm[0] + float64(y0)*yStep*ctm[2] + ctm[4]
	matc[5] = float64(x0)*xStep*ctm[1] + float64(y0)*yStep*ctm[3] + ctm[5]

	var kx, ky float64
	if math.Abs(ctm[1]) > math.Abs(ctm[0]) {
		kx = -ctm[1]
		ky = ctm[2] - (ctm[0]*ctm[3])/ctm[1]
	} else {
		kx = ctm[0]
		ky = ctm[3] - (ctm[1]*ctm[2])/ctm[0]
	}
	resultWidth := int(math.Ceil(math.Abs(kx * width * float64(x1-x0))))
	resultHeight := int(math.Ceil(math.Abs(ky * height * float64(y1-y0))))

	ptm := pattern.Matrix()
	dpiX, dpiY := 1.0, 1.0
	if pattern.HasRawMatrix() {
		ptm = pattern.RawMatrix()
		dx, dy := pattern.DPIScale()
		if dx > 0 && dy > 0 {
			dpiX, dpiY = dx, dy
		}
	}
	m1 := [6]float64{
		math.Max(math.Abs(ptm[0]), math.Abs(ptm[2])) * dpiX, 0,
		0, math.Max(math.Abs(ptm[1]), math.Abs(ptm[3])) * dpiY,
		0, 0,
	}
	kx, ky = applyAffine(m1, width, height)
	surfaceWidth := int(math.Ceil(math.Abs(kx)))
	surfaceHeight := int(math.Ceil(math.Abs(ky)))
	if surfaceWidth <= 0 || surfaceHeight <= 0 {
		_ = c.s.RestoreState()
		return false
	}

	sx := float64(resultWidth) / float64(surfaceWidth*(x1-x0))
	sy := float64(resultHeight) / float64(surfaceHeight*(y1-y0))
	m1[0] *= sx
	m1[3] *= sy
	kx, ky = applyAffine(m1, width, height)

	var repeatX, repeatY int
	if math.Abs(kx) < 1 && math.Abs(ky) < 1 {
		kx = math.Min(kx, ky)
		if kx == 0 {
			_ = c.s.RestoreState()
			return false
		}
		ky = 2.0 / kx
		m1[0] *= ky
		m1[3] *= ky
		kx, ky = applyAffine(m1, width, height)
		surfaceWidth = int(math.Ceil(math.Abs(kx)))
		surfaceHeight = int(math.Ceil(math.Abs(ky)))
		repeatX = x1 - x0
		repeatY = y1 - y0
		for uint64(repeatX)*uint64(repeatY) > 0x800000 {
			if repeatX > 1 {
				repeatX /= 2
			}
			if repeatY > 1 {
				repeatY /= 2
			}
		}
	} else {
		if uint64(surfaceWidth)*uint64(surfaceHeight) > 0x800000 {
			_ = c.s.RestoreState()
			return false
		}
		for math.Abs(kx) > 16384 || math.Abs(ky) > 16384 {
			m1[0] /= 2
			m1[3] /= 2
			kx, ky = applyAffine(m1, width, height)
		}
		surfaceWidth = int(math.Ceil(math.Abs(kx)))
		surfaceHeight = int(math.Ceil(math.Abs(ky)))
		if surfaceWidth <= 0 || surfaceHeight <= 0 {
			_ = c.s.RestoreState()
			return false
		}
		repeatX = resultWidth / surfaceWidth
		repeatY = resultHeight / surfaceHeight
		if surfaceWidth*repeatX < resultWidth {
			repeatX++
		}
		if surfaceHeight*repeatY < resultHeight {
			repeatY++
		}
		if x1-x0 > repeatX {
			repeatX = x1 - x0
		}
		if y1-y0 > repeatY {
			repeatY = y1 - y0
		}
	}

	ctm2 := composeMatrix(ctmBase, [6]float64{width * float64(repeatX), 0, 0, height * float64(repeatY), bbox[0], bbox[1]})
	matc[0] = ctm2[0]
	matc[1] = ctm2[1]
	matc[2] = ctm2[2]
	matc[3] = ctm2[3]

	if surfaceWidth <= 0 || surfaceHeight <= 0 || repeatX*repeatY <= 4 || uint64(surfaceWidth)*uint64(surfaceHeight) > 0x800000 {
		_ = c.s.RestoreState()
		return false
	}

	kx, ky = applyAffine(m1, bbox[0], bbox[1])
	m1[4] = -kx
	m1[5] = -ky

	if !isFiniteMatrix6(matc) || (matc[0] == 0 && matc[1] == 0) {
		_ = c.s.RestoreState()
		return false
	}
	if math.Abs(matc[1]) > math.Abs(matc[0]) {
		kx = -matc[1]
		ky = matc[2] - (matc[0]*matc[3])/matc[1]
	} else {
		kx = matc[0]
		ky = matc[3] - (matc[1]*matc[2])/matc[0]
	}
	resultWidth = surfaceWidth * repeatX
	resultHeight = surfaceHeight * repeatY
	if resultWidth <= 0 || resultHeight <= 0 || uint64(resultWidth)*uint64(resultHeight) > 0x4000000 {
		_ = c.s.RestoreState()
		return false
	}
	kx = float64(resultWidth) / (math.Abs(kx) + 1)
	ky = float64(resultHeight) / (math.Abs(ky) + 1)
	ctm3 := composeMatrix(ctm2, [6]float64{kx, 0, 0, ky, 0, 0})
	matc[0] = ctm3[0]
	matc[1] = ctm3[1]
	matc[2] = ctm3[2]
	matc[3] = ctm3[3]
	if !isFiniteMatrix6(matc) {
		_ = c.s.RestoreState()
		return false
	}

	doFastBlit := matc[0] > 0 && matc[1] == 0 && matc[2] == 0 && matc[3] > 0
	mode := c.s.bitmap.Mode()
	paintType := pattern.GetPaintType()
	tileMode := mode
	if paintType != 1 && !doFastBlit {
		tileMode = ModeMono8
	}

	tBitmap := NewBitmap(surfaceWidth, surfaceHeight, tileMode, true)
	if tBitmap == nil || tBitmap.data == nil {
		_ = c.s.RestoreState()
		return false
	}
	subSplash, err := New(tBitmap, true)
	if err != nil {
		_ = c.s.RestoreState()
		return false
	}
	subSplash.forceScaleThenFlip = true
	if paintType == 2 {
		var clearColor Color
		if mode == ModeCMYK8 || mode == ModeDeviceN8 {
			clearColor = Color{}
		} else {
			clearColor = Color{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
		}
		tBitmap.ClearWithAlpha(clearColor, 0)
	} else {
		tBitmap.ClearWithAlpha(paperColor(tileMode), 0)
	}

	subCanvas := &splashCanvas{
		s:              subSplash,
		path:           xpath.NewPath(),
		width:          surfaceWidth,
		height:         surfaceHeight,
		yDownBase:      true,
		glyphTransform: [4]float64{1, 0, 0, 1},
	}

	eval := newTilingPatternEvaluator(pattern)
	eval.SetCanvas(subCanvas)
	setTilingPatternEvaluatorResources(eval, pattern, pattern.GetResources())
	if doFastBlit && paintType == 2 {
		parentFill := splashColorToNRGBA(c.pendingFillTilingTint, mode)
		eval.SetFillColor(parentFill)
		eval.SetStrokeColor(parentFill)
	} else if paintType == 2 {
		eval.SetFillColor(color.Black)
		eval.SetStrokeColor(color.Black)
	}
	eval.SetFillPattern(nil)
	eval.SetStrokePattern(nil)
	eval.SetInitialTransform(m1)
	subCanvas.tilingReplayDepth++
	eval.ExecuteOperators(ops)
	subCanvas.tilingReplayDepth--

	var retOK bool
	if doFastBlit {
		baseX := Floor(matc[4])
		baseY := Floor(matc[5])
		for y := 0; y < repeatY; y++ {
			for x := 0; x < repeatX; x++ {
				dx := baseX + x*surfaceWidth
				dy := baseY + y*surfaceHeight
				clipRes := c.s.testRect(dx, dy, dx+surfaceWidth-1, dy+surfaceHeight-1)
				if clipRes == xpath.ClipAllOutside {
					continue
				}
				_ = c.s.blitImage(tBitmap, dx, dy, clipRes)
			}
		}
		retOK = true
	} else {
		tilingSrc := newPopplerTilingBitmapSrc(tBitmap, paintType, c.pendingFillTilingTint, mode, repeatX)
		err := c.s.drawImageImplWithPostTransformOptions(
			tilingSrc,
			resultWidth,
			resultHeight,
			matc,
			false,
			true,
			nil,
			imageDrawOptions{
				forceScaleThenFlip: true,
				tilingPattern:      true,
			},
		)
		retOK = err == nil
	}

	_ = c.s.RestoreState()
	return retOK
}

// newPopplerTilingBitmapSrc mirrors Poppler's SplashOutputDev::tilingBitmapSrc
// (SplashOutputDev.cc:3140-3220), streaming repeatX horizontal copies of row y%tileH
// with PaintType=2 tinting and Poppler's tile-edge alpha handling.
func newPopplerTilingBitmapSrc(tBitmap *Bitmap, paintType int, tint Color, colorMode ColorMode, repeatX int) ImageSource {
	tileW := tBitmap.Width()
	tileH := tBitmap.Height()
	nComps := nCompsForMode(colorMode)
	rowSize := tBitmap.RowSize()
	return func(row int, colorLine, alphaLine []byte) error {
		if tileW <= 0 || tileH <= 0 {
			return nil
		}
		ty := row % tileH
		if ty < 0 {
			ty += tileH
		}
		if paintType == 1 {
			cMode := tBitmap.Mode()
			if cMode == ModeBGR8 || cMode == ModeXBGR8 {
				dst := 0
				for m := 0; m < repeatX; m++ {
					for x := 0; x < tileW; x++ {
						var col Color
						readBitmapPixel(tBitmap, x, ty, &col)
						for i := 0; i < nComps && dst+i < len(colorLine); i++ {
							colorLine[dst+i] = col[i]
						}
						dst += nComps
					}
				}
			} else {
				srcRow := tBitmap.data[ty*rowSize : ty*rowSize+rowSize]
				dst := 0
				for m := 0; m < repeatX; m++ {
					copy(colorLine[dst:dst+rowSize], srcRow)
					dst += rowSize
				}
			}
			if alphaLine != nil && tBitmap.alpha != nil {
				n := tileW - 1
				srcAlpha := tBitmap.alpha[ty*tileW : (ty+1)*tileW]
				dst := 0
				for m := 0; m < repeatX; m++ {
					copy(alphaLine[dst:dst+n], srcAlpha[:n])
					dst += n
					if n == 0 {
						alphaLine[dst] = srcAlpha[0]
					} else {
						alphaLine[dst] = srcAlpha[n-1]
					}
					dst++
				}
			}
			return nil
		}

		// PaintType == 2: colorize Mono8 tile with parent fill tint.
		dst := 0
		srcRow := tBitmap.data[ty*rowSize:]
		for m := 0; m < repeatX; m++ {
			for x := 0; x < tileW; x++ {
				gray := int(srcRow[x])
				var out Color
				for i := 0; i < nComps; i++ {
					if colorMode == ModeCMYK8 || colorMode == ModeDeviceN8 {
						out[i] = byte(Div255(int(tint[i]) * (255 - gray)))
					} else {
						out[i] = byte(255 - Div255((255-int(tint[i]))*(255-gray)))
					}
				}
				switch colorMode {
				case ModeBGR8:
					colorLine[dst] = out[2]
					colorLine[dst+1] = out[1]
					colorLine[dst+2] = out[0]
				case ModeXBGR8:
					colorLine[dst] = out[2]
					colorLine[dst+1] = out[1]
					colorLine[dst+2] = out[0]
					colorLine[dst+3] = 255
				default:
					for i := 0; i < nComps; i++ {
						colorLine[dst+i] = out[i]
					}
				}
				dst += nComps
			}
		}
		if alphaLine != nil && tBitmap.alpha != nil {
			ay := ty
			if ay == tileH-1 && ay > 50 {
				ay--
			}
			srcAlpha := tBitmap.alpha[ay*tileW : (ay+1)*tileW]
			dst := 0
			for m := 0; m < repeatX; m++ {
				copy(alphaLine[dst:dst+tileW], srcAlpha)
				dst += tileW
			}
		}
		return nil
	}
}

func (c *splashCanvas) fillPendingTilingPatternByTileReplay(evenOdd bool) bool {
	if c == nil || c.s == nil || c.s.bitmap == nil || c.path == nil || c.path.Length() == 0 {
		return false
	}
	pattern := c.pendingFillTilingPattern
	if pattern == nil || len(pattern.GetContent()) == 0 {
		return false
	}

	ops, err := newTilingPatternEvaluator(pattern).ParseContentOperators(pattern.GetContent())
	if err != nil || len(ops) == 0 {
		return false
	}

	patternBBox := pattern.GetBBox()
	matrix := pattern.Matrix()
	scaleX := math.Hypot(matrix[0], matrix[1])
	scaleY := math.Hypot(matrix[2], matrix[3])
	if scaleX <= 0 {
		scaleX = 1
	}
	if scaleY <= 0 {
		scaleY = 1
	}

	rawXStep, rawYStep, rawCellW, rawCellH, ok := splashTilingPatternSpans(patternBBox, pattern.GetXStep(), pattern.GetYStep())
	if !ok {
		return false
	}
	stepMismatch := splashTilingPatternStepMismatch(rawCellW, rawCellH, rawXStep, rawYStep)
	cellW := int(math.Ceil(rawCellW * scaleX))
	cellH := int(math.Ceil(rawCellH * scaleY))
	replayEligible := shouldReplaySplashTilingPatternPerTile(cellW, cellH, stepMismatch)
	// Poppler's Gfx::doTilingPatternFill fallback replays even a large pattern
	// cell when the clip intersects only a few repeats. Keep that path bounded
	// so large grids still use the faster Splash tiling sampler.
	smallRepeatReplay := os.Getenv("PDF_SPLASH_TILING_DISABLE_SMALL_REPEAT_REPLAY") == ""

	xStepPx := rawXStep * scaleX
	yStepPx := rawYStep * scaleY
	if xStepPx <= 0 || yStepPx <= 0 {
		return false
	}

	fillXMin, fillYMin, fillXMax, fillYMax := xpathPathBounds(c.path)
	// Intersect the fill path bbox with the active clip bbox in device y-down
	// coordinates before computing tile repeat counts, mirroring Poppler's
	// Gfx::doTilingPatternFill (Gfx.cc:2113) clip intersection.
	if cxMin, cyMin, cxMax, cyMax, ok := c.s.ensureClip().VectorEffectiveBounds(); ok {
		if cxMin > fillXMin {
			fillXMin = cxMin
		}
		if cyMin > fillYMin {
			fillYMin = cyMin
		}
		if cxMax < fillXMax {
			fillXMax = cxMax
		}
		if cyMax < fillYMax {
			fillYMax = cyMax
		}
		if fillXMin > fillXMax || fillYMin > fillYMax {
			return true
		}
	}
	yOrigin := c.canvasYOrigin()
	fillYDevMin := yOrigin - fillYMax
	fillYDevMax := yOrigin - fillYMin
	if c.yDownBase {
		// Path bounds are already device y-down; no unflip.
		fillYDevMin = fillYMin
		fillYDevMax = fillYMax
	}

	bboxX0Px := patternBBox[0] * scaleX
	bboxX2Px := patternBBox[2] * scaleX
	bboxY1Px := patternBBox[1] * scaleY
	bboxY3Px := patternBBox[3] * scaleY
	originX := matrix[4]
	originYDev := matrix[5]

	startI := int(math.Floor((fillXMin-bboxX2Px-originX)/xStepPx)) - 1
	endI := int(math.Ceil((fillXMax-bboxX0Px-originX)/xStepPx)) + 1
	startJ := int(math.Floor((fillYDevMin-bboxY3Px-originYDev)/yStepPx)) - 1
	endJ := int(math.Ceil((fillYDevMax-bboxY1Px-originYDev)/yStepPx)) + 1
	fullAffineReplay := os.Getenv("PDF_SPLASH_TILING_DISABLE_FULL_AFFINE_REPLAY") == ""
	fullAffineRange := fullAffineReplay && os.Getenv("PDF_SPLASH_TILING_DISABLE_FULL_AFFINE_RANGE") == ""
	if os.Getenv("PDF_SPLASH_TILING_FULL_AFFINE_RANGE") != "" {
		fullAffineRange = true
	}
	if fullAffineRange {
		invMatrix, ok := invertAffine(matrix)
		if !ok {
			return false
		}
		patXMin, patYMin, patXMax, patYMax := transformedBBoxBounds([4]float64{fillXMin, fillYDevMin, fillXMax, fillYDevMax}, invMatrix)
		startI, endI = splashTilingPatternTileRange(patXMin, patXMax, patternBBox[0], patternBBox[2], rawXStep)
		startJ, endJ = splashTilingPatternTileRange(patYMin, patYMax, patternBBox[1], patternBBox[3], rawYStep)
	} else if os.Getenv("PDF_SPLASH_TILING_POPPLER_RANGE") != "" || smallRepeatReplay {
		if patternBBox[0] < patternBBox[2] {
			startI = int(math.Ceil((fillXMin - bboxX2Px - originX) / xStepPx))
			endI = int(math.Floor((fillXMax - bboxX0Px - originX) / xStepPx))
		} else {
			startI = int(math.Ceil((fillXMin - bboxX0Px - originX) / xStepPx))
			endI = int(math.Floor((fillXMax - bboxX2Px - originX) / xStepPx))
		}
		if patternBBox[1] < patternBBox[3] {
			startJ = int(math.Ceil((fillYDevMin - bboxY3Px - originYDev) / yStepPx))
			endJ = int(math.Floor((fillYDevMax - bboxY1Px - originYDev) / yStepPx))
		} else {
			startJ = int(math.Ceil((fillYDevMin - bboxY1Px - originYDev) / yStepPx))
			endJ = int(math.Floor((fillYDevMax - bboxY3Px - originYDev) / yStepPx))
		}
	}
	numX := endI - startI + 1
	numY := endJ - startJ + 1
	const maxReplayTiles = 16384
	if numX <= 0 || numY <= 0 || numX > maxReplayTiles || numY > maxReplayTiles || numX*numY > maxReplayTiles*4 {
		return false
	}
	if !replayEligible && !(smallRepeatReplay && numX*numY <= 4) {
		return false
	}

	if err := c.drawTilingPatternByTileReplay(pattern, ops, pattern.GetResources(), patternBBox, matrix, rawXStep, rawYStep, scaleX, scaleY, startI, endI, startJ, endJ, originX, originYDev, xStepPx, yStepPx, fullAffineReplay, evenOdd); err != nil {
		return false
	}
	return true
}

func (c *splashCanvas) drawTilingPatternByTileReplay(
	pattern *entity.TilingPattern,
	ops []renderer.Operator,
	resources *entity.Dict,
	patternBBox [4]float64,
	matrix [6]float64,
	rawXStep float64,
	rawYStep float64,
	scaleX float64,
	scaleY float64,
	startI int,
	endI int,
	startJ int,
	endJ int,
	originX float64,
	originYDev float64,
	xStepPx float64,
	yStepPx float64,
	fullAffineReplay bool,
	evenOdd bool,
) error {
	// Poppler's SplashOutputDev::tilingPatternFill fast path rejects any
	// XStep/YStep != BBox extent. Gfx::doTilingPatternFill then clips to the
	// parent fill path and replays the original pattern stream per tile.
	origPath := c.path
	c.s.SaveState()
	if os.Getenv("PDF_SPLASH_TILING_PARENT_VECTOR_BBOX") != "" {
		c.intersectCurrentPathVectorClipBounds()
	}
	if err := c.s.ClipToPath(origPath, evenOdd); err != nil {
		_ = c.s.RestoreState()
		return err
	}
	parentStrokeAlpha := c.s.state.strokeAlpha
	parentFillAlpha := c.s.state.fillAlpha
	c.s.SetPatternAlpha(parentStrokeAlpha, parentFillAlpha)
	defer func() {
		c.s.ClearPatternAlpha()
		_ = c.s.RestoreState()
	}()

	mode := c.s.bitmap.Mode()
	parentFill := splashColorToNRGBA(c.pendingFillTilingTint, mode)
	yOrigin := c.canvasYOrigin()
	if c.yDownBase {
		// Sentinel for transformedBBoxPath: skip the y-up unflip.
		yOrigin = math.NaN()
	}
	mainBounds := image.Rect(0, 0, c.width, c.height)
	bboxMinX := math.Min(patternBBox[0], patternBBox[2]) * scaleX
	bboxMaxX := math.Max(patternBBox[0], patternBBox[2]) * scaleX
	bboxMinYDev := math.Min(patternBBox[1], patternBBox[3]) * scaleY
	bboxMaxYDev := math.Max(patternBBox[1], patternBBox[3]) * scaleY
	exactBBoxClip := os.Getenv("PDF_SPLASH_TILING_EXACT_BBOX_CLIP") != ""
	pathBBoxClip := os.Getenv("PDF_SPLASH_TILING_BBOX_PATH_CLIP") != "" || os.Getenv("PDF_SPLASH_TILING_SMALL_REPEAT_REPLAY") != "" || os.Getenv("PDF_SPLASH_TILING_DISABLE_SMALL_REPEAT_REPLAY") == ""

	c.path = xpath.NewPath()
	for j := startJ; j <= endJ; j++ {
		for i := startI; i <= endI; i++ {
			tileX := originX + float64(i)*xStepPx
			tileYDev := originYDev + float64(j)*yStepPx
			tileTransform := [6]float64{scaleX, 0, 0, scaleY, tileX, tileYDev}
			var tileBBoxPath *xpath.Path
			tileClipX0 := tileX + bboxMinX
			tileClipX1 := tileX + bboxMaxX
			tileClipY0 := yOrigin - (tileYDev + bboxMaxYDev)
			tileClipY1 := yOrigin - (tileYDev + bboxMinYDev)
			if c.yDownBase {
				tileClipY0 = tileYDev + bboxMinYDev
				tileClipY1 = tileYDev + bboxMaxYDev
			}
			if fullAffineReplay {
				tileTransform = matrix
				tileTransform[4] = float64(i)*rawXStep*matrix[0] + float64(j)*rawYStep*matrix[2] + matrix[4]
				tileTransform[5] = float64(i)*rawXStep*matrix[1] + float64(j)*rawYStep*matrix[3] + matrix[5]
				var xMin, yMin, xMax, yMax float64
				tileBBoxPath, xMin, yMin, xMax, yMax = transformedBBoxPath(patternBBox, tileTransform, yOrigin)
				tileClipX0 = xMin
				tileClipX1 = xMax
				tileClipY0 = yMin
				tileClipY1 = yMax
			}
			tileMinX := int(math.Floor(tileClipX0))
			tileMaxX := int(math.Ceil(tileClipX1))
			tileMinY := int(math.Floor(tileClipY0))
			tileMaxY := int(math.Ceil(tileClipY1))
			tileBounds := image.Rect(tileMinX, tileMinY, tileMaxX, tileMaxY).Intersect(mainBounds)
			if tileBounds.Empty() {
				continue
			}

			c.s.SaveState()
			if fullAffineReplay && tileBBoxPath != nil {
				_ = c.s.ClipToPath(tileBBoxPath, false)
			} else if pathBBoxClip {
				// Poppler's Gfx::drawForm clips by constructing the transformed
				// BBox path, not by installing a rectangular clip directly.
				tileClip := xpath.NewPath()
				_ = tileClip.MoveTo(tileClipX0, tileClipY0)
				_ = tileClip.LineTo(tileClipX1, tileClipY0)
				_ = tileClip.LineTo(tileClipX1, tileClipY1)
				_ = tileClip.LineTo(tileClipX0, tileClipY1)
				_ = tileClip.Close(false)
				_ = c.s.ClipToPath(tileClip, false)
			} else if exactBBoxClip {
				// Poppler drawForm clips to the transformed BBox path before replaying
				// the pattern stream; keep sub-pixel clip coordinates for diagnostics.
				_ = c.s.ClipToRect(
					math.Max(tileClipX0, 0),
					math.Max(tileClipY0, 0),
					math.Min(tileClipX1, float64(c.width)),
					math.Min(tileClipY1, float64(c.height)),
				)
			} else {
				_ = c.s.ClipToRect(float64(tileBounds.Min.X), float64(tileBounds.Min.Y), float64(tileBounds.Max.X), float64(tileBounds.Max.Y))
			}
			tileEval := newTilingPatternEvaluator(pattern)
			tileEval.SetCanvas(c)
			setTilingPatternEvaluatorResources(tileEval, pattern, resources)
			if pattern.IsUncolored() {
				tileEval.SetFillColor(parentFill)
				tileEval.SetStrokeColor(parentFill)
			}
			tileEval.SetFillPattern(nil)
			tileEval.SetStrokePattern(nil)
			// Poppler's Gfx::doTilingPatternFill initializes fill-pattern
			// fallback replay with lineWidth=0 before drawForm().
			_ = tileEval.SetLineWidth(renderer.Operator{Operands: []entity.Object{entity.NewInteger(0)}})
			tileEval.SetInitialTransform(tileTransform)
			c.tilingReplayDepth++
			tileEval.ExecuteOperators(ops)
			c.tilingReplayDepth--
			_ = c.s.RestoreState()
			c.path = xpath.NewPath()
		}
	}
	return nil
}

func transformedBBoxBounds(bbox [4]float64, matrix [6]float64) (float64, float64, float64, float64) {
	x0, y0 := applyAffine(matrix, bbox[0], bbox[1])
	xMin, xMax := x0, x0
	yMin, yMax := y0, y0
	for _, pt := range [][2]float64{
		{bbox[0], bbox[3]},
		{bbox[2], bbox[1]},
		{bbox[2], bbox[3]},
	} {
		x, y := applyAffine(matrix, pt[0], pt[1])
		if x < xMin {
			xMin = x
		}
		if x > xMax {
			xMax = x
		}
		if y < yMin {
			yMin = y
		}
		if y > yMax {
			yMax = y
		}
	}
	return xMin, yMin, xMax, yMax
}

func transformedBBoxPath(bbox [4]float64, matrix [6]float64, yOrigin float64) (*xpath.Path, float64, float64, float64, float64) {
	points := [4][2]float64{
		{bbox[0], bbox[1]},
		{bbox[2], bbox[1]},
		{bbox[2], bbox[3]},
		{bbox[0], bbox[3]},
	}
	path := xpath.NewPath()
	var xMin, yMin, xMax, yMax float64
	for i, pt := range points {
		x, yDev := applyAffine(matrix, pt[0], pt[1])
		y := yOrigin - yDev
		if math.IsNaN(yOrigin) {
			// y-down base: matrix output is already device y-down.
			y = yDev
		}
		if i == 0 {
			xMin, xMax = x, x
			yMin, yMax = y, y
			_ = path.MoveTo(x, y)
			continue
		}
		if x < xMin {
			xMin = x
		}
		if x > xMax {
			xMax = x
		}
		if y < yMin {
			yMin = y
		}
		if y > yMax {
			yMax = y
		}
		_ = path.LineTo(x, y)
	}
	_ = path.Close(false)
	return path, xMin, yMin, xMax, yMax
}

func splashTilingPatternTileRange(minValue, maxValue, bbox0, bbox1, step float64) (int, int) {
	if bbox0 < bbox1 {
		return int(math.Ceil((minValue - bbox1) / step)), int(math.Floor((maxValue - bbox0) / step))
	}
	return int(math.Ceil((minValue - bbox0) / step)), int(math.Floor((maxValue - bbox1) / step))
}

func splashColorToNRGBA(col Color, mode ColorMode) color.NRGBA {
	switch mode {
	case ModeBGR8:
		return color.NRGBA{R: col[2], G: col[1], B: col[0], A: 0xff}
	default:
		return color.NRGBA{R: col[0], G: col[1], B: col[2], A: 0xff}
	}
}

func shouldReplaySplashTilingPatternPerTile(cellWidth, cellHeight int, stepMismatch bool) bool {
	if os.Getenv("PDF_SPLASH_TILING_REPLAY_STEP_MISMATCH_ONLY") != "" {
		return stepMismatch
	}
	if cellWidth <= 6 || cellHeight <= 6 {
		return true
	}
	return stepMismatch
}

func splashTilingPatternStepMismatch(cellWidth, cellHeight, xStep, yStep float64) bool {
	const eps = 1e-6
	return math.Abs(cellWidth-xStep) > eps || math.Abs(cellHeight-yStep) > eps
}

func splashTilingPatternSpans(bbox [4]float64, xStep, yStep float64) (float64, float64, float64, float64, bool) {
	rawXStep := math.Abs(xStep)
	rawYStep := math.Abs(yStep)
	rawCellW := math.Abs(bbox[2] - bbox[0])
	rawCellH := math.Abs(bbox[3] - bbox[1])
	var ok bool
	rawXStep, ok = splashPatternSpan(rawXStep, rawCellW)
	if !ok {
		return 0, 0, 0, 0, false
	}
	rawYStep, ok = splashPatternSpan(rawYStep, rawCellH)
	if !ok {
		return 0, 0, 0, 0, false
	}
	rawCellW, ok = splashPatternSpan(rawCellW, rawXStep)
	if !ok {
		return 0, 0, 0, 0, false
	}
	rawCellH, ok = splashPatternSpan(rawCellH, rawYStep)
	if !ok {
		return 0, 0, 0, 0, false
	}
	return rawXStep, rawYStep, rawCellW, rawCellH, true
}

func splashPatternSpan(primary, fallback float64) (float64, bool) {
	if !math.IsNaN(primary) && !math.IsInf(primary, 0) && primary > 0 {
		return primary, true
	}
	if !math.IsNaN(fallback) && !math.IsInf(fallback, 0) && fallback > 0 {
		return fallback, true
	}
	return 0, false
}

func (c *splashCanvas) buildSplashTilingPattern(pattern *entity.TilingPattern, tint Color) *TilingPattern {
	if pattern == nil || c == nil || c.s == nil || c.s.bitmap == nil {
		return nil
	}
	mode := c.s.bitmap.Mode()
	pBBox := pattern.GetBBox()

	// Pull the device-space scale out of the (already CTM × patternMatrix)
	// effective matrix the evaluator stores on the pattern (evaluator.go:3858).
	matrix := pattern.Matrix()
	scaleX := math.Hypot(matrix[0], matrix[1])
	scaleY := math.Hypot(matrix[2], matrix[3])
	if scaleX <= 0 {
		scaleX = 1
	}
	if scaleY <= 0 {
		scaleY = 1
	}

	rawCellW := math.Abs(pBBox[2] - pBBox[0])
	rawCellH := math.Abs(pBBox[3] - pBBox[1])
	cellWPx := rawCellW * scaleX
	cellHPx := rawCellH * scaleY
	cellW := int(math.Ceil(cellWPx))
	cellH := int(math.Ceil(cellHPx))
	if cellW <= 0 {
		cellW = 4
	}
	if cellH <= 0 {
		cellH = 4
	}
	// Clamp to a sensible upper bound so a degenerate /BBox doesn't allocate
	// gigabytes (mirrors image_canvas.maxPatternCellSize spirit).
	const cellCap = 1024
	if cellW > cellCap {
		cellW = cellCap
	}
	if cellH > cellCap {
		cellH = cellCap
	}

	// Render the cell content stream into a sub-Splash canvas. The cell origin
	// in pattern space is at pBBox[xMin, yMin]; we translate so that pattern
	// space (pBBox[0], pBBox[1]) lands at sub-bitmap pixel (0, 0).
	content := pattern.GetContent()
	var cellBitmap *Bitmap
	if len(content) > 0 {
		cellTX := -pBBox[0] * scaleX
		cellTY := -pBBox[1] * scaleY
		rendered, err := renderTilingCell(pattern, cellW, cellH, cellHPx, scaleX, scaleY, cellTX, cellTY)
		if err == nil && rendered != nil {
			cellBitmap = rendered
		}
	}
	if cellBitmap == nil {
		cellBitmap = synthFallbackTilingCell(cellW, cellH, mode)
	}

	xStep := pattern.GetXStep()
	if xStep == 0 {
		xStep = rawCellW
	}
	if xStep == 0 {
		xStep = float64(cellW)
	}
	yStep := pattern.GetYStep()
	if yStep == 0 {
		yStep = rawCellH
	}
	if yStep == 0 {
		yStep = float64(cellH)
	}
	return NewTilingPatternWithMode(cellBitmap, pBBox, xStep, yStep, pattern.Matrix(), pattern.GetPaintType(), tint, mode)
}

func (c *splashCanvas) DrawTilingPattern(pattern *entity.TilingPattern, bbox [4]float64) error {
	if pattern == nil || c.s == nil || c.s.bitmap == nil {
		return nil
	}
	splashPattern := c.buildSplashTilingPattern(pattern, c.currentFillPatternColor(c.s.bitmap.Mode()))
	if splashPattern == nil {
		return nil
	}

	path := c.deviceBBoxPath(bbox)
	return c.s.FillWithTilingPattern(splashPattern, path, false)
}

// renderTilingCell rasterizes a tiling pattern's content stream into a fresh
// splash bitmap by recursing through renderer.Evaluator with a sub-splashCanvas
// as the target (SplashOutputDev.cc:doTiling sub-render path).
func renderTilingCell(pattern *entity.TilingPattern, cellW, cellH int, cellHPx, scaleX, scaleY, cellTX, cellTY float64) (*Bitmap, error) {
	if pattern == nil || cellW <= 0 || cellH <= 0 {
		return nil, fmt.Errorf("invalid cell dimensions")
	}
	sub, ok := NewBackend(cellW, cellH).(*splashCanvas)
	if !ok || sub == nil {
		return nil, fmt.Errorf("sub-canvas allocation failed")
	}
	// Per Poppler SplashOutputDev::tilingPatternFill (SplashOutputDev.cc:4389-4395),
	// initialize the pattern tile color buffer to paper white (0xFF for RGB/Mono8,
	// 0x00 for CMYK/DeviceN) with alpha=0 (transparent). Unpainted regions still
	// have alpha=0 so TilingPattern.GetColor treats them as pattern holes, while
	// semi-transparent / soft-masked objects drawn into the cell blend against
	// paper white instead of black (0,0,0).
	if sub.s != nil && sub.s.bitmap != nil {
		bm := sub.s.bitmap
		clearByte := byte(0xFF)
		if bm.mode == ModeCMYK8 || bm.mode == ModeDeviceN8 {
			clearByte = 0x00
		}
		for i := range bm.data {
			bm.data[i] = clearByte
		}
		if bm.alpha != nil {
			for i := range bm.alpha {
				bm.alpha[i] = 0
			}
		}
	}
	if cellHPx > 0 {
		sub.SetPageYOriginPx(cellHPx)
	} else {
		sub.SetPageYOriginPx(float64(cellH))
	}

	eval := newTilingPatternEvaluator(pattern)
	eval.SetCanvas(sub)
	setTilingPatternEvaluatorResources(eval, pattern, pattern.GetResources())
	if pattern.IsUncolored() {
		// PaintType=2 uncolored cells receive their tint from the parent's
		// fill color via TilingPattern.GetColor (Splash.cc tinting path);
		// seed black so explicit color ops in the cell have a baseline.
		eval.SetFillColor(color.Black)
		eval.SetStrokeColor(color.Black)
	}
	eval.SetFillPattern(nil)
	eval.SetStrokePattern(nil)
	eval.SetInitialTransform([6]float64{scaleX, 0, 0, scaleY, cellTX, cellTY})

	ops, err := eval.ParseContentOperators(pattern.GetContent())
	if err != nil {
		return nil, fmt.Errorf("parse tiling content: %w", err)
	}
	if len(ops) == 0 {
		return nil, fmt.Errorf("empty tiling content")
	}
	sub.tilingReplayDepth++
	eval.ExecuteOperators(ops)
	sub.tilingReplayDepth--

	if sub.s == nil || sub.s.bitmap == nil {
		return nil, fmt.Errorf("sub-canvas bitmap missing")
	}
	return sub.s.bitmap, nil
}

func setTilingPatternEvaluatorResources(eval *renderer.Evaluator, pattern *entity.TilingPattern, resources *entity.Dict) {
	if eval == nil {
		return
	}
	if pattern != nil {
		if stack := pattern.GetResourceStack(); len(stack) > 0 {
			eval.SetResourceStack(stack)
			return
		}
	}
	if resources != nil {
		eval.SetResources(resources)
	}
}

// synthFallbackTilingCell produces the Phase-3 diagonal-stripe placeholder cell
// used when no content stream is available — keeps the bbox visibly filled.
func synthFallbackTilingCell(cellW, cellH int, mode ColorMode) *Bitmap {
	if cellW <= 0 {
		cellW = 4
	}
	if cellH <= 0 {
		cellH = 4
	}
	bm := NewBitmap(cellW, cellH, mode, true)
	bm.Clear(paperColor(mode))
	black := convertColor(color.Black, mode)
	bpp := bytesPerPixel(mode)
	for yy := 0; yy < cellH; yy++ {
		for xx := 0; xx < cellW; xx++ {
			if (xx+yy)%2 == 0 {
				continue
			}
			off := yy*bm.rowSize + xx*bpp
			if off+bpp > len(bm.data) {
				continue
			}
			for k := 0; k < bpp; k++ {
				bm.data[off+k] = black[k]
			}
			if bm.alpha != nil {
				bm.alpha[yy*cellW+xx] = 0xFF
			}
		}
	}
	return bm
}

// tilingPatternXRef is a no-op entity.XRef for tiling pattern content streams —
// pattern resources already carry their parser XRef for auto-dereferencing.
type tilingPatternXRef struct{}

// Fetch returns an error because unresolved pattern-cell refs are unsupported.
func (tilingPatternXRef) Fetch(entity.Ref) (entity.Object, error) {
	return nil, fmt.Errorf("tiling pattern cell: indirect refs unsupported")
}

func newTilingPatternEvaluator(pattern *entity.TilingPattern) *renderer.Evaluator {
	if pattern != nil && pattern.XRef() != nil {
		return renderer.NewEvaluator(pattern.XRef())
	}
	return renderer.NewEvaluator(tilingPatternXRef{})
}
