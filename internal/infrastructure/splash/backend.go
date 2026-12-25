package splash

import (
	"image"
	"image/color"
	"math"
	"os"
	"strings"

	domaincanvas "github.com/dh-kam/pdf-go/internal/domain/canvas"
	"github.com/dh-kam/pdf-go/internal/domain/entity"
	"github.com/dh-kam/pdf-go/internal/domain/renderer"
	"github.com/dh-kam/pdf-go/internal/infrastructure/splash/xpath"
)

// splashCanvas adapts a *Splash to the domain/canvas.Canvas interface (Splash.h:82, 02_api_design.md §8).
type splashCanvas struct {
	s      *Splash
	path   *xpath.Path
	width  int
	height int
	curX   float64
	curY   float64
	hasCur bool
	// pageYOriginPx is the float page height in canvas pixels. The renderer
	// passes this so the splash backend can fold a Y-flip into the CTM —
	// PDF user space is bottom-up, but the splash bitmap is top-down. The
	// renderer's initial transform has tY=0 and expects the canvas to perform
	// the flip itself (image_canvas does this per-vertex; we fold it into the
	// CTM in Transform() so xpath.NewXPath emits already-flipped device coords).
	pageYOriginPx float64

	// yDownBase marks that the evaluator's CTMs are composed directly in
	// device (y-down) space — Poppler's GfxState upsideDown convention — so
	// every y-up→y-down conversion in this canvas (flipY, flipYMatrix uses,
	// pathYFlipMatrix, bbox unflips, glyph-origin quantisation) becomes the
	// identity. Composing y-up and flipping per point loses ~1e-13 at page
	// magnitude, which flips AA subcells on ROTATED geometry (map p2 airplane
	// clip span; doc_027 Type3 cells needed the same treatment locally).
	yDownBase bool

	// Text state — mirrors ImageCanvas.textPosition / inTextBlock and tracks
	// current font for ShowText (PDF 1.7 §9.4 text object operators).
	currentFont    entity.Font
	fontSize       float64
	textX          float64
	textY          float64
	inText         bool
	textUserSpace  bool
	textCTM        [6]float64
	textRenderMode int
	textClipPath   *xpath.Path
	// type3Depth is non-zero while the evaluator replays a Type3 CharProc.
	// Embedded images in that path match Poppler's rounded SplashBitmap Y
	// origin, while normal glyph text keeps the exact float page origin.
	type3Depth int
	// type3CacheDepth is non-zero for CharProcs that Poppler would draw through
	// its cached Type3 glyph bitmap path after a leading d1 operator.
	type3CacheDepth int
	// type3Temp, when non-nil, holds the page splash/bitmap swapped out while a
	// Type3 CharProc renders to a small glyph-relative Mono8 bitmap (mirrors
	// Poppler SplashOutputDev::type3D1 → endType3Char::drawType3Glyph). See
	// PrepareType3TempBitmap / FinishType3TempBitmap.
	type3Temp *type3TempState
	// pendingFillTilingPattern keeps the original PDF tiling pattern around for
	// Poppler's fallback path, where overlapping/gapped tiles are replayed as
	// vector content under the parent fill clip instead of sampled from a single
	// pre-rendered cell bitmap.
	pendingFillTilingPattern *entity.TilingPattern
	pendingFillTilingTint    Color
	// pendingFillShadingPattern preserves a shading pattern installed via scn
	// so Fill can mirror Poppler's doShadingPatternFill path for mesh shadings:
	// current path becomes a clip, then the shading-specific rasterizer runs.
	pendingFillShadingPattern *entity.ShadingPattern
	// tilingReplayDepth is non-zero while PatternType1 content is replayed as
	// vector operators into the parent canvas.
	tilingReplayDepth int

	// glyphCache memoises rasterized GlyphBitmaps keyed by font+glyph+size.
	// Splash::fillGlyph is hot in text-heavy pages; without this every Tj
	// rasterizes from scratch (Splash.cc:2603 callers in SplashOutputDev).
	glyphCache map[glyphCacheKey]glyphCacheEntry

	// glyphTransform mirrors ImageCanvas.glyphTransform — the linear part
	// [a,b,c,d] of the text rendering matrix (TRM = CTM × textMatrix). The
	// renderer's text positioning yields glyph origins in DEVICE pixels
	// (CurrentPosition returns trm[4],trm[5]) but RenderGlyph emits coords
	// at the PDF font-space size, so we must scale by gt[0]/gt[3] (and apply
	// any rotation/shear in gt[1]/gt[2]) when rasterising glyph paths.
	// Defaults to identity so unit tests that bypass the renderer continue
	// to work with the historical 1:1 mapping.
	glyphTransform [4]float64

	// annotationMask marks a generated annotation appearance mask. Poppler
	// paints highlight appearances into a transparent Form XObject, so the
	// alpha plane carries source coverage more faithfully than recovering it
	// from black-on-white RGB luminance.
	annotationMask        bool
	pooledBitmap          bool
	debugGT               bool
	useFTFastPath         bool
	pendingSoftMask       *Bitmap
	pendingSoftMaskClip   clipBoundsSnapshot
	pendingSoftMaskClipOK bool
	softMaskClipStack     []softMaskClipStackEntry
	lastFillPathForClip   *xpath.Path
}

type softMaskClipStackEntry struct {
	clip   clipBoundsSnapshot
	clipOK bool
}

// NewBackend returns a domain/canvas.Canvas backed by the Splash rasterizer (02_api_design.md §8).
//
// Hotfix #2: the bitmap is cleared to paper-white before returning so the
// renderer paints glyphs and fills onto a visible page (matching pdftoppm's
// behaviour) instead of leaving a transparent-black canvas where black ink
// would be invisible.
func NewBackend(width, height int) domaincanvas.Canvas {
	bm := acquireTransientGroupBitmap(width, height, ModeRGB8, true, false, false)
	sp, _ := newSplash(bm, true, true)
	// Match pdftoppm's SplashOutputDev::startPage which calls
	// splash->setStrokeAdjust(globalParams->getStrokeAdjust()) — strokeAdjust
	// is enabled by default in poppler builds, so pdftoppm snaps axis-aligned
	// rect/stroke edges to integer pixel boundaries (Splash.cc:1681,
	// SplashOutputDev.cc:startPage). Without this the splash backend produces
	// AA fringe along rect edges that pdftoppm does not.
	sp.SetStrokeAdjust(true)
	// The evaluator feeds path coordinates already flipped into Splash's Y-down
	// device space. Poppler builds stroke outlines before applying that mirrored
	// CTM, so compensate the stroke normal only for this canvas adapter.
	sp.SetMirrorStrokeNormals(os.Getenv("PDF_SPLASH_DISABLE_MIRROR_STROKE_NORMALS") == "")
	bm.ClearWithAlpha(paperColor(bm.Mode()), 0)
	return &splashCanvas{
		s:              sp,
		path:           xpath.NewPath(),
		width:          width,
		height:         height,
		glyphTransform: [4]float64{1, 0, 0, 1},
		pooledBitmap:   true,
		debugGT:        os.Getenv("SPLASH_DEBUG_GT") != "",
		useFTFastPath:  os.Getenv("SPLASH_DISABLE_FT_GLYPH") == "",
	}
}

func newAnnotationMaskBackend(width, height int) *splashCanvas {
	bm := acquireTransientGroupBitmap(width, height, ModeRGB8, true, false, false)
	sp, _ := newSplash(bm, true, true)
	sp.SetStrokeAdjust(true)
	sp.SetMirrorStrokeNormals(os.Getenv("PDF_SPLASH_DISABLE_MIRROR_STROKE_NORMALS") == "")
	bm.ClearWithAlpha(paperColor(bm.Mode()), 0)
	return &splashCanvas{
		s:              sp,
		path:           xpath.NewPath(),
		width:          width,
		height:         height,
		glyphTransform: [4]float64{1, 0, 0, 1},
		annotationMask: true,
		pooledBitmap:   true,
		debugGT:        os.Getenv("SPLASH_DEBUG_GT") != "",
		useFTFastPath:  os.Getenv("SPLASH_DISABLE_FT_GLYPH") == "",
	}
}

func usePopplerTransparentPageAlpha() bool {
	return true
}

// SetOpaquePaperBackground lets the renderer install the page paper without
// drawing an opaque rectangle. Poppler keeps paper in SplashOutputDev and
// composites it at endPage.
func (c *splashCanvas) SetOpaquePaperBackground(bg color.Color) {
	if c == nil || c.s == nil || c.s.bitmap == nil {
		return
	}
	paper, _ := convertColorAndAlpha(bg, c.s.bitmap.mode)
	c.s.bitmap.ClearWithAlpha(paper, 0)
}

// paperColor returns the paper-white pixel for the given Splash mode.
func paperColor(mode ColorMode) Color {
	switch mode {
	case ModeCMYK8:
		// 0,0,0,0 = white in CMYK (no ink).
		return Color{}
	case ModeDeviceN8:
		return Color{}
	default:
		// Mono8 / RGB8 / BGR8 / XBGR8 — fill all bytes with 0xFF for white.
		return Color{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	}
}

// convertColor maps a stdlib color.Color to a splash.Color packed for the
// active bitmap mode (Splash.cc:1601 fill-pattern install path).
func convertColor(col color.Color, mode ColorMode) Color {
	c, _ := convertColorAndAlpha(col, mode)
	return c
}

// convertColorAndAlpha splits Go's alpha-premultiplied color.Color contract into
// Poppler's separate source color and alpha channels.
func convertColorAndAlpha(col color.Color, mode ColorMode) (Color, float64) {
	if col == nil {
		return Color{}, 1
	}
	r16, g16, b16, a16 := col.RGBA()
	alpha := float64(a16) / 0xffff
	r8 := unpremultiplyColorComponent(r16, a16)
	g8 := unpremultiplyColorComponent(g16, a16)
	b8 := unpremultiplyColorComponent(b16, a16)
	switch mode {
	case ModeMono8:
		// ITU-R BT.709 luma — matches the SplashSolidColor mono path.
		y := (2126*uint32(r8) + 7152*uint32(g8) + 722*uint32(b8) + 5000) / 10000
		if y > 0xFF {
			y = 0xFF
		}
		return Color{byte(y)}, alpha
	case ModeBGR8:
		return Color{b8, g8, r8}, alpha
	case ModeXBGR8:
		return Color{b8, g8, r8, 0}, alpha
	case ModeCMYK8:
		// Naive CMYK conversion (corpus is RGB; this is a fallback).
		k := uint32(0xFF)
		if uint32(r8) < k {
			k = uint32(r8)
		}
		if uint32(g8) < k {
			k = uint32(g8)
		}
		if uint32(b8) < k {
			k = uint32(b8)
		}
		c := byte(0xFF - r8)
		m := byte(0xFF - g8)
		yC := byte(0xFF - b8)
		return Color{c, m, yC, byte(0xFF - k)}, alpha
	case ModeDeviceN8:
		// Phase 2 corpus has no DeviceN — fall back to RGB packing.
		return Color{r8, g8, b8}, alpha
	default: // ModeRGB8 (and ModeMono1 unused).
		return Color{r8, g8, b8}, alpha
	}
}

func unpremultiplyColorComponent(component, alpha uint32) byte {
	if alpha == 0 {
		return 0
	}
	v := (uint64(component)*0xff + uint64(alpha)/2) / uint64(alpha)
	if v > 0xff {
		return 0xff
	}
	return byte(v)
}

// Width returns the canvas width in pixels.
func (c *splashCanvas) Width() int { return c.width }

// Height returns the canvas height in pixels.
func (c *splashCanvas) Height() int { return c.height }

// Bounds returns the pixel rectangle of the canvas.
func (c *splashCanvas) Bounds() image.Rectangle {
	return image.Rect(0, 0, c.width, c.height)
}

func (c *splashCanvas) CurrentClipBBox() ([4]float64, bool) {
	if c == nil || c.s == nil {
		return [4]float64{}, false
	}
	xMin, yMin, xMax, yMax, ok := c.s.ensureClip().VectorEffectiveBounds()
	if !ok || xMax <= xMin || yMax <= yMin {
		return [4]float64{}, false
	}
	if c.yDownBase {
		return [4]float64{
			math.Floor(xMin),
			math.Floor(yMin),
			math.Ceil(xMax),
			math.Ceil(yMax),
		}, true
	}
	yOrigin := c.flipYOrigin()
	return [4]float64{
		math.Floor(xMin),
		yOrigin - math.Ceil(yMax),
		math.Ceil(xMax),
		yOrigin - math.Floor(yMin),
	}, true
}

// MoveTo appends a moveto to the in-progress path (SplashPath::moveTo, SplashPath.h:83).
// The evaluator hands us coordinates that have been multiplied through the
// CTM but with Y still in PDF (bottom-up) orientation; flipY converts them to
// the splash bitmap's top-down axis (matches image_canvas's `yOrigin-ty`
// per-vertex flip in image_canvas.go:3857/3870/3884-3886).
func (c *splashCanvas) MoveTo(x, y float64) {
	_ = c.path.MoveToDroppingEmptySubpath(x, c.flipY(y))
	c.curX, c.curY, c.hasCur = x, y, true
}

// LineTo appends a lineto to the in-progress path (SplashPath::lineTo, SplashPath.h:86).
func (c *splashCanvas) LineTo(x, y float64) {
	_ = c.path.LineTo(x, c.flipY(y))
	c.curX, c.curY, c.hasCur = x, y, true
}

// CurveTo appends a cubic Bezier to the in-progress path (SplashPath::curveTo, SplashPath.h:90).
func (c *splashCanvas) CurveTo(c1x, c1y, c2x, c2y, x, y float64) {
	_ = c.path.CurveTo(c1x, c.flipY(c1y), c2x, c.flipY(c2y), x, c.flipY(y))
	c.curX, c.curY, c.hasCur = x, y, true
}

// Rectangle appends a four-segment closed rectangle to the path (SplashPath::moveTo+lineTo+close).
func (c *splashCanvas) Rectangle(x, y, width, height float64) {
	y0 := c.flipY(y)
	y1 := c.flipY(y + height)
	_ = c.path.MoveTo(x, y0)
	_ = c.path.LineTo(x+width, y0)
	_ = c.path.LineTo(x+width, y1)
	_ = c.path.LineTo(x, y1)
	_ = c.path.Close(false)
}

// ClosePath closes the current subpath (SplashPath::close, SplashPath.h:95).
func (c *splashCanvas) ClosePath() {
	_ = c.path.Close(false)
}

// Fill rasterizes the accumulated path with the fill pattern (Splash::fill, Splash.cc:2362).
func (c *splashCanvas) Fill() {
	c.fill(false)
}

// FillEvenOdd rasterizes the accumulated path with the even-odd rule.
func (c *splashCanvas) FillEvenOdd() {
	c.fill(true)
}

func (c *splashCanvas) resetCurrentPath() {
	if c.path != nil {
		c.path.Reset()
	} else {
		c.path = xpath.NewPath()
	}
	c.hasCur = false
}

func (c *splashCanvas) fill(evenOdd bool) {
	if c.fillPendingShadingPattern(evenOdd) {
		c.resetCurrentPath()
		return
	}
	if c.fillPendingTilingPatternPoppler(evenOdd) {
		c.resetCurrentPath()
		return
	}
	if c.fillPendingTilingPatternByTileReplay(evenOdd) {
		c.resetCurrentPath()
		return
	}

	fillPath := c.path
	// Poppler renders cacheable d1 Type3 CharProcs into a temporary Splash
	// bitmap (SplashOutputDev::type3D1 → drawType3Glyph → Splash::fillGlyph)
	// whose fresh SplashState has strokeAdjust=false. By contrast, d0 (and
	// uncached d1) CharProcs draw directly on the page Splash with the page's
	// strokeAdjust intact (SplashOutputDev::type3D0). Only disable strokeAdjust
	// for cacheable Type3 glyph replays.
	savedStrokeAdjust := c.s.state.strokeAdjust
	if c.inType3TempBitmap() || (c.inType3Glyph() && c.inType3GlyphCache()) {
		c.s.state.strokeAdjust = false
	}
	// While rendering the Type3 CharProc to the temp bitmap, force a solid white
	// coverage pattern (Poppler SplashOutputDev::type3D1 sets the temp splash's
	// pattern to a solid so the Mono8 pixel carries pure scan coverage, ignoring
	// the page text color). The evaluator's color-sync re-installs the text
	// color on c.s during the CharProc; without this the temp fill renders
	// black-on-black and captures no coverage.
	if c.inType3TempBitmap() {
		c.s.SetFillPattern(type3TempCoveragePattern)
		c.s.SetFillAlpha(1)
	}
	_ = c.s.Fill(fillPath, evenOdd)
	c.s.state.strokeAdjust = savedStrokeAdjust
	c.paintType3GlyphCacheRectFringe(fillPath)
	c.rememberLastFillPathForClip(fillPath)
	c.resetCurrentPath()
}

// Stroke rasterizes the accumulated path with the stroke pattern (Splash::stroke, Splash.cc:1810).
func (c *splashCanvas) Stroke() {
	strokePath, strokeMatrix := c.popplerStrokePathAndMatrix()
	savedMatrix := c.s.state.matrix
	savedMirrorStrokeNormals := c.s.mirrorStrokeNormals
	savedStrokeAdjust := c.s.state.strokeAdjust
	c.s.SetMatrix(strokeMatrix)
	c.s.SetMirrorStrokeNormals(false)
	// As with fills (see fill()), cacheable d1 Type3 CharProcs render on a
	// fresh temp Splash with strokeAdjust=false, while d0 / uncached d1
	// CharProcs keep the page Splash's strokeAdjust setting.
	if c.inType3TempBitmap() || (c.inType3Glyph() && c.inType3GlyphCache()) {
		c.s.SetStrokeAdjust(false)
	}
	_ = c.s.Stroke(strokePath)
	c.s.SetMirrorStrokeNormals(savedMirrorStrokeNormals)
	c.s.SetStrokeAdjust(savedStrokeAdjust)
	c.s.SetMatrix(savedMatrix)
	c.resetCurrentPath()
}

// FillPathWithCTM rasterizes raw PDF user-space path coordinates with the full
// PDF CTM inside Splash, matching SplashOutputDev::convertPath + Splash::fill.
func (c *splashCanvas) FillPathWithCTM(elements []renderer.PathElement, ctm [6]float64, evenOdd bool) {
	raw := rendererPathElementsToXPathPooled(elements)
	defer xpath.ReleasePath(raw)
	c.fillXPathWithCTM(raw, ctm, evenOdd)
}

// FillPathObjectWithCTM avoids materializing []renderer.PathElement interface
// wrappers when the evaluator passes its compact *renderer.Path directly.
func (c *splashCanvas) FillPathObjectWithCTM(path *renderer.Path, ctm [6]float64, evenOdd bool) {
	raw := rendererPathObjectToXPathPooled(path)
	defer xpath.ReleasePath(raw)
	c.fillXPathWithCTM(raw, ctm, evenOdd)
}

func (c *splashCanvas) fillXPathWithCTM(raw *xpath.Path, ctm [6]float64, evenOdd bool) {
	fillPath, releaseFiltered := popplerDropOpenSinglePointSubpathsPooled(raw)
	if releaseFiltered {
		defer xpath.ReleasePath(fillPath)
	}
	if fillPath == nil || fillPath.IsEmpty() {
		c.resetCurrentPath()
		return
	}

	fillMatrix := c.deviceMatrixForCTM(ctm)
	savedMatrix := c.s.state.matrix
	savedStrokeAdjust := c.s.state.strokeAdjust
	c.s.SetMatrix(fillMatrix)
	if c.inType3TempBitmap() || (c.inType3Glyph() && c.inType3GlyphCache()) {
		c.s.state.strokeAdjust = false
	}
	if c.inType3TempBitmap() {
		c.s.SetFillPattern(type3TempCoveragePattern)
		c.s.SetFillAlpha(1)
	}
	_ = c.s.Fill(fillPath, evenOdd)
	c.s.state.strokeAdjust = savedStrokeAdjust
	c.s.SetMatrix(savedMatrix)
	c.resetCurrentPath()
}

// StrokePathWithCTM rasterizes raw PDF user-space path coordinates with the full
// PDF CTM inside Splash, matching SplashOutputDev::convertPath + Splash::stroke.
func (c *splashCanvas) StrokePathWithCTM(elements []renderer.PathElement, ctm [6]float64, lineWidth float64, dash []float64, phase float64) {
	raw := rendererPathElementsToXPathPooled(elements)
	defer xpath.ReleasePath(raw)
	c.strokeXPathWithCTM(raw, ctm, lineWidth, dash, phase)
}

// StrokePathObjectWithCTM avoids materializing []renderer.PathElement interface
// wrappers when the evaluator passes its compact *renderer.Path directly.
func (c *splashCanvas) StrokePathObjectWithCTM(path *renderer.Path, ctm [6]float64, lineWidth float64, dash []float64, phase float64) {
	raw := rendererPathObjectToXPathPooled(path)
	defer xpath.ReleasePath(raw)
	c.strokeXPathWithCTM(raw, ctm, lineWidth, dash, phase)
}

func (c *splashCanvas) strokeXPathWithCTM(raw *xpath.Path, ctm [6]float64, lineWidth float64, dash []float64, phase float64) {
	strokePath, releaseFiltered := popplerDropOpenSinglePointSubpathsPooled(raw)
	if releaseFiltered {
		defer xpath.ReleasePath(strokePath)
	}
	if strokePath == nil || strokePath.IsEmpty() {
		c.resetCurrentPath()
		return
	}

	strokeMatrix := c.deviceMatrixForCTM(ctm)
	savedMatrix := c.s.state.matrix
	savedLineWidth := c.s.state.lineWidth
	var savedDash []float64
	if len(c.s.state.lineDash) > 0 {
		savedDash = append([]float64(nil), c.s.state.lineDash...)
	}
	savedDashPhase := c.s.state.lineDashPhase
	savedMirrorStrokeNormals := c.s.mirrorStrokeNormals
	savedStrokeAdjust := c.s.state.strokeAdjust

	c.s.SetMatrix(strokeMatrix)
	c.s.SetLineWidth(lineWidth)
	c.s.SetLineDash(dash, phase)
	c.s.SetMirrorStrokeNormals(false)
	// As with fills (see fill()), cacheable d1 Type3 CharProcs render on a
	// fresh temp Splash with strokeAdjust=false, while d0 / uncached d1
	// CharProcs keep the page Splash's strokeAdjust setting.
	if c.inType3TempBitmap() || (c.inType3Glyph() && c.inType3GlyphCache()) {
		c.s.SetStrokeAdjust(false)
	}
	_ = c.s.Stroke(strokePath)

	c.s.SetMirrorStrokeNormals(savedMirrorStrokeNormals)
	c.s.SetStrokeAdjust(savedStrokeAdjust)
	c.s.SetLineDash(savedDash, savedDashPhase)
	c.s.SetLineWidth(savedLineWidth)
	c.s.SetMatrix(savedMatrix)
	c.resetCurrentPath()
}

func rendererPathElementsToXPathPooled(elements []renderer.PathElement) *xpath.Path {
	out := xpath.AcquirePathWithCapacity(len(elements) * 2)
	for _, elem := range elements {
		switch el := elem.(type) {
		case *renderer.MoveTo:
			_ = out.MoveToDroppingEmptySubpath(el.X, el.Y)
		case *renderer.LineTo:
			_ = out.LineTo(el.X, el.Y)
		case *renderer.CurveTo:
			_ = out.CurveTo(el.X1, el.Y1, el.X2, el.Y2, el.X, el.Y)
		case *renderer.Close:
			_ = out.Close(false)
		}
	}
	return out
}

func rendererPathObjectToXPathPooled(path *renderer.Path) *xpath.Path {
	if path == nil {
		return xpath.AcquirePathWithCapacity(0)
	}
	out := xpath.AcquirePathWithCapacity(path.PointCapacityHint())
	count := path.ElementCount()
	for i := 0; i < count; i++ {
		typ, x1, y1, x2, y2, x, y, ok := path.ElementAt(i)
		if !ok {
			continue
		}
		switch typ {
		case renderer.PathMoveTo:
			_ = out.MoveToDroppingEmptySubpath(x, y)
		case renderer.PathLineTo:
			_ = out.LineTo(x, y)
		case renderer.PathCurveTo:
			_ = out.CurveTo(x1, y1, x2, y2, x, y)
		case renderer.PathClose:
			_ = out.Close(false)
		}
	}
	return out
}

func (c *splashCanvas) popplerStrokePathAndMatrix() (*xpath.Path, [6]float64) {
	if c == nil {
		return xpath.NewPath(), [6]float64{1, 0, 0, 1, 0, 0}
	}
	matrix := c.pathYFlipMatrix()
	if c.path == nil {
		return xpath.NewPath(), matrix
	}
	strokePath := popplerDropOpenSinglePointSubpaths(c.path)
	if c.strokePathHasDeviceAlignedButtCapPlaneForPath(strokePath) {
		return strokePath.Clone(), [6]float64{1, 0, 0, 1, 0, 0}
	}
	// The evaluator already applies the PDF CTM and backend.MoveTo/LineTo then
	// flips Y into Splash bitmap space. Poppler keeps the path pre-flip and
	// applies the Y-down CTM in SplashXPath, after makeStrokePath has built the
	// outline. Undo the eager flip for stroke geometry, then pass the same flip
	// as Splash's matrix so stroke-adjust and AA scanning still see device coords.
	return strokePath.Transformed(matrix), matrix
}

func (c *splashCanvas) strokePathHasDeviceAlignedButtCapPlane() bool {
	if c == nil {
		return false
	}
	return c.strokePathHasDeviceAlignedButtCapPlaneForPath(c.path)
}

func (c *splashCanvas) strokePathHasDeviceAlignedButtCapPlaneForPath(path *xpath.Path) bool {
	if c == nil || c.s == nil || c.s.state == nil || path == nil {
		return false
	}
	if !c.s.state.strokeAdjust ||
		c.s.state.lineCap != int(LineCapButt) ||
		len(c.s.state.lineDash) != 0 ||
		c.s.state.lineWidth <= 0 {
		return false
	}
	if path.Length() != 2 {
		return false
	}
	p0, f0 := path.Point(0)
	p1, f1 := path.Point(1)
	if f0&pathFlagFirst == 0 ||
		f1&pathFlagLast == 0 ||
		f0&pathFlagClosed != 0 ||
		f1&pathFlagClosed != 0 {
		return false
	}
	const axisEpsilon = 1e-9
	if math.Abs(p1.X-p0.X) <= axisEpsilon {
		return strokePathIsLongOnePointVerticalGridLine(p0, p1, c.s.state.lineWidth)
	}
	if math.Abs(p1.Y-p0.Y) <= axisEpsilon {
		return false
	}
	return false
}

func hasOpenSinglePointSubpath(path *xpath.Path) bool {
	if path == nil || path.IsEmpty() {
		return false
	}
	n := path.Length()
	for i := 0; i < n; i++ {
		_, flag := path.Point(i)
		if flag&pathFlagFirst != 0 && flag&pathFlagLast != 0 && flag&pathFlagClosed == 0 {
			return true
		}
	}
	return false
}

func popplerDropOpenSinglePointSubpathsPooled(path *xpath.Path) (*xpath.Path, bool) {
	if path == nil || path.IsEmpty() || !hasOpenSinglePointSubpath(path) {
		return path, false
	}
	out := xpath.AcquirePathWithCapacity(path.Length())
	filterOpenSinglePointSubpathsInto(out, path)
	return out, true
}

func popplerDropOpenSinglePointSubpaths(path *xpath.Path) *xpath.Path {
	if path == nil || path.IsEmpty() {
		return xpath.NewPath()
	}
	if !hasOpenSinglePointSubpath(path) {
		return path
	}
	out := xpath.NewPath()
	filterOpenSinglePointSubpathsInto(out, path)
	return out
}

func filterOpenSinglePointSubpathsInto(out, path *xpath.Path) {
	n := path.Length()
	for start := 0; start < n; {
		end := start
		for end < n {
			_, flag := path.Point(end)
			if flag&pathFlagLast != 0 {
				break
			}
			end++
		}
		if end >= n {
			end = n - 1
		}

		_, firstFlag := path.Point(start)
		_, lastFlag := path.Point(end)
		isOpenSinglePoint := start == end &&
			firstFlag&pathFlagFirst != 0 &&
			lastFlag&pathFlagLast != 0 &&
			firstFlag&pathFlagClosed == 0 &&
			lastFlag&pathFlagClosed == 0
		if isOpenSinglePoint {
			start = end + 1
			continue
		}
		appendPopplerStrokeSubpath(out, path, start, end)
		start = end + 1
	}
}

func appendPopplerStrokeSubpath(out, path *xpath.Path, start, end int) {
	if out == nil || path == nil || start > end {
		return
	}
	first, firstFlag := path.Point(start)
	_ = out.MoveToDroppingEmptySubpath(first.X, first.Y)
	for i := start + 1; i <= end; {
		pt, flag := path.Point(i)
		if flag&pathFlagCurve != 0 && i+2 <= end {
			ctrl2, _ := path.Point(i + 1)
			endPt, _ := path.Point(i + 2)
			_ = out.CurveTo(pt.X, pt.Y, ctrl2.X, ctrl2.Y, endPt.X, endPt.Y)
			i += 3
			continue
		}
		_ = out.LineTo(pt.X, pt.Y)
		i++
	}
	_, lastFlag := path.Point(end)
	if firstFlag&pathFlagClosed != 0 || lastFlag&pathFlagClosed != 0 {
		_ = out.Close(false)
	}
}

func strokePathIsLongOnePointVerticalGridLine(p0, p1 xpath.PathPoint, lineWidth float64) bool {
	const (
		onePointAt150DPI = 150.0 / 72.0
		widthEpsilon     = 0.01
		minGridLength    = 32.0
	)
	if math.Abs(lineWidth-onePointAt150DPI) > widthEpsilon {
		return false
	}
	if math.Abs(p1.Y-p0.Y) <= minGridLength {
		return false
	}
	return strokeCapPlaneAlreadyHalfPixel(p0.Y) ||
		strokeCapPlaneAlreadyHalfPixel(p1.Y)
}

// Clip intersects the clip with the current path, non-zero rule (Splash::clipToPath, Splash.cc:1704).
func (c *splashCanvas) Clip() {
	c.intersectCurrentPathVectorClipBounds()
	c.prepareClipPathYFloorSnap()
	_ = c.s.ClipToPath(c.path, false)
	c.resetCurrentPath()
}

// EoClip intersects the clip with the current path, even-odd rule (Splash::clipToPath, Splash.cc:1704).
func (c *splashCanvas) EoClip() {
	c.intersectCurrentPathVectorClipBounds()
	c.prepareClipPathYFloorSnap()
	_ = c.s.ClipToPath(c.path, true)
	c.resetCurrentPath()
}

func (c *splashCanvas) rememberLastFillPathForClip(path *xpath.Path) {
	if c == nil || path == nil || path.IsEmpty() {
		c.clearLastFillPathForClip()
		return
	}
	c.lastFillPathForClip = path.Clone()
}

func (c *splashCanvas) clearLastFillPathForClip() {
	if c != nil {
		c.lastFillPathForClip = nil
	}
}

func (c *splashCanvas) prepareClipPathYFloorSnap() {
	if c == nil || c.s == nil {
		return
	}
	if pathsMatchForFillClipScannerPhase(c.lastFillPathForClip, c.path) {
		c.s.disableNextClipScannerYFloorSnap()
	}
	c.clearLastFillPathForClip()
}

func pathsMatchForFillClipScannerPhase(a, b *xpath.Path) bool {
	if a == nil || b == nil || a.IsEmpty() || b.IsEmpty() {
		return false
	}
	n := a.Length()
	if n != b.Length() {
		return false
	}
	const eps = 1e-9
	strictMatch := true
	for i := 0; i < n; i++ {
		ap, af := a.Point(i)
		bp, bf := b.Point(i)
		if af != bf {
			strictMatch = false
			break
		}
		if math.Abs(ap.X-bp.X) > eps || math.Abs(ap.Y-bp.Y) > eps {
			strictMatch = false
			break
		}
	}
	if strictMatch {
		return true
	}
	const maxCyclicFillClipPathPoints = 64
	if n > maxCyclicFillClipPathPoints {
		return false
	}
	return closedSingleSubpathMatchesCyclic(a, b, eps)
}

func closedSingleSubpathMatchesCyclic(a, b *xpath.Path, eps float64) bool {
	aLen, ok := closedSingleSubpathUniqueLen(a, eps)
	if !ok {
		return false
	}
	bLen, ok := closedSingleSubpathUniqueLen(b, eps)
	if !ok || aLen != bLen {
		return false
	}
	for offset := 0; offset < aLen; offset++ {
		if !pathPointsNear(a, offset, b, 0, eps) {
			continue
		}
		matches := true
		for i := 0; i < aLen; i++ {
			ai := (offset + i) % aLen
			if !pathPointsNear(a, ai, b, i, eps) || pathCurveFlag(a, ai) != pathCurveFlag(b, i) {
				matches = false
				break
			}
		}
		if matches {
			return true
		}
	}
	return false
}

func closedSingleSubpathUniqueLen(path *xpath.Path, eps float64) (int, bool) {
	if path == nil || path.Length() < 4 {
		return 0, false
	}
	n := path.Length()
	_, firstFlag := path.Point(0)
	_, lastFlag := path.Point(n - 1)
	if firstFlag&pathFlagFirst == 0 ||
		firstFlag&pathFlagClosed == 0 ||
		lastFlag&pathFlagLast == 0 ||
		lastFlag&pathFlagClosed == 0 {
		return 0, false
	}
	for i := 1; i < n-1; i++ {
		_, flag := path.Point(i)
		if flag&(pathFlagFirst|pathFlagLast|pathFlagClosed) != 0 {
			return 0, false
		}
	}
	if !pathPointsNear(path, 0, path, n-1, eps) {
		return 0, false
	}
	return n - 1, true
}

func pathPointsNear(a *xpath.Path, ai int, b *xpath.Path, bi int, eps float64) bool {
	ap, _ := a.Point(ai)
	bp, _ := b.Point(bi)
	return math.Abs(ap.X-bp.X) <= eps && math.Abs(ap.Y-bp.Y) <= eps
}

func pathCurveFlag(path *xpath.Path, i int) bool {
	_, flag := path.Point(i)
	return flag&pathFlagCurve != 0
}

func (c *splashCanvas) intersectCurrentPathVectorClipBounds() {
	if c == nil || c.s == nil || c.path == nil || c.path.Length() == 0 {
		return
	}
	c.intersectPathVectorClipBounds(c.path)
}

func (c *splashCanvas) intersectPathVectorClipBounds(path *xpath.Path) {
	if c == nil || c.s == nil || path == nil || path.Length() == 0 {
		return
	}
	pt, _ := path.Point(0)
	xMin, xMax := pt.X, pt.X
	yMin, yMax := pt.Y, pt.Y
	for i := 1; i < path.Length(); i++ {
		pt, _ = path.Point(i)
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
	c.s.ensureClip().IntersectVectorBounds(xMin, yMin, xMax, yMax)
}

func (c *splashCanvas) Save() { c.s.SaveState() }

// Restore pops the graphics state (Splash::restoreState, Splash.cc:1746).
func (c *splashCanvas) Restore() { _ = c.s.RestoreState() }

// Transform replaces the CTM (Splash::setMatrix, Splash.cc:1551). The CTM is
// only consulted by image rendering; path/fill/stroke ops receive device-space
// coordinates from the evaluator (already multiplied by graphics.transform),
// so for the splash backend the matrix passed in is effectively the residual
// nonlinear part needed by image fast paths and we forward it as-is.
func (c *splashCanvas) Transform(matrix [6]float64) { c.s.SetMatrix(matrix) }

// SetPageYOriginPx records the float page height in canvas pixels. Mirrors
// the same hook image_canvas exposes — the concurrent renderer calls this
// before evaluating page contents so the path methods below can flip
// PDF-bottom-up coords into the splash bitmap's top-down axis.
func (c *splashCanvas) SetPageYOriginPx(yOrigin float64) {
	c.pageYOriginPx = yOrigin
}

// flipY converts an evaluator-space Y (device pixel space, but with Y still
// pointing up because the renderer's initial CTM does not flip Y — see
// concurrent_renderer.go default branch tY=0) into splash-bitmap Y.
// deviceMatrixForCTM converts an evaluator CTM into the Splash device matrix.
// Normally that means baking the y-up→y-down page flip (flipYMatrix); during a
// Type3 temp-bitmap render the evaluator's CTM is already composed in y-down
// cell space (PrepareType3TempBitmap), so it passes through unchanged —
// flipping again would send Y back to page magnitude (samsung: glyph dot
// subpaths drawn via FillPathWithCTM landed outside the temp cell).
func (c *splashCanvas) deviceMatrixForCTM(ctm [6]float64) [6]float64 {
	if c.yDownBase || c.type3Temp != nil {
		return ctm
	}
	return flipYMatrix(ctm, c.flipYOrigin())
}

func (c *splashCanvas) flipY(y float64) float64 {
	// Type3 temp-bitmap renders compose their CTM directly in device (y-down)
	// cell space (PrepareType3TempBitmap), so the y-up→y-down flip must be a
	// no-op: flipping through the page height reintroduces the ~1e-13 float
	// cancellation the temp render exists to eliminate. yDownBase generalises
	// the same rule to the whole page.
	if c.yDownBase || c.type3Temp != nil {
		return y
	}
	if c.pageYOriginPx > 0 {
		return c.pageYOriginPx - y
	}
	return float64(c.height) - y
}

// SetYDownBase marks the evaluator CTMs as composed in y-down device space.
func (c *splashCanvas) SetYDownBase(on bool) { c.yDownBase = on }

// YDownBase reports whether CTMs are composed in y-down device space.
func (c *splashCanvas) YDownBase() bool { return c.yDownBase }

var graySolidColorsRGB8 = func() [256]SolidColor {
	var table [256]SolidColor
	for i := 0; i < 256; i++ {
		v := byte(i)
		table[i] = SolidColor{c: Color{v, v, v}}
	}
	return table
}()

func solidPatternForColor(sc Color, mode ColorMode, existing Pattern) Pattern {
	if existingSolid, ok := existing.(*SolidColor); ok && existingSolid != nil && existingSolid.c == sc {
		return existingSolid
	}
	if mode == ModeRGB8 && sc[0] == sc[1] && sc[1] == sc[2] && sc[3] == 0 && sc[4] == 0 && sc[5] == 0 && sc[6] == 0 && sc[7] == 0 {
		return &graySolidColorsRGB8[sc[0]]
	}
	return NewSolidColor(sc)
}

// SetFillColor installs a SolidColor fill pattern from a stdlib color.Color
// (Splash::setFillPattern, Splash.cc:1601). Hotfix #2 wired this away from
// the Phase 0 stub: without it the renderer's `canvas.SetFillColor(black)`
// left state.fillPattern==nil and Fill emitted zero bytes.
func (c *splashCanvas) SetFillColor(col color.Color) {
	if c.s == nil || c.s.bitmap == nil {
		return
	}
	if c.setColorSkipsType3Temp() {
		return
	}
	c.pendingFillTilingPattern = nil
	c.pendingFillTilingTint = Color{}
	c.pendingFillShadingPattern = nil
	mode := c.s.bitmap.Mode()
	sc, alpha := convertColorAndAlpha(col, mode)
	c.s.SetFillPattern(solidPatternForColor(sc, mode, c.s.state.fillPattern))
	c.s.SetFillAlpha(alpha)
}

// setColorSkipsType3Temp: a d1 Type3 CharProc "shall not specify any colour"
// (PDF 9.6.5). The temp cell renders pure coverage with the white pattern
// installed by PrepareType3TempBitmap; the text colour applies once at the
// blit. Poppler's temp splash keeps white because no colour ops fire during
// the cell render — go's evaluator re-syncs the PAGE colour before each fill,
// which would scale the coverage by the text grey (samsung: 232/255).
func (c *splashCanvas) setColorSkipsType3Temp() bool {
	return c.type3Temp != nil
}

// SetStrokeColor installs a SolidColor stroke pattern from a stdlib
// color.Color (Splash::setStrokePattern, Splash.cc:1595). Mirror of
// SetFillColor — see Hotfix #2 notes there.
func (c *splashCanvas) SetStrokeColor(col color.Color) {
	if c.s == nil || c.s.bitmap == nil {
		return
	}
	if c.setColorSkipsType3Temp() {
		return
	}
	mode := c.s.bitmap.Mode()
	sc, alpha := convertColorAndAlpha(col, mode)
	c.s.SetStrokePattern(solidPatternForColor(sc, mode, c.s.state.strokePattern))
	c.s.SetStrokeAlpha(alpha)
}

// SetFillAlpha updates Splash fill opacity when ExtGState /ca changes without
// a new color operator.
func (c *splashCanvas) SetFillAlpha(alpha float64) {
	if c == nil || c.s == nil {
		return
	}
	c.s.SetFillAlpha(alpha)
}

// SetStrokeAlpha updates Splash stroke opacity when ExtGState /CA changes
// without a new color operator.
func (c *splashCanvas) SetStrokeAlpha(alpha float64) {
	if c == nil || c.s == nil {
		return
	}
	c.s.SetStrokeAlpha(alpha)
}

// SetColorTransfer forwards Poppler transfer lookup tables into Splash.
func (c *splashCanvas) SetColorTransfer(red, green, blue, gray [256]uint8, active bool) {
	if c == nil || c.s == nil {
		return
	}
	if !active {
		c.s.ResetTransfer()
		return
	}
	c.s.SetTransfer(red, green, blue, gray)
}

// SetLineWidth forwards to Splash (Splash.cc:1626).
func (c *splashCanvas) SetLineWidth(width float64) { c.s.SetLineWidth(width) }

// SetLineCap forwards to Splash (Splash.cc:1644).
func (c *splashCanvas) SetLineCap(cap int) { c.s.SetLineCap(cap) }

// SetLineJoin forwards to Splash (Splash.cc:1650).
func (c *splashCanvas) SetLineJoin(join int) { c.s.SetLineJoin(join) }

// SetMiterLimit forwards to Splash (Splash.cc:1632).
func (c *splashCanvas) SetMiterLimit(limit float64) { c.s.SetMiterLimit(limit) }

// SetDashPattern forwards to Splash (Splash.cc:1656).
func (c *splashCanvas) SetDashPattern(dash []float64, phase float64) { c.s.SetLineDash(dash, phase) }

// SetBlendMode maps a PDF blend mode name onto the Splash blend function.
func (c *splashCanvas) SetBlendMode(name string) {
	if c == nil || c.s == nil {
		return
	}
	switch strings.TrimPrefix(strings.TrimSpace(name), "/") {
	case "", "Normal", "Compatible":
		c.s.SetBlendFunc(nil)
	case "Multiply":
		c.s.SetBlendFunc(BlendMultiply)
	case "Screen":
		c.s.SetBlendFunc(BlendScreen)
	case "Overlay":
		c.s.SetBlendFunc(BlendOverlay)
	case "Darken":
		c.s.SetBlendFunc(BlendDarken)
	case "Lighten":
		c.s.SetBlendFunc(BlendLighten)
	case "ColorDodge":
		c.s.SetBlendFunc(BlendColorDodge)
	case "ColorBurn":
		c.s.SetBlendFunc(BlendColorBurn)
	case "HardLight":
		c.s.SetBlendFunc(BlendHardLight)
	case "SoftLight":
		c.s.SetBlendFunc(BlendSoftLight)
	case "Difference":
		c.s.SetBlendFunc(BlendDifference)
	case "Exclusion":
		c.s.SetBlendFunc(BlendExclusion)
	case "Hue":
		c.s.SetBlendFunc(BlendHue)
	case "Saturation":
		c.s.SetBlendFunc(BlendSaturation)
	case "Color":
		c.s.SetBlendFunc(BlendColor)
	case "Luminosity":
		c.s.SetBlendFunc(BlendLuminosity)
	}
}

func (c *splashCanvas) canvasYOrigin() float64 {
	if c != nil && c.pageYOriginPx > 0 {
		return c.pageYOriginPx
	}
	if c != nil {
		return float64(c.height)
	}
	return 0
}
