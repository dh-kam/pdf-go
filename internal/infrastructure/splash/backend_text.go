package splash

import (
	"fmt"
	"math"
	"os"
	"sync"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
	"github.com/dh-kam/pdf-go/internal/infrastructure/splash/xpath"
)

const maxPooledGlyphCacheEntries = 2048

var glyphCachePool sync.Pool

func acquireGlyphCache() map[glyphCacheKey]glyphCacheEntry {
	if v := glyphCachePool.Get(); v != nil {
		return v.(map[glyphCacheKey]glyphCacheEntry)
	}
	return make(map[glyphCacheKey]glyphCacheEntry, 128)
}

func releaseGlyphCache(m map[glyphCacheKey]glyphCacheEntry) {
	if m == nil || len(m) > maxPooledGlyphCacheEntries {
		return
	}
	clear(m)
	glyphCachePool.Put(m)
}

// glyphCacheKey identifies a rasterized glyph for memoisation. fontSize is
// quantized to 1/64pt so near-identical sizes still hit the cache (matches
// poppler's SplashOutputDev::doUpdateFont fontMatrix quantization). gtQ
// quantises the linear part of the glyph transform [a,b,c,d] at 16.16-like
// precision so cached entries whose FreeType transform differs remain distinct.
// phaseQ encodes the X sub-pixel phase (0..3 for poppler-FT phased renderer),
// or -1 for the path-based glyph (no phase dependency).
//
// font is the entity.Font interface value itself, not Name(): cm-super /
// LaTeX subset fonts (CMR8, CMTI8, CMSY10, …) commonly return Name()=="" so
// keying by name alone collapsed multiple distinct fonts onto a single cache
// slot, causing glyph bitmaps from one font to be served for an identically-
// numbered glyph in another (e.g. CMR's 'g' getting CMSY's '}' bitmap on
// GeoTopo p47 — manifesting as Topolo}ie / we}zusammen). Concrete font
// implementations are pointer types, so the interface value is comparable
// and uniquely identifies each font instance.
type glyphCacheKey struct {
	font    entity.Font
	glyph   uint32
	sizeQ   int64
	gtQ     [4]int64
	phaseXQ int8
	phaseYQ int8
}

type glyphCacheEntry struct {
	gb    GlyphBitmap
	valid bool
}

type textRunGlyphCache struct {
	valid       bool
	font        entity.Font
	fontSize    float64
	gt          [4]float64
	sizeQ       int64
	gtQ         [4]int64
	axisAligned bool
	scaleX      float64
	scaleY      float64
	dpi         int
	hasDPI      bool
	cacheH      float64
	mpr         splashMatrixPhasedRenderer
	hasMPR      bool
	tpr         splashTransformedPhasedRenderer
	hasTPR      bool
	pr          entity.BitmapGlyphRendererPhased
	hasPR       bool
	br          entity.BitmapGlyphRenderer
	hasBR       bool
}

const splashGlyphTransformCacheScale = 1 << 16

func (c *splashCanvas) paintType3GlyphCacheRectFringe(path *xpath.Path) {
	if c == nil || c.s == nil || c.s.bitmap == nil || !c.inType3GlyphCache() {
		return
	}
	// The fringe run is a direct-render compensation for the cache path. While
	// rendering to the temp glyph bitmap (Poppler's path) the coverage is
	// produced by the scan converter itself, so the compensation would double-
	// paint the cap fringe — skip it.
	if c.inType3TempBitmap() {
		return
	}
	xMin, yMin, xMax, yMax, ok := type3GlyphCacheAxisAlignedRectBounds(path)
	if !ok || xMax <= xMin || yMax <= yMin {
		return
	}
	c.paintType3GlyphCacheFringePixelRun(xMin, xMax-1, yMin-1, 32)
	c.paintType3GlyphCacheFringePixelRun(xMin, xMax-1, yMax, 32)
	c.paintType3GlyphCacheFringePixelBlock(xMax, xMax, yMin, yMax-1, 32)
	c.paintType3GlyphCacheFringePixel(xMax, yMin-1, 4)
	c.paintType3GlyphCacheFringePixel(xMax, yMax, 4)
}

func type3GlyphCacheAxisAlignedRectBounds(path *xpath.Path) (int, int, int, int, bool) {
	if path == nil {
		return 0, 0, 0, 0, false
	}
	n := path.Length()
	if n != 4 && n != 5 {
		return 0, 0, 0, 0, false
	}
	if n == 5 {
		first, _ := path.Point(0)
		last, _ := path.Point(4)
		if first.X != last.X || first.Y != last.Y {
			return 0, 0, 0, 0, false
		}
		n = 4
	}
	xMin, yMin := math.Inf(1), math.Inf(1)
	xMax, yMax := math.Inf(-1), math.Inf(-1)
	xs := map[float64]struct{}{}
	ys := map[float64]struct{}{}
	for i := 0; i < n; i++ {
		pt, _ := path.Point(i)
		if math.IsNaN(pt.X) || math.IsInf(pt.X, 0) || math.IsNaN(pt.Y) || math.IsInf(pt.Y, 0) {
			return 0, 0, 0, 0, false
		}
		xs[pt.X] = struct{}{}
		ys[pt.Y] = struct{}{}
		if pt.X < xMin {
			xMin = pt.X
		}
		if pt.X > xMax {
			xMax = pt.X
		}
		if pt.Y < yMin {
			yMin = pt.Y
		}
		if pt.Y > yMax {
			yMax = pt.Y
		}
	}
	if len(xs) != 2 || len(ys) != 2 {
		return 0, 0, 0, 0, false
	}
	const eps = 1e-9
	rxMin, ryMin := math.Round(xMin), math.Round(yMin)
	rxMax, ryMax := math.Round(xMax), math.Round(yMax)
	if math.Abs(xMin-rxMin) > eps || math.Abs(yMin-ryMin) > eps ||
		math.Abs(xMax-rxMax) > eps || math.Abs(yMax-ryMax) > eps {
		return 0, 0, 0, 0, false
	}
	return int(rxMin), int(ryMin), int(rxMax), int(ryMax), true
}

func (c *splashCanvas) paintType3GlyphCacheFringePixelRun(x0, x1, y int, shape byte) {
	for x := x0; x <= x1; x++ {
		c.paintType3GlyphCacheFringePixel(x, y, shape)
	}
}

func (c *splashCanvas) paintType3GlyphCacheFringePixelBlock(x0, x1, y0, y1 int, shape byte) {
	for y := y0; y <= y1; y++ {
		c.paintType3GlyphCacheFringePixelRun(x0, x1, y, shape)
	}
}

func (c *splashCanvas) paintType3GlyphCacheFringePixel(x, y int, shape byte) {
	if shape == 0 || c == nil || c.s == nil || c.s.bitmap == nil || c.s.state.fillPattern == nil {
		return
	}
	if x < 0 || y < 0 || x >= c.s.bitmap.width || y >= c.s.bitmap.height {
		return
	}
	if clip, _ := c.s.state.clip.(*xpath.Clip); clip != nil && !clip.Test(x, y) {
		return
	}
	var p pipe
	aInput := byte(Round(c.s.state.fillAlpha * 255))
	c.s.pipeInit(&p, x, y, c.s.state.fillPattern, nil, aInput, true, false)
	p.shape = shape
	p.run(&p)
}

// DrawText rasterizes text at (x, y) glyph-by-glyph through Splash::fillGlyph
// (PDF 1.7 §9.4 Tj/TJ; Splash.cc:2603 fillGlyph dispatch).
//
// Path A (D1 LOCKED 2026-04-27): glyph outlines come from entity.Font.RenderGlyph
// already scaled to fontSize, are converted to xpath.Path with Y flipped into
// splash bitmap space, then rasterized via splash.RasterizeGlyph and blitted
// via Splash.FillGlyph. A bitmap renderer (FreeType phased) fast path mirroring
// ImageCanvas would be a future Phase 4 follow-up.
func (c *splashCanvas) DrawText(text string, x, y float64, font entity.Font, fontSize float64) error {
	if font == nil || len(text) == 0 || c.s == nil || c.s.bitmap == nil {
		return nil
	}
	c.currentFont = font
	c.fontSize = fontSize
	c.BeginText(x, y)
	err := c.ShowText(text)
	c.EndText()
	return err
}

// DrawTextUserSpace mirrors Poppler's SplashOutputDev::drawChar path: glyph
// origins stay in PDF user space until Splash::fillChar applies the page CTM.
func (c *splashCanvas) DrawTextUserSpace(text string, x, y float64, ctm [6]float64, font entity.Font, fontSize float64) error {
	if font == nil || len(text) == 0 || c.s == nil || c.s.bitmap == nil {
		return nil
	}
	c.currentFont = font
	c.fontSize = fontSize
	c.textUserSpace = true
	c.textCTM = ctm
	c.BeginText(x, y)
	err := c.ShowText(text)
	c.EndText()
	c.textUserSpace = false
	c.textCTM = [6]float64{}
	return err
}

// DrawGlyphUserSpace renders a single character code at PDF user-space (x, y)
// using ctm, skipping string splitting, cursor updates, and unused GetGlyphWidth
// lookups when the evaluator drives per-glyph positioning.
func (c *splashCanvas) DrawGlyphUserSpace(charCode uint32, x, y float64, ctm [6]float64, font entity.Font, fontSize float64) error {
	if font == nil || c.s == nil || c.s.bitmap == nil {
		return nil
	}
	glyph, err := font.CharCodeToGlyph(charCode)
	if err != nil {
		return nil
	}
	userToSplash := c.deviceMatrixForCTM(ctm)
	glyphX, glyphY := splashTransformPoint(userToSplash, x, y)
	if c.debugGT {
		phaseXSlot := splashGlyphXPhaseSlotForTransform(glyphX, font, fontSize, c.glyphTransform)
		fracX := glyphX - math.Floor(glyphX)
		fracY := glyphY - math.Floor(glyphY)
		cacheH := splashGlyphCacheHeightForTransform(font, fontSize, c.glyphTransform)
		fmt.Fprintf(os.Stderr, "showGlyph font=%q code=%d glyph=%d renderMode=%d x=%.17g y=%.17g glyphXY=(%.17g,%.17g) frac=(%.17g,%.17g) phase=(%.2f,0.00) cacheH=%.4f userSpace=%t ctm=%v fillPattern=%T matrix=%v\n",
			font.Name(), charCode, glyph, c.textRenderMode, x, y, glyphX, glyphY, fracX, fracY, phaseXSlot, cacheH, true, ctm, c.s.state.fillPattern, c.s.state.matrix)
	}
	if c.textRenderMode == 0 {
		gb, ok := c.fetchGlyphPhasedValue(font, glyph, fontSize, glyphX, glyphY)
		if ok && gb.W > 0 && gb.H > 0 {
			_ = c.s.FillGlyph(glyphX, glyphY, &gb)
		}
		return nil
	}
	doFill := splashTextRenderModeFills(c.textRenderMode)
	doStroke := splashTextRenderModeStrokes(c.textRenderMode)
	doClip := splashTextRenderModeClips(c.textRenderMode)
	var clipPath *xpath.Path
	if doFill && doStroke {
		path := c.glyphRenderPath(font, glyph, fontSize, glyphX, glyphY)
		clipPath = path
		_ = c.fillStrokeTextPath(path)
	} else if doFill {
		if doClip {
			clipPath = c.glyphRenderPath(font, glyph, fontSize, glyphX, glyphY)
		}
		gb, ok := c.fetchGlyphPhasedValue(font, glyph, fontSize, glyphX, glyphY)
		if ok && gb.W > 0 && gb.H > 0 {
			_ = c.s.FillGlyph(glyphX, glyphY, &gb)
		}
	}
	if !doFill && doStroke {
		path := c.glyphRenderPath(font, glyph, fontSize, glyphX, glyphY)
		clipPath = path
		_ = c.strokeTextPath(path)
	}
	if !doFill && !doStroke && doClip {
		clipPath = c.glyphRenderPath(font, glyph, fontSize, glyphX, glyphY)
	}
	if doClip {
		c.appendTextClipPath(clipPath)
	}
	return nil
}

// BeginPDFTextObject marks a PDF BT scope. Poppler keeps the text clipping
// path outside the ordinary text cursor state and applies it only at ET.
func (c *splashCanvas) BeginPDFTextObject() {
	c.textClipPath = nil
}

// EndPDFTextObject applies any Tr 4-7 text clipping path accumulated during
// the PDF text object, matching SplashOutputDev::endTextObject.
func (c *splashCanvas) EndPDFTextObject() {
	if c == nil || c.s == nil || c.textClipPath == nil || c.textClipPath.IsEmpty() {
		c.textClipPath = nil
		return
	}
	_ = c.s.ClipToPath(c.textClipPath, false)
	c.textClipPath = nil
}

// BeginText opens a text object: stores the text origin in PDF user space (Y-up)
// for subsequent ShowText / MoveTextPoint calls (PDF 1.7 §9.4.1 BT operator).
func (c *splashCanvas) BeginText(x, y float64) {
	c.textX = x
	c.textY = y
	c.inText = true
}

// EndText closes the text object (PDF 1.7 §9.4.1 ET operator).
func (c *splashCanvas) EndText() {
	c.inText = false
}

// ShowText emits glyphs for text at the current text position, advancing the
// text X cursor by each glyph's PDF-space advance width (PDF 1.7 §9.4.4 Tj;
// Splash.cc:2603 fillGlyph blit per glyph).
func (c *splashCanvas) ShowText(text string) error {
	if c.currentFont == nil || len(text) == 0 || c.s == nil || c.s.bitmap == nil {
		return nil
	}
	font := c.currentFont
	fontSize := c.fontSize
	unitsPerEm := float64(font.UnitsPerEm())
	if unitsPerEm <= 0 {
		unitsPerEm = 1000
	}
	var codeScratch [16]uint32
	codes := appendSplashTextCodes(codeScratch[:0], text, font)
	curX := c.textX
	curY := c.textY
	userToSplash := c.deviceMatrixForCTM(c.textCTM)
	for _, charCode := range codes {
		glyph, err := font.CharCodeToGlyph(charCode)
		if err == nil {
			glyphX, glyphY := curX, c.flipY(curY)
			if c.textUserSpace {
				glyphX, glyphY = splashTransformPoint(userToSplash, curX, curY)
			}
			if c.debugGT {
				phaseXSlot := splashGlyphXPhaseSlotForTransform(glyphX, font, fontSize, c.glyphTransform)
				fracX := glyphX - math.Floor(glyphX)
				fracY := glyphY - math.Floor(glyphY)
				cacheH := splashGlyphCacheHeightForTransform(font, fontSize, c.glyphTransform)
				fmt.Fprintf(os.Stderr, "showGlyph font=%q code=%d glyph=%d renderMode=%d x=%.17g y=%.17g glyphXY=(%.17g,%.17g) frac=(%.17g,%.17g) phase=(%.2f,0.00) cacheH=%.4f userSpace=%t ctm=%v fillPattern=%T matrix=%v\n",
					font.Name(), charCode, glyph, c.textRenderMode, curX, curY, glyphX, glyphY, fracX, fracY, phaseXSlot, cacheH, c.textUserSpace, c.textCTM, c.s.state.fillPattern, c.s.state.matrix)
			}
			// Pass the final Splash-space glyph origin as phase source. Poppler
			// keys FreeType glyphs by both x and y fractional phases before
			// flooring the blit origin in Splash::fillGlyph.
			doFill := splashTextRenderModeFills(c.textRenderMode)
			doStroke := splashTextRenderModeStrokes(c.textRenderMode)
			doClip := splashTextRenderModeClips(c.textRenderMode)
			var clipPath *xpath.Path
			if doFill && doStroke {
				path := c.glyphRenderPath(font, glyph, fontSize, glyphX, glyphY)
				clipPath = path
				_ = c.fillStrokeTextPath(path)
			} else if doFill {
				if doClip {
					clipPath = c.glyphRenderPath(font, glyph, fontSize, glyphX, glyphY)
				}
				gb, ok := c.fetchGlyphPhasedValue(font, glyph, fontSize, glyphX, glyphY)
				if ok && gb.W > 0 && gb.H > 0 {
					// Place glyph at (curX, flipY(curY)) — the glyph path was
					// already flipped into splash top-down space when rasterized,
					// so this is the splash-bitmap origin for the glyph.
					_ = c.s.FillGlyph(glyphX, glyphY, &gb)
				}
			}
			if !doFill && doStroke {
				path := c.glyphRenderPath(font, glyph, fontSize, glyphX, glyphY)
				clipPath = path
				_ = c.strokeTextPath(path)
			}
			if !doFill && !doStroke && doClip {
				clipPath = c.glyphRenderPath(font, glyph, fontSize, glyphX, glyphY)
			}
			if doClip {
				c.appendTextClipPath(clipPath)
			}
		}
		width, werr := font.GetGlyphWidth(glyph)
		if werr != nil {
			width = 500
		}
		curX += (width / unitsPerEm) * fontSize
	}
	c.textX = curX
	return nil
}

// MoveTextPoint translates the current text origin by (tx, ty) in PDF user
// space (PDF 1.7 §9.4.2 Td operator).
func (c *splashCanvas) MoveTextPoint(tx, ty float64) {
	c.textX += tx
	c.textY += ty
}

// SetGlyphTransform sets the linear part [a,b,c,d] of the text rendering
// matrix used to map glyph path coordinates (PDF font space) to device pixels.
// Mirrors ImageCanvas.SetGlyphTransform; the renderer calls this via
// syncCanvasGlyphTransform before each text run so glyph rasterisation
// honours the current CTM scale (e.g. 150/72 ≈ 2.083 at 150 DPI).
func (c *splashCanvas) SetGlyphTransform(t [4]float64) {
	// The glyph raster pipeline (axis-aligned checks, cache heights, FT scale
	// derivation) consumes a Y-UP text rendering matrix. Under yDownBase the
	// evaluator's TRM is composed y-down; normalise with exact IEEE sign flips.
	if c.yDownBase {
		t[1] = -t[1]
		t[3] = -t[3]
	}
	c.glyphTransform = t
	if c.debugGT {
		fmt.Fprintf(os.Stderr, "SetGlyphTransform: %v\n", t)
	}
}

// SetTextRenderMode stores PDF text rendering mode for glyph painting.
func (c *splashCanvas) SetTextRenderMode(mode int) {
	if mode < 0 || mode > 7 {
		mode = 0
	}
	c.textRenderMode = mode
}

func splashTextRenderModeFills(mode int) bool {
	switch mode {
	case 0, 2, 4, 6:
		return true
	default:
		return false
	}
}

func splashTextRenderModeStrokes(mode int) bool {
	switch mode {
	case 1, 2, 5, 6:
		return true
	default:
		return false
	}
}

func splashTextRenderModeClips(mode int) bool {
	return mode&4 != 0
}

func (c *splashCanvas) appendTextClipPath(p *xpath.Path) {
	if c == nil || p == nil || p.IsEmpty() {
		return
	}
	if c.textClipPath == nil {
		c.textClipPath = p.Clone()
		return
	}
	c.textClipPath.AddPath(p)
}

func (c *splashCanvas) glyphRenderPath(font entity.Font, glyph uint32, fontSize, glyphX, glyphY float64) *xpath.Path {
	if font == nil {
		return nil
	}
	gt := c.glyphTransform
	if gt == ([4]float64{}) {
		gt = [4]float64{1, 0, 0, 1}
	}
	if renderer, ok := unwrapSplashGlyphPathMatrixRenderer(font); ok {
		gp, err := renderer.RenderGlyphPathMatrix(glyph, fontSize, gt)
		if err == nil && gp != nil && len(gp.Commands) > 0 {
			p := glyphPathToXPath(gp)
			if p != nil && !p.IsEmpty() {
				p.Offset(glyphX, glyphY)
				return p
			}
		}
	}
	gp, err := font.RenderGlyph(glyph, fontSize)
	if err != nil || gp == nil || len(gp.Commands) == 0 {
		return nil
	}
	p := glyphPathToXPathWithTransform(gp, gt)
	if p == nil || p.IsEmpty() {
		return nil
	}
	p.Offset(glyphX, glyphY)
	return p
}

func xpathPathBounds(p *xpath.Path) (x0, y0, x1, y1 float64) {
	if p == nil || p.Length() == 0 {
		return 0, 0, 0, 0
	}
	pt, _ := p.Point(0)
	x0, y0, x1, y1 = pt.X, pt.Y, pt.X, pt.Y
	for i := 1; i < p.Length(); i++ {
		pt, _ = p.Point(i)
		if pt.X < x0 {
			x0 = pt.X
		}
		if pt.X > x1 {
			x1 = pt.X
		}
		if pt.Y < y0 {
			y0 = pt.Y
		}
		if pt.Y > y1 {
			y1 = pt.Y
		}
	}
	return x0, y0, x1, y1
}

func (c *splashCanvas) textFillPathWithYMinBoundaryTie(p *xpath.Path) *xpath.Path {
	if p == nil || p.IsEmpty() || c == nil {
		return p
	}
	if c.textRenderMode != 2 && c.textRenderMode != 6 {
		return p
	}

	x0, y0, x1, y1 := xpathPathBounds(p)
	if x1-x0 > 6 || y1-y0 > 4 {
		return p
	}
	if math.Abs(y0-math.Round(y0)) > 1e-9 {
		return p
	}
	bias := textFillYMinBoundaryTieBias(y0)
	if bias == 0 {
		return p
	}

	out := p.Clone()
	out.Offset(0, bias)
	return out
}

func textFillYMinBoundaryTieBias(yMin float64) float64 {
	// Poppler's FreeType glyph path can enter Splash's AA scanner a single
	// float step below an integral y-min. Pure-Go outlines can land exactly
	// on the integer boundary, excluding the top AA sub-row for tiny Tr=2
	// glyph fills. Move only enough to resolve that floor() tie.
	return math.Nextafter(yMin, math.Inf(-1)) - yMin
}

func (c *splashCanvas) fillStrokeTextGlyphPath(font entity.Font, glyph uint32, fontSize, glyphX, glyphY float64) error {
	p := c.glyphRenderPath(font, glyph, fontSize, glyphX, glyphY)
	return c.fillStrokeTextPath(p)
}

func (c *splashCanvas) fillStrokeTextPath(p *xpath.Path) error {
	if p == nil || p.IsEmpty() {
		return nil
	}
	return c.withTextGlyphPathIntegerSlopeBias(func() error {
		// Poppler uses the same outline path for Tr 2/6 fill+stroke text and keeps
		// stroke adjustment disabled while painting that path.
		savedStrokeAdjust := c.s.state.strokeAdjust
		c.s.SetStrokeAdjust(false)
		defer c.s.SetStrokeAdjust(savedStrokeAdjust)
		fillPath := c.textFillPathWithYMinBoundaryTie(p)
		if err := c.s.Fill(fillPath, false); err != nil {
			return err
		}
		if err := c.strokeTextPathWithPopplerLineWidth(p); err != nil {
			return err
		}
		return nil
	})
}

func (c *splashCanvas) withTextGlyphPathIntegerSlopeBias(paint func() error) error {
	if paint == nil {
		return nil
	}
	if c == nil || c.s == nil {
		return paint()
	}
	saved := c.s.textGlyphPathIntegerSlopeBias
	c.s.textGlyphPathIntegerSlopeBias = true
	defer func() {
		c.s.textGlyphPathIntegerSlopeBias = saved
	}()
	return paint()
}

func (c *splashCanvas) strokeTextGlyphPath(font entity.Font, glyph uint32, fontSize, glyphX, glyphY float64) error {
	p := c.glyphRenderPath(font, glyph, fontSize, glyphX, glyphY)
	return c.strokeTextPath(p)
}

func (c *splashCanvas) strokeTextPath(p *xpath.Path) error {
	if p == nil || p.IsEmpty() {
		return nil
	}
	// Poppler disables stroke adjustment for text strokes in
	// SplashOutputDev::drawChar because glyph outlines look misaligned when
	// horizontal edges are snapped like ordinary vector strokes.
	savedStrokeAdjust := c.s.state.strokeAdjust
	c.s.SetStrokeAdjust(false)
	defer c.s.SetStrokeAdjust(savedStrokeAdjust)
	return c.strokeTextPathWithPopplerLineWidth(p)
}

func (c *splashCanvas) strokeTextPathWithPopplerLineWidth(p *xpath.Path) error {
	if c == nil || c.s == nil || c.s.state == nil {
		return nil
	}
	lineWidth := c.s.state.lineWidth
	if lineWidth == 0 {
		c.s.SetLineWidth(c.popplerTextZeroStrokeLineWidth())
		defer c.s.SetLineWidth(lineWidth)
	}
	return c.s.Stroke(p)
}

func (c *splashCanvas) popplerTextZeroStrokeLineWidth() float64 {
	vDPI := c.popplerTextVDPI()
	if vDPI <= 0 {
		vDPI = 150
	}
	return 1 / vDPI
}

func (c *splashCanvas) popplerTextVDPI() float64 {
	if c == nil {
		return 150
	}
	gt := c.glyphTransform
	if gt == ([4]float64{}) {
		return 150
	}
	if vScale := math.Hypot(gt[2], gt[3]); vScale > 0 {
		return 72 * vScale
	}
	if hScale := math.Hypot(gt[0], gt[1]); hScale > 0 {
		return 72 * hScale
	}
	return 150
}

// fetchGlyph returns a rasterized GlyphBitmap for (font, glyph, fontSize),
// using c.glyphCache to amortise repeated rasterization of the same glyph
// (Splash.cc:2603 hot path mitigation).
//
// Phase 4-Dev6 (2026-04-28): when the font implements BitmapGlyphRendererPhased
// (FreeType-backed Type1/TrueType/CFF) we route through FT_Render_Glyph in
// normal AA mode — exactly like Poppler's SplashFTFont::makeGlyph
// (SplashFTFont.cc:187-263). This bypasses the splash port's path-based 4×4
// AA scanner with aaGamma=1.5, which over-fills edges and produces ~5pp
// darker glyphs vs Poppler on LaTeX cm-super pages (GeoTopo p55: 94.27%
// → 99%+). Path-based fallback retained for fonts without FT.
func (c *splashCanvas) fetchGlyph(font entity.Font, glyph uint32, fontSize float64) *GlyphBitmap {
	return c.fetchGlyphPhased(font, glyph, fontSize, 0, 0)
}

// fetchGlyphPhased is fetchGlyph with explicit sub-pixel phase support.
// phaseX is the Splash-space glyph origin used by the FT phased renderer to
// align glyph anti-aliasing with the fractional cursor position. Poppler's
// SplashFTFont ignores yFrac for FT glyphs, so the FT y phase is always zero.
func (c *splashCanvas) fetchGlyphPhased(font entity.Font, glyph uint32, fontSize, phaseX, phaseY float64) *GlyphBitmap {
	gb, ok := c.fetchGlyphPhasedValue(font, glyph, fontSize, phaseX, phaseY)
	if !ok {
		return nil
	}
	return &gb
}

func (c *splashCanvas) resolveTextRunCache(font entity.Font, fontSize float64, gt [4]float64) *textRunGlyphCache {
	tr := &c.textRun
	if tr.valid && tr.font == font && tr.fontSize == fontSize && tr.gt == gt {
		return tr
	}
	*tr = textRunGlyphCache{
		valid:    true,
		font:     font,
		fontSize: fontSize,
		gt:       gt,
		sizeQ:    int64(math.Round(fontSize * 64)),
		gtQ: [4]int64{
			int64(math.Round(gt[0] * splashGlyphTransformCacheScale)),
			int64(math.Round(gt[1] * splashGlyphTransformCacheScale)),
			int64(math.Round(gt[2] * splashGlyphTransformCacheScale)),
			int64(math.Round(gt[3] * splashGlyphTransformCacheScale)),
		},
		axisAligned: math.Abs(gt[1]) < 1e-6 && math.Abs(gt[2]) < 1e-6 && gt[0] > 0 && gt[3] > 0,
	}
	if c.useFTFastPath {
		tr.cacheH = splashGlyphCacheHeightForTransform(font, fontSize, gt)
		if !tr.axisAligned {
			tr.scaleY = math.Hypot(gt[2], gt[3])
			if tr.scaleY > 0 {
				tr.mpr, tr.hasMPR = unwrapSplashMatrixPhasedRenderer(font)
			}
		} else {
			tr.scaleX = math.Abs(gt[0])
			tr.scaleY = math.Abs(gt[3])
			if tr.scaleX > 0 && tr.scaleY > 0 {
				tr.tpr, tr.hasTPR = unwrapSplashTransformedPhasedRenderer(font)
			}
			if math.Abs(gt[0]-gt[3]) < 0.01 {
				scale := 0.5 * (gt[0] + gt[3])
				dpi := int(math.Round(72 * scale))
				if dpi > 0 {
					tr.dpi = dpi
					tr.hasDPI = true
					tr.pr, tr.hasPR = unwrapSplashPhasedRenderer(font)
					if !tr.hasPR {
						tr.br, tr.hasBR = unwrapSplashBitmapRenderer(font)
					}
				}
			}
		}
	}
	return tr
}

func (c *splashCanvas) fetchGlyphPhasedValue(font entity.Font, glyph uint32, fontSize, phaseX, phaseY float64) (GlyphBitmap, bool) {
	if c.glyphCache == nil {
		c.glyphCache = acquireGlyphCache()
	}
	gt := c.glyphTransform
	if gt == ([4]float64{}) {
		gt = [4]float64{1, 0, 0, 1}
	}
	tr := c.resolveTextRunCache(font, fontSize, gt)
	gtQ := tr.gtQ
	sizeQ := tr.sizeQ

	// Try FreeType bitmap fast path first (matches ImageCanvas behaviour and
	// Poppler's SplashFTFont::makeGlyph). Rotated/sheared glyphs use the full
	// 2x2 matrix path; axis-aligned glyphs keep the existing scale-only path.
	// Set SPLASH_DISABLE_FT_GLYPH=1 to force the path-based fallback.
	if c.useFTFastPath && !tr.axisAligned {
		if tr.hasMPR {
			phaseXSlot := splashGlyphXPhaseSlotForCacheHeight(phaseX, tr.cacheH)
			phaseYSlot := 0.0
			phaseXQ := splashGlyphPhaseQ(phaseXSlot)
			phaseYQ := splashGlyphPhaseQ(phaseYSlot)
			key := glyphCacheKey{
				font:    font,
				glyph:   glyph,
				sizeQ:   sizeQ,
				gtQ:     gtQ,
				phaseXQ: phaseXQ,
				phaseYQ: phaseYQ,
			}
			if entry, ok := c.glyphCache[key]; ok {
				return entry.gb, entry.valid
			}
			buf, bw, bh, bleft, btop, err := tr.mpr.RenderGlyphBitmapMatrixPhased(glyph, fontSize, gt, phaseXSlot, phaseYSlot)
			if err == nil && len(buf) > 0 && bw > 0 && bh > 0 {
				gb := GlyphBitmap{
					X:    -bleft,
					Y:    btop,
					W:    bw,
					H:    bh,
					AA:   true,
					Data: buf,
				}
				c.glyphCache[key] = glyphCacheEntry{gb: gb, valid: true}
				if c.debugGT {
					fmt.Fprintf(os.Stderr, "fetchGlyph(FT-matrix) font=%s glyph=%d size=%.8f gt=%v phase=(%.2f,%.2f) bw=%d bh=%d bleft=%d btop=%d\n",
						font.Name(), glyph, fontSize, gt, phaseXSlot, phaseYSlot, bw, bh, bleft, btop)
				}
				return gb, true
			}
		}
	}
	if c.useFTFastPath && tr.axisAligned {
		if tr.hasTPR {
			phaseXSlot := splashGlyphXPhaseSlotForCacheHeight(phaseX, tr.cacheH)
			phaseYSlot := 0.0
			phaseXQ := splashGlyphPhaseQ(phaseXSlot)
			phaseYQ := splashGlyphPhaseQ(phaseYSlot)
			key := glyphCacheKey{
				font:    font,
				glyph:   glyph,
				sizeQ:   sizeQ,
				gtQ:     gtQ,
				phaseXQ: phaseXQ,
				phaseYQ: phaseYQ,
			}
			if entry, ok := c.glyphCache[key]; ok {
				return entry.gb, entry.valid
			}
			buf, bw, bh, bleft, btop, err := tr.tpr.RenderGlyphBitmapTransformedPhased(glyph, fontSize, tr.scaleX, tr.scaleY, phaseXSlot, phaseYSlot)
			if err == nil && len(buf) > 0 && bw > 0 && bh > 0 {
				gb := GlyphBitmap{
					X:    -bleft,
					Y:    btop,
					W:    bw,
					H:    bh,
					AA:   true,
					Data: buf,
				}
				c.glyphCache[key] = glyphCacheEntry{gb: gb, valid: true}
				if c.debugGT {
					fmt.Fprintf(os.Stderr, "fetchGlyph(FT-transformed) font=%s glyph=%d size=%.8f sx=%.8f sy=%.8f phase=(%.2f,%.2f) bw=%d bh=%d bleft=%d btop=%d\n",
						font.Name(), glyph, fontSize, tr.scaleX, tr.scaleY, phaseXSlot, phaseYSlot, bw, bh, bleft, btop)
				}
				return gb, true
			}
		}
		if tr.hasDPI {
			if tr.hasPR {
				phaseXSlot := splashGlyphXPhaseSlotForCacheHeight(phaseX, tr.cacheH)
				phaseYSlot := 0.0
				phaseXQ := splashGlyphPhaseQ(phaseXSlot)
				phaseYQ := splashGlyphPhaseQ(phaseYSlot)
				key := glyphCacheKey{
					font:    font,
					glyph:   glyph,
					sizeQ:   sizeQ,
					gtQ:     gtQ,
					phaseXQ: phaseXQ,
					phaseYQ: phaseYQ,
				}
				if entry, ok := c.glyphCache[key]; ok {
					return entry.gb, entry.valid
				}
				buf, bw, bh, bleft, btop, err := tr.pr.RenderGlyphBitmapPhased(glyph, fontSize, tr.dpi, phaseXSlot, phaseYSlot)
				if err == nil && len(buf) > 0 && bw > 0 && bh > 0 {
					gb := GlyphBitmap{
						X:    -bleft,
						Y:    btop,
						W:    bw,
						H:    bh,
						AA:   true,
						Data: buf,
					}
					c.glyphCache[key] = glyphCacheEntry{gb: gb, valid: true}
					if c.debugGT {
						fmt.Fprintf(os.Stderr, "fetchGlyph(FT) font=%s glyph=%d size=%.8f dpi=%d phase=(%.2f,%.2f) bw=%d bh=%d bleft=%d btop=%d\n",
							font.Name(), glyph, fontSize, tr.dpi, phaseXSlot, phaseYSlot, bw, bh, bleft, btop)
					}
					return gb, true
				}
			} else if tr.hasBR {
				key := glyphCacheKey{
					font:    font,
					glyph:   glyph,
					sizeQ:   sizeQ,
					gtQ:     gtQ,
					phaseXQ: -1,
					phaseYQ: -1,
				}
				if entry, ok := c.glyphCache[key]; ok {
					return entry.gb, entry.valid
				}
				buf, bw, bh, bleft, btop, err := tr.br.RenderGlyphBitmap(glyph, fontSize, tr.dpi)
				if err == nil && len(buf) > 0 && bw > 0 && bh > 0 {
					gb := GlyphBitmap{
						X:    -bleft,
						Y:    btop,
						W:    bw,
						H:    bh,
						AA:   true,
						Data: buf,
					}
					c.glyphCache[key] = glyphCacheEntry{gb: gb, valid: true}
					return gb, true
				}
			}
		}
	}

	// Path-based fallback (legacy P4-Dev1 behaviour).
	key := glyphCacheKey{
		font:    font,
		glyph:   glyph,
		sizeQ:   sizeQ,
		gtQ:     gtQ,
		phaseXQ: -2, // distinct from FT cache slots
		phaseYQ: -2,
	}
	if entry, ok := c.glyphCache[key]; ok {
		return entry.gb, entry.valid
	}
	gp, err := font.RenderGlyph(glyph, fontSize)
	if err != nil || gp == nil || len(gp.Commands) == 0 {
		c.glyphCache[key] = glyphCacheEntry{}
		return GlyphBitmap{}, false
	}
	p := glyphPathToXPathWithTransform(gp, gt)
	if p.IsEmpty() {
		c.glyphCache[key] = glyphCacheEntry{}
		return GlyphBitmap{}, false
	}
	gb := RasterizeGlyph(p, 1.0, false)
	if gb == nil {
		c.glyphCache[key] = glyphCacheEntry{}
		return GlyphBitmap{}, false
	}
	if c.debugGT {
		fmt.Fprintf(os.Stderr, "fetchGlyph(path) font=%s glyph=%d size=%.2f gt=%v gpW=?? gbW=%d gbH=%d\n", font.Name(), glyph, fontSize, gt, gb.W, gb.H)
	}
	c.glyphCache[key] = glyphCacheEntry{gb: *gb, valid: true}
	return *gb, true
}

// unwrapSplashBitmapRenderer mirrors canvas.unwrapBitmapRenderer — splits the
// font wrapper chain to find a font with FreeType bitmap support.
func unwrapSplashBitmapRenderer(font entity.Font) (entity.BitmapGlyphRenderer, bool) {
	if br, ok := font.(entity.BitmapGlyphRenderer); ok {
		return br, true
	}
	type baseUnwrapper interface {
		BaseFont() entity.Font
	}
	if u, ok := font.(baseUnwrapper); ok {
		if base := u.BaseFont(); base != nil {
			return unwrapSplashBitmapRenderer(base)
		}
	}
	return nil, false
}

// splashTransformedPhasedRenderer mirrors canvas.transformedPhasedGlyphRenderer —
// FreeType-backed fonts that accept separate scaleX/scaleY (matches poppler's
// SplashFTFont path).
type splashTransformedPhasedRenderer interface {
	RenderGlyphBitmapTransformedPhased(glyph uint32, sizePt, scaleX, scaleY, phaseX, phaseY float64) ([]byte, int, int, int, int, error)
}

// splashMatrixPhasedRenderer mirrors Poppler's SplashFTFont full 2x2 matrix
// path for rotated or sheared glyphs.
type splashMatrixPhasedRenderer interface {
	RenderGlyphBitmapMatrixPhased(glyph uint32, sizePt float64, matrix [4]float64, phaseX, phaseY float64) ([]byte, int, int, int, int, error)
}

type splashGlyphPathMatrixRenderer interface {
	RenderGlyphPathMatrix(glyph uint32, sizePt float64, matrix [4]float64) (*entity.GlyphPath, error)
}

type splashGlyphPathTextMatrixRenderer interface {
	RenderGlyphPathTextMatrix(glyph uint32, sizePt float64, matrix [4]float64) (*entity.GlyphPath, error)
}

// unwrapSplashTransformedPhasedRenderer walks the BaseFont chain looking for a
// font that implements RenderGlyphBitmapTransformedPhased.
func unwrapSplashTransformedPhasedRenderer(font entity.Font) (splashTransformedPhasedRenderer, bool) {
	if pr, ok := font.(splashTransformedPhasedRenderer); ok {
		return pr, true
	}
	type baseUnwrapper interface {
		BaseFont() entity.Font
	}
	if u, ok := font.(baseUnwrapper); ok {
		if base := u.BaseFont(); base != nil {
			return unwrapSplashTransformedPhasedRenderer(base)
		}
	}
	return nil, false
}

// unwrapSplashMatrixPhasedRenderer walks the BaseFont chain looking for a font
// that implements RenderGlyphBitmapMatrixPhased.
func unwrapSplashMatrixPhasedRenderer(font entity.Font) (splashMatrixPhasedRenderer, bool) {
	if pr, ok := font.(splashMatrixPhasedRenderer); ok {
		return pr, true
	}
	type baseUnwrapper interface {
		BaseFont() entity.Font
	}
	if u, ok := font.(baseUnwrapper); ok {
		if base := u.BaseFont(); base != nil {
			return unwrapSplashMatrixPhasedRenderer(base)
		}
	}
	return nil, false
}

// unwrapSplashGlyphPathMatrixRenderer walks the BaseFont chain looking for a
// font that implements RenderGlyphPathMatrix.
func unwrapSplashGlyphPathMatrixRenderer(font entity.Font) (splashGlyphPathMatrixRenderer, bool) {
	if pr, ok := font.(splashGlyphPathMatrixRenderer); ok {
		return pr, true
	}
	type baseUnwrapper interface {
		BaseFont() entity.Font
	}
	if u, ok := font.(baseUnwrapper); ok {
		if base := u.BaseFont(); base != nil {
			return unwrapSplashGlyphPathMatrixRenderer(base)
		}
	}
	return nil, false
}

// unwrapSplashGlyphPathTextMatrixRenderer walks the BaseFont chain looking for a
// font that implements RenderGlyphPathTextMatrix.
func unwrapSplashGlyphPathTextMatrixRenderer(font entity.Font) (splashGlyphPathTextMatrixRenderer, bool) {
	if pr, ok := font.(splashGlyphPathTextMatrixRenderer); ok {
		return pr, true
	}
	type baseUnwrapper interface {
		BaseFont() entity.Font
	}
	if u, ok := font.(baseUnwrapper); ok {
		if base := u.BaseFont(); base != nil {
			return unwrapSplashGlyphPathTextMatrixRenderer(base)
		}
	}
	return nil, false
}

// unwrapSplashPhasedRenderer mirrors canvas.unwrapPhasedRenderer — splits the
// font wrapper chain to find a font with phased FreeType bitmap support.
func unwrapSplashPhasedRenderer(font entity.Font) (entity.BitmapGlyphRendererPhased, bool) {
	if pr, ok := font.(entity.BitmapGlyphRendererPhased); ok {
		return pr, true
	}
	type baseUnwrapper interface {
		BaseFont() entity.Font
	}
	if u, ok := font.(baseUnwrapper); ok {
		if base := u.BaseFont(); base != nil {
			return unwrapSplashPhasedRenderer(base)
		}
	}
	return nil, false
}

// splashGlyphXPhaseSlot mirrors canvas.popplerGlyphXPhaseForFont — the
// FreeType phased renderer expects 0/0.25/0.5/0.75 sub-pixel offsets, and
// large glyphs (cache height > 50px) skip phasing for cache reuse parity
// with poppler (canvas/image_canvas_text.go:152).
func splashGlyphXPhaseSlot(x float64, font entity.Font, fontSize, scaleY float64) float64 {
	return splashGlyphXPhaseSlotForCacheHeight(x, splashGlyphCacheHeight(font, fontSize, scaleY))
}

func splashGlyphXPhaseSlotForTransform(x float64, font entity.Font, fontSize float64, gt [4]float64) float64 {
	return splashGlyphXPhaseSlotForCacheHeight(x, splashGlyphCacheHeightForTransform(font, fontSize, gt))
}

func splashGlyphXPhaseSlotForCacheHeight(x, cacheHeight float64) float64 {
	if cacheHeight > 50 {
		return 0
	}
	frac := x - math.Floor(x)
	phase := math.Floor(frac * 4)
	if phase < 0 {
		return 0
	}
	if phase > 3 {
		return 0.75
	}
	return phase / 4
}

func splashGlyphPhaseQ(phase float64) int8 {
	q := int8(math.Round(phase * 4))
	if q < 0 {
		return 0
	}
	if q > 3 {
		return 3
	}
	return q
}

func splashGlyphCacheHeight(font entity.Font, fontSize, scaleY float64) float64 {
	if font == nil || fontSize <= 0 || scaleY <= 0 {
		return 0
	}
	return splashGlyphCacheHeightForTransform(font, fontSize, [4]float64{1, 0, 0, scaleY})
}

func splashGlyphCacheHeightForTransform(font entity.Font, fontSize float64, gt [4]float64) float64 {
	if font == nil || fontSize <= 0 {
		return 0
	}
	xMin, yMin, xMax, yMax, units := splashGlyphCacheBBoxAndUnits(font)
	if units <= 0 {
		return 0
	}
	scale := fontSize / float64(units)
	y0 := splashGlyphCacheTransformedY(xMin, yMin, gt, scale)
	y1 := y0
	for _, pt := range [][2]float64{
		{xMin, yMax},
		{xMax, yMin},
		{xMax, yMax},
	} {
		y := splashGlyphCacheTransformedY(pt[0], pt[1], gt, scale)
		if y < y0 {
			y0 = y
		}
		if y > y1 {
			y1 = y
		}
	}
	return float64(y1-y0) + 3
}

func splashGlyphCacheBBoxAndUnits(font entity.Font) (float64, float64, float64, float64, uint16) {
	if xMin, yMin, xMax, yMax, units, ok := splashPopplerGlyphCacheBBox(font); ok && units > 0 {
		return xMin, yMin, xMax, yMax, units
	}
	if xMin, yMin, xMax, yMax, units, ok := splashFreeTypeGlyphCacheBBox(font); ok && units > 0 {
		return xMin, yMin, xMax, yMax, units
	}
	xMin, yMin, xMax, yMax := font.GetBoundingBox()
	unitsPerEm := font.UnitsPerEm()
	if unitsPerEm == 0 {
		unitsPerEm = 1000
	}
	return xMin, yMin, xMax, yMax, unitsPerEm
}

type splashFreeTypeGlyphCacheBBoxProvider interface {
	FreeTypeBoundingBox() (float64, float64, float64, float64, uint16, bool)
}

func splashFreeTypeGlyphCacheBBox(font entity.Font) (float64, float64, float64, float64, uint16, bool) {
	if provider, ok := font.(splashFreeTypeGlyphCacheBBoxProvider); ok {
		return provider.FreeTypeBoundingBox()
	}
	type baseUnwrapper interface {
		BaseFont() entity.Font
	}
	if unwrapper, ok := font.(baseUnwrapper); ok {
		if base := unwrapper.BaseFont(); base != nil {
			return splashFreeTypeGlyphCacheBBox(base)
		}
	}
	return 0, 0, 0, 0, 0, false
}

func splashGlyphCacheTransformedY(x, y float64, gt [4]float64, scale float64) int {
	return int((gt[1]*x + gt[3]*y) * scale)
}

type splashPopplerGlyphCacheBBoxProvider interface {
	PopplerGlyphCacheBBox() (float64, float64, float64, float64, uint16, bool)
}

func splashPopplerGlyphCacheBBox(font entity.Font) (float64, float64, float64, float64, uint16, bool) {
	if provider, ok := font.(splashPopplerGlyphCacheBBoxProvider); ok {
		return provider.PopplerGlyphCacheBBox()
	}
	type baseUnwrapper interface {
		BaseFont() entity.Font
	}
	if unwrapper, ok := font.(baseUnwrapper); ok {
		if base := unwrapper.BaseFont(); base != nil {
			return splashPopplerGlyphCacheBBox(base)
		}
	}
	return 0, 0, 0, 0, 0, false
}

// glyphPathToXPath converts an entity.GlyphPath (already scaled to fontSize)
// into an xpath.Path used by RasterizeGlyph.
//
// IMPORTANT (P4 hotfix 2026-04-27): entity.Font.RenderGlyph returns coordinates
// in a Y-DOWN convention — apex of an 'A' has NEGATIVE Y, baseline at Y=0
// (mirrors freetype/sfnt conventions when paired with the legacy
// canvas.glyphTransform whose gt[3] is positive). Splash's bitmap is also
// Y-down. The two conventions match — we MUST NOT negate Y here.
//
// The earlier P4-Dev1 implementation negated Y, which produced an upside-down
// glyph bitmap (apex at the bottom row of the cache); when Splash.fillGlyph
// then placed g.Y=0 at flipY(curY) the entire glyph also rendered BELOW the
// baseline, yielding the 180°-rotated text seen in Phase 4 corpus output.
func glyphPathToXPath(gp *entity.GlyphPath) *xpath.Path {
	return glyphPathToXPathWithTransform(gp, [4]float64{1, 0, 0, 1})
}

// glyphPathToXPathWithTransform converts an entity.GlyphPath to an xpath.Path,
// applying the linear glyph transform gt = [a,b,c,d] so glyph coordinates land
// in device pixels (matches ImageCanvas.renderGlyphPath transformGlyphPoint at
// image_canvas_text.go:231). Without this the path stays at PDF user-space
// scale while glyph origins are placed in device pixels, producing glyphs at
// 72/dpi of their intended size and proportionally wide letter spacing.
func glyphPathToXPathWithTransform(gp *entity.GlyphPath, gt [4]float64) *xpath.Path {
	out := xpath.NewPath()
	if gp == nil {
		return out
	}
	tx := func(x, y float64) (float64, float64) {
		return gt[0]*x + gt[2]*y, gt[1]*x + gt[3]*y
	}
	for _, cmd := range gp.Commands {
		switch v := cmd.(type) {
		case *entity.PathMoveTo:
			x, y := tx(v.X, v.Y)
			_ = out.MoveTo(x, y)
		case *entity.PathLineTo:
			x, y := tx(v.X, v.Y)
			_ = out.LineTo(x, y)
		case *entity.PathCurveTo:
			x1, y1 := tx(v.X1, v.Y1)
			x2, y2 := tx(v.X2, v.Y2)
			x3, y3 := tx(v.X3, v.Y3)
			_ = out.CurveTo(x1, y1, x2, y2, x3, y3)
		case *entity.PathClose:
			// Poppler's SplashFTFont glyph callbacks call SplashPath::close()
			// with force=false; forcing a duplicate close segment changes glyph
			// stroke joins when the outline already returned to the contour start.
			_ = out.Close(false)
		}
	}
	return out
}

// appendSplashTextCodes decodes a PDF text string into character codes into dst
// without heap allocation when dst has sufficient capacity (PDF 1.7 §9.7.6.3).
func appendSplashTextCodes(dst []uint32, text string, font entity.Font) []uint32 {
	if len(text) == 0 {
		return dst
	}
	if font != nil && font.IsCIDFont() {
		for i := 0; i < len(text); {
			if i+1 < len(text) {
				dst = append(dst, uint32(text[i])<<8|uint32(text[i+1]))
				i += 2
				continue
			}
			dst = append(dst, uint32(text[i]))
			i++
		}
		return dst
	}
	for i := 0; i < len(text); i++ {
		dst = append(dst, uint32(text[i]))
	}
	return dst
}

// splashSplitTextCodes mirrors canvas.splitTextCodes — CIDFont strings carry
// 2-byte codes, simple fonts carry 1-byte (PDF 1.7 §9.7.6.3).
func splashSplitTextCodes(raw []byte, font entity.Font) []uint32 {
	if len(raw) == 0 {
		return nil
	}
	if font != nil && font.IsCIDFont() {
		out := make([]uint32, 0, (len(raw)+1)/2)
		for i := 0; i < len(raw); {
			if i+1 < len(raw) {
				out = append(out, uint32(raw[i])<<8|uint32(raw[i+1]))
				i += 2
				continue
			}
			out = append(out, uint32(raw[i]))
			i++
		}
		return out
	}
	out := make([]uint32, 0, len(raw))
	for _, b := range raw {
		out = append(out, uint32(b))
	}
	return out
}

// BeginType3Glyph marks entry into a Type3 CharProc replay.
func (c *splashCanvas) BeginType3Glyph() { c.type3Depth++ }

// EndType3Glyph marks exit from a Type3 CharProc replay.
func (c *splashCanvas) EndType3Glyph() {
	if c.type3Depth > 0 {
		c.type3Depth--
	}
}

// BeginType3GlyphCache marks a Type3 CharProc replay that Poppler renders via
// a cached d1 glyph bitmap.
func (c *splashCanvas) BeginType3GlyphCache() { c.type3CacheDepth++ }

// EndType3GlyphCache marks exit from a cached Type3 glyph replay.
func (c *splashCanvas) EndType3GlyphCache() {
	if c.type3CacheDepth > 0 {
		c.type3CacheDepth--
	}
}

// type3TempState captures the page splash while a Type3 CharProc is rendered to
// a small glyph-relative Mono8 bitmap, mirroring Poppler's
// SplashOutputDev::type3D1 → endType3Char::drawType3Glyph temp-bitmap path.
// Rendering at glyph-relative magnitude (seg coords ~10 instead of ~1e5) avoids
// the catastrophic float cancellation the device-magnitude scan converter
// suffers at 45° cap edges (doc_027 DejaVuSans Type3 glyphs), where
// xbase = X0 - Y0·dxdy loses ~5e-11 of precision and floors a cap edge to 45
// instead of 46.
type type3TempState struct {
	origSplash *Splash
	tempBitmap *Bitmap
	w, h       int
	blitX      int
	blitY      int
}

// type3TempCoveragePattern is the solid white pattern used while rendering a
// Type3 CharProc to the temp bitmap so each pixel stores the scan converter's
// coverage (mirrors Poppler SplashOutputDev::type3D1's solid temp fill pattern).
var type3TempCoveragePattern = NewSolidColor(Color{0xff, 0xff, 0xff})

// inType3TempBitmap reports whether the canvas is currently rendering a Type3
// CharProc onto the temporary glyph-relative bitmap.
func (c *splashCanvas) inType3TempBitmap() bool {
	return c != nil && c.type3Temp != nil && c.type3Temp.origSplash != nil
}

// type3TempTransformPoint applies the 2×3 matrix m to (x,y) (PDF user space).
func type3TempTransformPoint(m [6]float64, x, y float64) (float64, float64) {
	return m[0]*x + m[2]*y + m[4], m[1]*x + m[3]*y + m[5]
}

// type3TempDeviceBBox transforms a font-space bbox by glyphCTM and returns the
// Y-up device-space min/max (matches evaluator.transformedBBoxBounds).
func type3TempDeviceBBox(glyphCTM [6]float64, bbox [4]float64) (xMin, yMin, xMax, yMax float64) {
	corners := [4][2]float64{
		{bbox[0], bbox[1]}, {bbox[0], bbox[3]},
		{bbox[2], bbox[1]}, {bbox[2], bbox[3]},
	}
	xMin, yMin = type3TempTransformPoint(glyphCTM, corners[0][0], corners[0][1])
	xMax, yMax = xMin, yMin
	for _, p := range corners[1:] {
		px, py := type3TempTransformPoint(glyphCTM, p[0], p[1])
		if px < xMin {
			xMin = px
		} else if px > xMax {
			xMax = px
		}
		if py < yMin {
			yMin = py
		} else if py > yMax {
			yMax = py
		}
	}
	return xMin, yMin, xMax, yMax
}

// PrepareType3TempBitmap mirrors Poppler SplashOutputDev::type3D1: compute the
// glyph cache box from the font bbox, allocate a Mono8 temp bitmap sized to it,
// install a fresh Splash whose matrix is identity (the evaluator feeds already
// glyph-relative stored coords via tempCTM), and swap it in as the active
// canvas. The returned tempCTM replaces the evaluator's transform so the
// CharProc path is generated at glyph-relative magnitude. Returns ok=false (no
// change) when the glyph box is degenerate or too large.
//
// Coordinate derivation. The page stores path points as (D_x, flipY(D_y)) where
// (D_x, D_y) = transform(glyphCTM, g) are device Y-up coords and flipY(D_y) =
// Cp - D_y. We want the temp bitmap's pixel (px,py) to map back to page stored
// (blitX+px, blitY+py), so the temp stored coord must be (D_x - blitX,
// (Cp-D_y) - blitY). Since the evaluator computes transform(tempCTM,g) = (P_x,
// P_y) and the canvas stores (P_x, Cp - P_y), matching gives tempCTM[4] =
// glyphCTM[4] - blitX and tempCTM[5] = glyphCTM[5] + blitY.
//
// The blit origin mirrors Poppler type3D1's cache box: relX = floor(sXMin -
// sPenX) - 2, relY = floor(sYMin - sPenY) - 2 where sPenX = glyphCTM[4],
// sPenY = Cp - glyphCTM[5] and the bbox Y-up extrema flip to sYMin = Cp - yMax,
// sYMax = Cp - yMin; blitX = floor(sPenX) + relX, blitY = floor(sPenY) + relY.
// The temp box width/height are ceil(max)-floor(min)+4 over the stored extrema.
func (c *splashCanvas) PrepareType3TempBitmap(glyphCTM [6]float64, fontBBox [4]float64) (tempCTM [6]float64, w, h, blitX, blitY int, ok bool) {
	if c == nil || c.s == nil {
		return [6]float64{}, 0, 0, 0, 0, false
	}
	if fontBBox[0] == 0 && fontBBox[1] == 0 && fontBBox[2] == 0 && fontBBox[3] == 0 {
		return [6]float64{}, 0, 0, 0, 0, false
	}
	xMin, yMin, xMax, yMax := type3TempDeviceBBox(glyphCTM, fontBBox)
	sPenX := glyphCTM[4]
	var sPenY, sXMin, sXMax, sYMin, sYMax float64
	if c.yDownBase {
		// glyphCTM is already y-down device space; no page-flip conversions.
		sPenY = glyphCTM[5]
		sXMin, sXMax = xMin, xMax
		sYMin, sYMax = yMin, yMax
	} else {
		Cp := c.flipYOrigin()
		sPenY = Cp - glyphCTM[5]
		sXMin, sXMax = xMin, xMax
		sYMin = Cp - yMax
		sYMax = Cp - yMin
	}
	relX := math.Floor(sXMin-sPenX) - 2
	relY := math.Floor(sYMin-sPenY) - 2
	w = int(math.Ceil(sXMax)-math.Floor(sXMin)) + 4
	h = int(math.Ceil(sYMax)-math.Floor(sYMin)) + 4
	if w <= 0 || h <= 0 || w*h > 100000 {
		return [6]float64{}, 0, 0, 0, 0, false
	}
	blitX = int(math.Floor(sPenX)) + int(relX)
	blitY = int(math.Floor(sPenY)) + int(relY)

	// Poppler uses a Mono8 temp bitmap. We use RGB8 here because the Go Splash
	// Fill/AA pipe is exercised in production only for RGB8 (Mono8 Fill is
	// untested). With a solid white fill pattern over a black-cleared bitmap,
	// each channel of a covered pixel equals the scan converter's coverage byte
	// (aSrc*255/alpha2), identical to the Mono8 value Poppler stores. We extract
	// the red channel as the glyph alpha, so the blit is byte-identical to a
	// Mono8 render.
	tempBitmap := NewBitmap(w, h, ModeRGB8, false)
	tempSplash, err := New(tempBitmap, c.s.vectorAA)
	if err != nil || tempSplash == nil {
		return [6]float64{}, 0, 0, 0, 0, false
	}
	tempBitmap.Clear(Color{})
	tempSplash.SetFillPattern(NewSolidColor(Color{0xff, 0xff, 0xff}))
	tempSplash.SetStrokePattern(NewSolidColor(Color{0xff, 0xff, 0xff}))
	tempSplash.SetFillAlpha(1)
	tempSplash.SetStrokeAlpha(1)
	tempSplash.SetStrokeAdjust(false)
	tempSplash.SetMatrix([6]float64{1, 0, 0, 1, 0, 0})

	c.type3Temp = &type3TempState{
		origSplash: c.s,
		tempBitmap: tempBitmap,
		w:          w, h: h,
		blitX: blitX, blitY: blitY,
	}
	c.s = tempSplash

	// Temp CTM is composed directly in DEVICE (y-down) cell space, exactly like
	// Poppler's state->setCTM(a,b,c,d, -glyphX, -glyphY) (SplashOutputDev.cc
	// type3D1). The linear part y-row is sign-flipped from the y-up glyphCTM
	// (exact in IEEE), and the translation is the SMALL integer (-relX,-relY) =
	// Poppler's (-glyphX,-glyphY). The canvas flipY is bypassed while the temp
	// render is active (type3Temp != nil), so each path point evaluates as
	//   y_cell = fl(x*(-b) + y*(-d) + (-relY))
	// — bit-identical to SplashXPath::transform. The previous y-up composition
	// routed Y through the ~page-height flip (Cp - (g·L + T)), whose float
	// cancellation at magnitude ~1650 left a ~1e-13 residual that flipped one
	// AA subline at 45° cap edges (doc_027 'w' cell (11,13): 45 vs 59).
	if c.yDownBase {
		// Already y-down: keep the linear part, swap in the small cell offset.
		tempCTM = [6]float64{
			glyphCTM[0], glyphCTM[1], glyphCTM[2], glyphCTM[3],
			-float64(relX), -float64(relY),
		}
	} else {
		tempCTM = [6]float64{
			glyphCTM[0], -glyphCTM[1], glyphCTM[2], -glyphCTM[3],
			-float64(relX), -float64(relY),
		}
	}
	return tempCTM, w, h, blitX, blitY, true
}

// FinishType3TempBitmap mirrors Poppler endType3Char::drawType3Glyph: extract
// the rendered Mono8 coverage, restore the page splash, and blit the glyph at
// its device origin via fillGlyph2 (page splash's fill pattern = text color).
func (c *splashCanvas) FinishType3TempBitmap() {
	if c == nil || c.type3Temp == nil {
		return
	}
	ts := c.type3Temp
	c.type3Temp = nil
	pageSplash := ts.origSplash
	if pageSplash == nil {
		return
	}
	c.s = pageSplash
	tb := ts.tempBitmap
	if tb == nil {
		return
	}
	src := tb.Data()
	rowSize := tb.RowSize()
	srcW := tb.Width()
	srcH := tb.Height()
	if srcW <= 0 || srcH <= 0 || len(src) == 0 {
		return
	}
	bpp := bytesPerPixel(tb.Mode())
	data := make([]byte, ts.w*ts.h)
	copyW := srcW
	if copyW > ts.w {
		copyW = ts.w
	}
	copyH := srcH
	if copyH > ts.h {
		copyH = ts.h
	}
	// Extract per-pixel coverage from the red channel (byte 0 of each pixel).
	for yy := 0; yy < copyH; yy++ {
		for xx := 0; xx < copyW; xx++ {
			data[yy*ts.w+xx] = src[yy*rowSize+xx*bpp]
		}
	}
	glyph := &GlyphBitmap{X: 0, Y: 0, W: ts.w, H: ts.h, AA: true, Data: data}
	fillGlyph2(pageSplash, ts.blitX, ts.blitY, glyph)
}

// QuantizeType3GlyphOrigin mirrors Poppler's Type3 cache blit placement.
// SplashOutputDev::drawType3Glyph() calls Splash::fillGlyph(0,0), which floors
// the transformed glyph origin before blitting the cached glyph bitmap.
func (c *splashCanvas) QuantizeType3GlyphOrigin(x, y float64) (float64, float64) {
	if c.yDownBase {
		return math.Floor(x), math.Floor(y)
	}
	yDown := c.flipYOrigin() - y
	return math.Floor(x), c.flipYOrigin() - math.Floor(yDown)
}
