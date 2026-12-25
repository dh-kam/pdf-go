package splash

import (
	"math"
	"os"
	"sync"

	"github.com/dh-kam/pdf-go/internal/infrastructure/splash/xpath"
)

var splashImageEnableAlphaUnpremultiply = os.Getenv("PDF_SPLASH_IMAGE_ENABLE_ALPHA_UNPREMULTIPLY") == "1"

const (
	maxPooledImageScaleLineBytes = 1 << 20
	maxPooledImageScaleUint32s   = 1 << 20
	maxPooledImageScaleRuns      = 1 << 18
)

var imageScaleBufferPool = sync.Pool{
	New: func() any {
		return &imageScaleBuffers{}
	},
}

type imageScaleBuffers struct {
	line    []byte
	pix     []uint32
	xStarts []int
	xSteps  []int
}

func acquireImageScaleBuffers(lineLen, pixLen, runLen int) *imageScaleBuffers {
	b := imageScaleBufferPool.Get().(*imageScaleBuffers)
	if cap(b.line) < lineLen {
		b.line = make([]byte, lineLen)
	} else {
		b.line = b.line[:lineLen]
	}
	if cap(b.pix) < pixLen {
		b.pix = make([]uint32, pixLen)
	} else {
		b.pix = b.pix[:pixLen]
	}
	if cap(b.xStarts) < runLen {
		b.xStarts = make([]int, runLen)
	} else {
		b.xStarts = b.xStarts[:runLen]
	}
	if cap(b.xSteps) < runLen {
		b.xSteps = make([]int, runLen)
	} else {
		b.xSteps = b.xSteps[:runLen]
	}
	return b
}

func releaseImageScaleBuffers(b *imageScaleBuffers) {
	if b == nil {
		return
	}
	if cap(b.line) > maxPooledImageScaleLineBytes {
		b.line = nil
	} else {
		b.line = b.line[:0]
	}
	if cap(b.pix) > maxPooledImageScaleUint32s {
		b.pix = nil
	} else {
		b.pix = b.pix[:0]
	}
	if cap(b.xStarts) > maxPooledImageScaleRuns {
		b.xStarts = nil
	} else {
		b.xStarts = b.xStarts[:0]
	}
	if cap(b.xSteps) > maxPooledImageScaleRuns {
		b.xSteps = nil
	} else {
		b.xSteps = b.xSteps[:0]
	}
	imageScaleBufferPool.Put(b)
}

// imgCoordMungeLower mirrors imgCoordMungeLower (Splash.cc:108).
func imgCoordMungeLower(x float64) int { return Floor(x) }

// imgCoordMungeUpper mirrors imgCoordMungeUpper (Splash.cc:112).
func imgCoordMungeUpper(x float64) int { return Floor(x) + 1 }

// imgCoordMungeLowerC mirrors imgCoordMungeLowerC (Splash.cc:116).
func imgCoordMungeLowerC(x float64, glyphMode bool) int {
	if glyphMode {
		return Ceil(x+0.5) - 1
	}
	return Floor(x)
}

// imgCoordMungeUpperC mirrors imgCoordMungeUpperC (Splash.cc:120).
func imgCoordMungeUpperC(x float64, glyphMode bool) int {
	if glyphMode {
		return Ceil(x+0.5) - 1
	}
	return Floor(x) + 1
}

// isImageInterpolationRequired mirrors isImageInterpolationRequired (Splash.cc:3940).
func isImageInterpolationRequired(srcW, srcH, dstW, dstH int, interpolate bool) bool {
	return isImageInterpolationRequiredWithOptions(srcW, srcH, dstW, dstH, interpolate, false)
}

func isImageInterpolationRequiredWithOptions(srcW, srcH, dstW, dstH int, interpolate bool, disableRequired bool) bool {
	if interpolate || srcW == 0 || srcH == 0 {
		return true
	}
	if disableRequired {
		return false
	}
	if dstW/srcW >= 4 || dstH/srcH >= 4 {
		return false
	}
	return true
}

// nCompsForMode returns the bytes-per-pixel a row buffer must hold (Splash.cc:3506-3531).
func nCompsForMode(m ColorMode) int {
	switch m {
	case ModeMono8:
		return 1
	case ModeRGB8, ModeBGR8:
		return 3
	case ModeXBGR8, ModeCMYK8:
		return 4
	case ModeDeviceN8:
		return splashMaxColorComps
	}
	return 0
}

// DrawImageImpl rasterizes a sampled image (Splash.cc:3489).
func (s *Splash) DrawImageImpl(src ImageSource, w, h int, mat [6]float64, interpolate bool) error {
	return s.drawImageImpl(src, w, h, mat, interpolate, s.bitmap != nil && s.bitmap.alpha != nil)
}

func (s *Splash) drawImageImpl(src ImageSource, w, h int, mat [6]float64, interpolate bool, sourceAlpha bool) error {
	return s.drawImageImplWithPostTransformOptions(src, w, h, mat, interpolate, sourceAlpha, nil, imageDrawOptions{})
}

type postScaleRGBTransform func(r, g, b byte) (byte, byte, byte)

func (s *Splash) drawImageImplWithPostTransformOptions(
	src ImageSource,
	w, h int,
	mat [6]float64,
	interpolate bool,
	sourceAlpha bool,
	postTransform postScaleRGBTransform,
	options imageDrawOptions,
) error {
	if s.bitmap == nil || s.bitmap.data == nil {
		return ErrBadArg
	}
	nComps := nCompsForMode(s.bitmap.mode)
	if nComps == 0 {
		return ErrModeMismatch
	}
	if w <= 0 || h <= 0 {
		return ErrZeroImage
	}
	// singular-matrix check (Splash.cc:3541).
	det := mat[0]*mat[3] - mat[1]*mat[2]
	if math.Abs(det) < 1e-6 {
		return ErrSingularMatrix
	}

	minorAxisZero := mat[1] == 0 && mat[2] == 0
	axisAlignedScale := mat[0] > 0 && minorAxisZero && mat[3] != 0
	// Axis-aligned interpolated images can use the scale-only paths below
	// instead of buffering the full source image in the affine rasterizer.
	if interpolate && !axisAlignedScale {
		return s.arbitraryTransformImage(src, w, h, mat, interpolate, sourceAlpha, postTransform, options)
	}

	// scaling only (Splash.cc:3548).
	if mat[0] > 0 && minorAxisZero && mat[3] > 0 {
		x0 := imgCoordMungeLower(mat[4])
		y0 := imgCoordMungeLower(mat[5])
		x1 := imgCoordMungeUpper(mat[0] + mat[4])
		y1 := imgCoordMungeUpper(mat[3] + mat[5])
		if x0 == x1 {
			x1++
		}
		if y0 == y1 {
			y1++
		}
		dstW := x1 - x0
		dstH := y1 - y0
		forcePopplerScaleThenFlip := s.forceScaleThenFlip || options.forceScaleThenFlip
		if !forcePopplerScaleThenFlip && isIntegerAligned2xDownscaleNoFlip(mat, w, h) {
			dstW := w / 2
			dstH := h / 2
			x0 := int(math.Round(mat[4]))
			y0 := int(math.Round(mat[5]))
			clipRes := s.testRect(x0, y0, x0+dstW-1, y0+dstH-1)
			if clipRes == xpath.ClipAllOutside {
				return nil
			}
			return s.drawIntegerAligned2xDownscale(src, w, h, dstW, dstH, x0, y0, clipRes, sourceAlpha, postTransform)
		}
		clipRes := s.testRect(x0, y0, x1-1, y1-1)
		if clipRes == xpath.ClipAllOutside {
			return nil
		}
		if s.canDrawYdownXdownDirect(w, h, dstW, dstH, interpolate, sourceAlpha, postTransform, clipRes) {
			return s.drawYdownXdownDirect(src, w, h, dstW, dstH, x0, y0, clipRes, options.popplerFixedScaleAverage)
		}
		scaled, err := s.scaleImagePooledWithSourceAlphaOptions(src, w, h, dstW, dstH, interpolate, sourceAlpha, options)
		if err != nil {
			return err
		}
		defer releaseTransientGroupBitmap(scaled)
		s.applyPostScaleRGBTransform(scaled, postTransform)
		return s.blitImage(scaled, x0, y0, clipRes)
	}

	// scaling plus vertical flip (Splash.cc:3581).
	if mat[0] > 0 && minorAxisZero && mat[3] < 0 {
		x0 := imgCoordMungeLower(mat[4])
		y0 := imgCoordMungeLower(mat[3] + mat[5])
		x1 := imgCoordMungeUpper(mat[0] + mat[4])
		y1 := imgCoordMungeUpper(mat[5])
		if x0 == x1 {
			if mat[4]+mat[0]*0.5 < float64(x0) {
				x0--
			} else {
				x1++
			}
		}
		if y0 == y1 {
			if mat[5]+mat[1]*0.5 < float64(y0) {
				y0--
			} else {
				y1++
			}
		}
		dstW := x1 - x0
		dstH := y1 - y0
		forcePopplerScaleThenFlip := s.forceScaleThenFlip || options.forceScaleThenFlip
		// Integer-aligned 2× downscale fastpath (2026-04-27, Path A).
		// When both axes are exact 2× integer downscales at integer device
		// origins (e.g. 150 DPI on a 3.84pt page → 16-pixel image scaled to
		// 8 device pixels) the standard Bresenham 16→9 + vertFlipBitmap +
		// blit pipeline produces a 1-row vertical shift vs pdftoppm. The
		// reference (pdftoppm/legacy canvas) instead uses Poppler's
		// asymmetric grouping (canvas/image_canvas_image_fastpath.go:113
		// popplerSourceRange1D): j=0 alone, j=half alone, last 2 src rows
		// unused. Mirror that here for the integer-aligned 2× case to fix
		// 007-imagemagick at 150 DPI from 75% → ~100% similarity.
		if !forcePopplerScaleThenFlip && isIntegerAligned2xDownscale(mat, w, h) {
			dstW := w / 2
			dstH := h / 2
			x0 := int(math.Round(mat[4]))
			y0 := int(math.Round(mat[3] + mat[5]))
			clipRes := s.testRect(x0, y0, x0+dstW-1, y0+dstH-1)
			if clipRes == xpath.ClipAllOutside {
				return nil
			}
			return s.drawIntegerAligned2xDownscaleVFlip(src, w, h, dstW, dstH, x0, y0, clipRes, sourceAlpha, postTransform)
		}
		clipRes := s.testRect(x0, y0, x1-1, y1-1)
		if clipRes == xpath.ClipAllOutside {
			return nil
		}
		// Yup×Yup bilinear path: with the standard "closure-flip + scale + vertFlip"
		// pair the bilinear's last-row clamp lands on the wrong end of the dst
		// bitmap (the kernel iterates ySrc up to srcH-yStep with clamp, so the
		// END of the iteration is "stuck" on the last source row). After the
		// vertFlip that "stuck" row becomes the SECOND canvas row near the
		// origin, producing a 1-row vertical shift relative to pdftoppm and
		// image-canvas's drawAxisAlignedSplashBilinear (which iterates top-down
		// directly without the flip pair).
		//
		// Fix: when bilinear is selected, read source rows directly top-down
		// (ignore the closure's Y-flip by indexing srcH-1-row) and skip the
		// post-vertFlip — produces the same end-to-end orientation but with
		// the bilinear blend distributed top-to-bottom matching pdftoppm.
		// Memory bilinear_yflip_2026_04_27.
		if !forcePopplerScaleThenFlip && dstW >= w && dstH >= h &&
			isImageInterpolationRequiredWithOptions(w, h, dstW, dstH, interpolate, shouldDisableRequiredInterpolationForImage(options, w, h)) {
			topDownSrc := func(row int, color, alpha []byte) error {
				// Closure delivers row k as stdlib row (srcH-1-k); rewrap so
				// row k → stdlib row k (top-down).
				return src(h-1-row, color, alpha)
			}
			if s.canDrawYupXupBilinearDirect(w, h, dstW, dstH, sourceAlpha, postTransform, clipRes) {
				return s.drawYupXupBilinearDirect(topDownSrc, w, h, dstW, dstH, x0, y0, options)
			}
			scaled := acquireTransientGroupBitmap(dstW, dstH, s.bitmap.mode, sourceAlpha, true, true)
			if scaled.data == nil {
				return ErrZeroImage
			}
			defer releaseTransientGroupBitmap(scaled)
			if err := s.scaleImageYupXupBilinearWithOptions(topDownSrc, w, h, dstW, dstH, scaled, options); err != nil {
				return err
			}
			s.applyPostScaleRGBTransform(scaled, postTransform)
			return s.blitImage(scaled, x0, y0, clipRes)
		}
		if !forcePopplerScaleThenFlip && dstW >= w && dstH >= h {
			topDownSrc := func(row int, color, alpha []byte) error {
				return src(h-1-row, color, alpha)
			}
			if s.canDrawCenterMappedNearestDirect(w, h, dstW, dstH, sourceAlpha, options, clipRes) {
				return s.drawCenterMappedNearestDirect(topDownSrc, w, h, dstW, dstH, x0, y0, clipRes, postTransform)
			}
			if s.canDrawYupXupDirect(w, h, dstW, dstH, sourceAlpha, postTransform, clipRes, options) {
				return s.drawYupXupDirect(topDownSrc, w, h, dstW, dstH, x0, y0, clipRes)
			}
			scaled := acquireTransientGroupBitmap(dstW, dstH, s.bitmap.mode, sourceAlpha, true, true)
			if scaled.data == nil {
				return ErrZeroImage
			}
			defer releaseTransientGroupBitmap(scaled)
			if err := s.scaleImageYupXupWithOptions(topDownSrc, w, h, dstW, dstH, scaled, options); err != nil {
				return err
			}
			s.applyPostScaleRGBTransform(scaled, postTransform)
			return s.blitImage(scaled, x0, y0, clipRes)
		}
		// The backend ImageSource already presents regular PDF images in
		// top-down display order. For Y-down downscales, scaling that stream
		// directly matches Poppler's row grouping; scaling then vert-flipping
		// shifts high-resolution Flate images such as GeoTopo p31.
		disableTopDownDownscale := options.disableTopDownDownscale
		if !forcePopplerScaleThenFlip && (s.downscaleVFlipTopDown || (!sourceAlpha && !disableTopDownDownscale)) && dstW < w && dstH < h {
			topDownSrc := func(row int, color, alpha []byte) error {
				return src(h-1-row, color, alpha)
			}
			if s.canDrawYdownXdownDirect(w, h, dstW, dstH, interpolate, sourceAlpha, postTransform, clipRes) {
				return s.drawYdownXdownDirect(topDownSrc, w, h, dstW, dstH, x0, y0, clipRes, options.popplerFixedScaleAverage)
			}
			scaled := acquireTransientGroupBitmap(dstW, dstH, s.bitmap.mode, sourceAlpha, true, true)
			if scaled.data == nil {
				return ErrZeroImage
			}
			defer releaseTransientGroupBitmap(scaled)
			if err := s.scaleImageYdownXdown(topDownSrc, w, h, dstW, dstH, scaled, options.popplerFixedScaleAverage); err != nil {
				return err
			}
			s.applyPostScaleRGBTransform(scaled, postTransform)
			return s.blitImage(scaled, x0, y0, clipRes)
		}
		if s.canDrawYupXdownVFlipDirect(w, h, dstW, dstH, interpolate, sourceAlpha, postTransform, clipRes) {
			return s.drawYupXdownVFlipDirect(src, w, h, dstW, dstH, x0, y0, clipRes, options.popplerFixedScaleAverage)
		}
		if s.canDrawYdownXdownScaleThenVFlipDirect(w, h, dstW, dstH, interpolate, sourceAlpha, clipRes) {
			return s.drawYdownXdownScaleThenVFlipDirect(src, w, h, dstW, dstH, x0, y0, clipRes, options.popplerFixedScaleAverage, postTransform)
		}
		scaled, err := s.scaleImagePooledWithSourceAlphaOptions(src, w, h, dstW, dstH, interpolate, sourceAlpha, options)
		if err != nil {
			return err
		}
		defer releaseTransientGroupBitmap(scaled)
		s.applyPostScaleRGBTransform(scaled, postTransform)
		vertFlipBitmap(scaled, nComps)
		return s.blitImage(scaled, x0, y0, clipRes)
	}

	// general affine (Splash.cc:3623).
	return s.arbitraryTransformImage(src, w, h, mat, interpolate, sourceAlpha, postTransform, options)
}

// popplerRange1D mirrors canvas.popplerSourceRange1D
// (image_canvas_image_fastpath.go:113) — Poppler's asymmetric 2× downscale
// grouping. Returns [start, end) source indices for destination index j.
func popplerRange1D(j, dstDim, srcDim int) (int, int) {
	half := dstDim / 2
	switch {
	case j == 0:
		return 0, 1
	case j == half:
		return srcDim/2 - 1, srcDim / 2
	case j < half:
		s := 2*j - 1
		return s, s + 2
	default:
		s := srcDim/2 + 2*(j-half-1)
		return s, s + 2
	}
}

// testRect mirrors SplashClip::testRect (SplashClip.cc) — phase-3 callers
// use bitmap bounds when the clip is unset.
func (s *Splash) testRect(x0, y0, x1, y1 int) xpath.ClipResult {
	if clip, ok := s.state.clip.(*xpath.Clip); ok && clip != nil {
		return clip.TestRect(x0, y0, x1, y1)
	}
	if x1 < 0 || y1 < 0 || x0 >= s.bitmap.width || y0 >= s.bitmap.height {
		return xpath.ClipAllOutside
	}
	if x0 >= 0 && y0 >= 0 && x1 < s.bitmap.width && y1 < s.bitmap.height {
		return xpath.ClipAllInside
	}
	return xpath.ClipPartial
}

// scaleImage dispatches one of the 5 axis-aligned kernels (Splash.cc:3955).
func (s *Splash) scaleImage(src ImageSource, srcW, srcH, dstW, dstH int, interpolate bool) (*Bitmap, error) {
	return s.scaleImageWithSourceAlpha(src, srcW, srcH, dstW, dstH, interpolate, s.bitmap != nil && s.bitmap.alpha != nil)
}

func (s *Splash) scaleImageWithSourceAlpha(src ImageSource, srcW, srcH, dstW, dstH int, interpolate bool, sourceAlpha bool) (*Bitmap, error) {
	return s.scaleImageWithSourceAlphaOptions(src, srcW, srcH, dstW, dstH, interpolate, sourceAlpha, imageDrawOptions{})
}

func (s *Splash) scaleImageWithSourceAlphaOptions(src ImageSource, srcW, srcH, dstW, dstH int, interpolate bool, sourceAlpha bool, options imageDrawOptions) (*Bitmap, error) {
	dest := NewBitmap(dstW, dstH, s.bitmap.mode, sourceAlpha)
	if err := s.scaleImageInto(dest, src, srcW, srcH, dstW, dstH, interpolate, options); err != nil {
		return nil, err
	}
	return dest, nil
}

func (s *Splash) scaleImagePooledWithSourceAlphaOptions(src ImageSource, srcW, srcH, dstW, dstH int, interpolate bool, sourceAlpha bool, options imageDrawOptions) (*Bitmap, error) {
	dest := acquireTransientGroupBitmap(dstW, dstH, s.bitmap.mode, sourceAlpha, true, true)
	if err := s.scaleImageInto(dest, src, srcW, srcH, dstW, dstH, interpolate, options); err != nil {
		releaseTransientGroupBitmap(dest)
		return nil, err
	}
	return dest, nil
}

func (s *Splash) scaleImageInto(dest *Bitmap, src ImageSource, srcW, srcH, dstW, dstH int, interpolate bool, options imageDrawOptions) error {
	if dest == nil || dest.data == nil || srcW <= 0 || srcH <= 0 {
		return ErrZeroImage
	}
	var err error
	// Match Poppler's Splash::scaleImage dispatch (Splash.cc:3962-3977): a downscale
	// (scaledHeight < srcHeight) ALWAYS uses the box-average scaler regardless of the
	// interpolate flag; interpolate is consulted only in the pure-upscale case via
	// isImageInterpolationRequired. Routing interpolate=true downscales to bilinear
	// (the old leading `if interpolate` branch) diverges from Poppler.
	if dstH < srcH {
		if dstW < srcW {
			err = s.scaleImageYdownXdown(src, srcW, srcH, dstW, dstH, dest, options.popplerFixedScaleAverage)
		} else {
			err = s.scaleImageYdownXup(src, srcW, srcH, dstW, dstH, dest, options.popplerFixedScaleAverage)
		}
	} else {
		if dstW < srcW {
			err = s.scaleImageYupXdown(src, srcW, srcH, dstW, dstH, dest, options.popplerFixedScaleAverage)
		} else {
			if !options.tilingPattern && isImageInterpolationRequiredWithOptions(srcW, srcH, dstW, dstH, interpolate, shouldDisableRequiredInterpolationForImage(options, srcW, srcH)) {
				err = s.scaleImageYupXupBilinearWithOptions(src, srcW, srcH, dstW, dstH, dest, options)
			} else {
				err = s.scaleImageYupXupWithOptions(src, srcW, srcH, dstW, dstH, dest, options)
			}
		}
	}
	return err
}

func popplerScaleFixedDivisor(denom int) uint32 {
	if denom <= 0 {
		return 0
	}
	return uint32((1 << 23) / denom)
}

func popplerScaleFixedAverage(sum uint32, divisor uint32) uint32 {
	return (sum * divisor) >> 23
}

func splashScaleAverage(sum uint32, denom int, usePopplerFixed bool) uint32 {
	if denom <= 0 {
		return 0
	}
	// Always use Poppler's fixed-point averaging for consistency with C FreeType.
	// The old integer division (sum/denom) produces different results than
	// Poppler's (sum * ((1<<23)/denom)) >> 23 approach.
	return popplerScaleFixedAverage(sum, popplerScaleFixedDivisor(denom))
}

func shouldDisableRequiredInterpolationForImage(options imageDrawOptions, srcW, srcH int) bool {
	if !options.disableRequiredInterpolation {
		return false
	}
	// Thin image strips still match Poppler better through Splash's required
	// interpolation fallback; large explicit-nearest surfaces match sparse
	// overlay PDFs better when the explicit nearest request is honored.
	return srcW >= 300 && srcH >= 200
}

// readImageRow pulls one source row (color + optional alpha) (Splash.h:50-55).
func (s *Splash) readImageRow(src ImageSource, srcW int, color, alpha []byte, row int) error {
	_ = srcW
	if alpha != nil {
		return src(row, color, alpha)
	}
	return src(row, color, nil)
}
