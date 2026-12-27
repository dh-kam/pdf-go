package splash

import (
	"image"
	"image/color"

	domainimage "github.com/dh-kam/pdf-go/internal/domain/image"
)

// DrawImage routes a stdlib image.Image into Splash::drawImage (Splash.cc:4090).
//
// The image is streamed row-by-row through an ImageSource closure into
// DrawImageImpl. The placement matrix is built so that source space [0,1]² maps
// to splash device space, composing three transforms (P4 image-pipeline fix
// 2026-04-27 — see memory image_pipeline_ctm_2026_04_27):
//
//  1. unitMat = [width, 0, 0, height, x, y] — places the image rectangle within
//     the source-space rect emitted by the evaluator (it uses (0,0,1,1) so the
//     evaluator's CTM owns the entire placement; the (x,y,w,h) parameters are
//     here for direct callers that bypass the evaluator).
//  2. canvasCTM = c.s.state.matrix — the imageCTM the evaluator stored via the
//     wrapping Save / Transform(imageCTM) / Restore around DrawImage in
//     image_rendering.go:740. Without composing this in, the image renders at
//     1×1 device pixel because the unitMat alone is identity.
//  3. Y-flip (a, -b, c, -d, e, yOrigin - f) — the canvasCTM is in PDF Y-up
//     device-pixel space; splash bitmap is Y-down. Folding the flip into the
//     matrix lets DrawImageImpl pick the mat[3]<0 vertical-flip kernel
//     (Splash.cc:3581) without a separate transpose pass.
func (c *splashCanvas) DrawImage(img image.Image, x, y, width, height float64, interpolate bool) error {
	// Poppler's regular SplashOutputDev::drawImage passes srcAlpha=false.
	// PDF alpha is handled by SMask/Mask-specific paths instead of borrowing the
	// destination bitmap alpha channel.
	if !c.inType3Glyph() {
		return c.drawImageWithPopplerContract(img, x, y, width, height, interpolate, false)
	}
	return c.drawImage(img, x, y, width, height, interpolate, false)
}

// DrawImageWithSourceAlpha mirrors Poppler's drawMaskedImage source-alpha path:
// color samples and the explicit mask alpha are delivered together to Splash.
func (c *splashCanvas) DrawImageWithSourceAlpha(img image.Image, x, y, width, height float64, interpolate bool) error {
	if !c.inType3Glyph() {
		return c.drawImageWithPopplerContract(img, x, y, width, height, interpolate, true)
	}
	return c.drawImage(img, x, y, width, height, interpolate, true)
}

// DrawImageMask paints a 1-bit image mask with the current fill color/pattern,
// matching SplashOutputDev::drawImageMask's use of Splash::fillImageMask.
func (c *splashCanvas) DrawImageMask(mask domainimage.ImageMask, x, y, width, height float64) error {
	if mask == nil || mask.Image() == nil || c.s == nil || c.s.bitmap == nil {
		return nil
	}
	maskImg := mask.Image()
	bounds := maskImg.Bounds()
	srcW, srcH := bounds.Dx(), bounds.Dy()
	if srcW <= 0 || srcH <= 0 {
		return nil
	}

	grayMask, isGrayMask := maskImg.(*image.Gray)
	alphaMask, isAlphaMask := maskImg.(*image.Alpha)
	inverted := mask.IsInverted()
	src := func(row int, dst []byte) error {
		if row < 0 || row >= srcH {
			return nil
		}
		// Splash::fillImageMask / scaleMask* (Splash.cc:3111-3354) expects 0 or 1
		// per source pixel (it multiplies accumulated counts by 255).
		srcY := bounds.Min.Y + row
		if isGrayMask && srcY >= grayMask.Rect.Min.Y && srcY < grayMask.Rect.Max.Y &&
			bounds.Min.X >= grayMask.Rect.Min.X && bounds.Min.X+srcW <= grayMask.Rect.Max.X {
			off := grayMask.PixOffset(bounds.Min.X, srcY)
			rowPix := grayMask.Pix[off : off+srcW]
			for col, v := range rowPix {
				if inverted {
					v = 255 - v
				}
				if v >= 128 {
					dst[col] = 1
				} else {
					dst[col] = 0
				}
			}
			return nil
		}
		if isAlphaMask && srcY >= alphaMask.Rect.Min.Y && srcY < alphaMask.Rect.Max.Y &&
			bounds.Min.X >= alphaMask.Rect.Min.X && bounds.Min.X+srcW <= alphaMask.Rect.Max.X {
			off := alphaMask.PixOffset(bounds.Min.X, srcY)
			rowPix := alphaMask.Pix[off : off+srcW]
			for col, v := range rowPix {
				if inverted {
					v = 255 - v
				}
				if v >= 128 {
					dst[col] = 1
				} else {
					dst[col] = 0
				}
			}
			return nil
		}
		for col := 0; col < srcW; col++ {
			v := color.GrayModel.Convert(maskImg.At(bounds.Min.X+col, srcY)).(color.Gray).Y
			if inverted {
				v = 255 - v
			}
			if v >= 128 {
				dst[col] = 1
			} else {
				dst[col] = 0
			}
		}
		return nil
	}

	unitMat := [6]float64{width, 0, 0, height, x, y}
	composed := composeMatrix(c.s.state.matrix, unitMat)
	mat := c.imageDrawMatrixForRegularImage(composed)
	if c.inType3Glyph() {
		mat = c.imageDrawMatrix(composed)
	}
	return c.s.FillImageMask(src, srcW, srcH, mat, c.inType3Glyph())
}

func (c *splashCanvas) drawImage(
	img image.Image,
	x, y, width, height float64,
	interpolate bool,
	sourceAlpha bool,
) error {
	if img == nil || c.s == nil || c.s.bitmap == nil {
		return nil
	}
	bounds := img.Bounds()
	srcW, srcH := bounds.Dx(), bounds.Dy()
	if srcW <= 0 || srcH <= 0 {
		return nil
	}
	mode := c.s.bitmap.Mode()
	nComps := nCompsForMode(mode)
	if nComps == 0 {
		return ErrModeMismatch
	}

	flipSourceY := !c.inType3Glyph()
	src := func(row int, colorLine, alphaLine []byte) error {
		if row < 0 || row >= srcH {
			return nil
		}
		// PDF image space has origin at bottom-left (Y-up); stdlib image.Image
		// has row 0 at the top. Mirror image_canvas's flippedImage{} wrapper
		// (image_canvas_image_fastpath.go:710) so the (0,1)² source mapping
		// matches the evaluator's CTM convention. Without this the smile.png
		// from 007-imagemagick lands upside-down on the splash bitmap.
		srcY := bounds.Min.Y + row
		if flipSourceY {
			srcY = bounds.Min.Y + (srcH - 1 - row)
		}
		fillSplashImageRow(img, bounds.Min.X, srcY, srcW, mode, sourceAlpha, colorLine, alphaLine)
		return nil
	}

	// Compose unit mat → canvasCTM → Y-flip into the single image-to-device
	// matrix expected by DrawImageImpl.
	unitMat := [6]float64{width, 0, 0, height, x, y}
	canvasCTM := c.s.state.matrix
	composed := composeMatrix(canvasCTM, unitMat)
	mat := c.imageDrawMatrix(composed)
	return c.s.drawImageImpl(src, srcW, srcH, mat, interpolate, sourceAlpha)
}

func (c *splashCanvas) drawImageWithPopplerContract(
	img image.Image,
	x, y, width, height float64,
	interpolate bool,
	sourceAlpha bool,
) error {
	if img == nil || c.s == nil || c.s.bitmap == nil {
		return nil
	}
	bounds := img.Bounds()
	srcW, srcH := bounds.Dx(), bounds.Dy()
	if srcW <= 0 || srcH <= 0 {
		return nil
	}
	mode := c.s.bitmap.Mode()
	nComps := nCompsForMode(mode)
	if nComps == 0 {
		return ErrModeMismatch
	}
	postScaleICCRGB := c.popplerPostScaleICCRGB(img, mode, sourceAlpha)

	src := func(row int, colorLine, alphaLine []byte) error {
		if row < 0 || row >= srcH {
			return nil
		}
		srcY := bounds.Min.Y + row
		fillSplashImageRow(img, bounds.Min.X, srcY, srcW, mode, sourceAlpha, colorLine, alphaLine)
		return nil
	}

	unitMat := [6]float64{width, 0, 0, height, x, y}
	composed := composeMatrix(c.s.state.matrix, unitMat)
	mat := c.imageDrawMatrixForRegularImage(composed)
	return c.s.drawImageImplWithPostTransformOptions(src, srcW, srcH, mat, interpolate, sourceAlpha, postScaleICCRGB, imageDrawOptions{})
}

type popplerPostScaleICCRGBImage interface {
	PopplerPostScaleICCRGB(r, g, b byte) (byte, byte, byte)
}

func (c *splashCanvas) popplerPostScaleICCRGB(img image.Image, mode ColorMode, sourceAlpha bool) postScaleRGBTransform {
	if c == nil ||
		c.s == nil ||
		c.s.state == nil ||
		c.s.state.softMask != nil ||
		sourceAlpha ||
		c.inType3Glyph() {
		return nil
	}
	switch mode {
	case ModeRGB8, ModeBGR8, ModeXBGR8:
	default:
		return nil
	}
	provider, ok := img.(popplerPostScaleICCRGBImage)
	if !ok || provider == nil {
		return nil
	}
	return provider.PopplerPostScaleICCRGB
}

// DrawImageWithSoftMaskPhaseSamplerAndEdgeMode mirrors
// SplashOutputDev::drawSoftMaskedImage: render the SMask into a page-sized
// Mono8 bitmap, install it as Splash's soft mask, then draw the source image.
func (c *splashCanvas) DrawImageWithSoftMaskPhaseSamplerAndEdgeMode(
	img image.Image,
	mask domainimage.ImageMask,
	x, y, width, height float64,
	interpolate bool,
	sampler string,
	phaseX, phaseY float64,
	edgeMode string,
) error {
	return c.DrawImageWithSoftMaskAndMaskInterpolate(
		img, mask, x, y, width, height, interpolate, interpolate, sampler, phaseX, phaseY, edgeMode,
	)
}

// DrawImageWithSoftMaskAndMaskInterpolate mirrors Poppler's
// SplashOutputDev::drawSoftMaskedImage, including the mask image's independent
// Interpolate flag.
func (c *splashCanvas) DrawImageWithSoftMaskAndMaskInterpolate(
	img image.Image,
	mask domainimage.ImageMask,
	x, y, width, height float64,
	interpolate bool,
	maskInterpolate bool,
	_ string,
	_, _ float64,
	_ string,
) error {
	if img == nil || mask == nil || mask.Image() == nil || c.s == nil || c.s.bitmap == nil {
		return c.DrawImage(img, x, y, width, height, interpolate)
	}

	maskImg := mask.Image()
	maskBounds := maskImg.Bounds()
	maskW, maskH := maskBounds.Dx(), maskBounds.Dy()
	if maskW <= 0 || maskH <= 0 {
		return c.DrawImage(img, x, y, width, height, interpolate)
	}
	maskBitmap := NewBitmap(c.width, c.height, ModeMono8, false)
	if maskBitmap == nil || maskBitmap.data == nil {
		return ErrBadArg
	}
	maskSplash, err := New(maskBitmap, c.s.vectorAA)
	if err != nil {
		return err
	}
	maskSplash.downscaleVFlipTopDown = true
	maskSplash.forceScaleThenFlip = false
	maskBitmap.Clear(Color{})

	usePopplerContract := !c.inType3Glyph()
	flipSourceY := !c.inType3Glyph()
	if usePopplerContract {
		flipSourceY = false
	}
	maskSrc := func(row int, colorLine, _ []byte) error {
		if row < 0 || row >= maskH {
			return nil
		}
		srcY := maskBounds.Min.Y + row
		if flipSourceY {
			srcY = maskBounds.Min.Y + (maskH - 1 - row)
		}
		for col := 0; col < maskW; col++ {
			gray := color.GrayModel.Convert(maskImg.At(maskBounds.Min.X+col, srcY)).(color.Gray).Y
			if mask.IsInverted() {
				gray = 0xFF - gray
			}
			colorLine[col] = gray
		}
		return nil
	}

	unitMat := [6]float64{width, 0, 0, height, x, y}
	composed := composeMatrix(c.s.state.matrix, unitMat)
	mat := c.imageDrawMatrix(composed)
	if usePopplerContract {
		mat = c.imageDrawMatrixForRegularImage(composed)
	}
	if err := maskSplash.DrawImageImpl(maskSrc, maskW, maskH, mat, maskInterpolate); err != nil {
		return err
	}

	prevSoftMask := c.s.captureSoftMaskState()
	prevDownscaleVFlipTopDown := c.s.downscaleVFlipTopDown
	prevForceScaleThenFlip := c.s.forceScaleThenFlip
	c.s.SetSoftMask(maskBitmap)
	c.s.downscaleVFlipTopDown = true
	c.s.forceScaleThenFlip = false
	defer c.s.restoreSoftMaskState(prevSoftMask)
	defer func() {
		c.s.downscaleVFlipTopDown = prevDownscaleVFlipTopDown
		c.s.forceScaleThenFlip = prevForceScaleThenFlip
	}()
	if usePopplerContract {
		return c.drawImageWithPopplerContract(img, x, y, width, height, interpolate, false)
	}
	return c.drawImage(img, x, y, width, height, interpolate, false)
}

func sampleImageRGBA8(img image.Image, x, y int, sourceAlpha bool) (byte, byte, byte, byte) {
	switch im := img.(type) {
	case *image.RGBA:
		if !(image.Point{X: x, Y: y}.In(im.Rect)) {
			return 0, 0, 0, 0
		}
		off := im.PixOffset(x, y)
		r8, g8, b8, a8 := im.Pix[off], im.Pix[off+1], im.Pix[off+2], im.Pix[off+3]
		if sourceAlpha && a8 != 0 && a8 != 0xFF {
			r8 = unpremultiplyByte(r8, a8)
			g8 = unpremultiplyByte(g8, a8)
			b8 = unpremultiplyByte(b8, a8)
		}
		return r8, g8, b8, a8
	case *image.NRGBA:
		if !(image.Point{X: x, Y: y}.In(im.Rect)) {
			return 0, 0, 0, 0
		}
		off := im.PixOffset(x, y)
		r8, g8, b8, a8 := im.Pix[off], im.Pix[off+1], im.Pix[off+2], im.Pix[off+3]
		if sourceAlpha || a8 == 0xFF {
			return r8, g8, b8, a8
		}
		if a8 == 0 {
			return 0, 0, 0, 0
		}
		a16 := uint32(a8) * 0x101
		r8 = byte(((uint32(r8) * 0x101 * a16) / 0xffff) >> 8)
		g8 = byte(((uint32(g8) * 0x101 * a16) / 0xffff) >> 8)
		b8 = byte(((uint32(b8) * 0x101 * a16) / 0xffff) >> 8)
		return r8, g8, b8, a8
	case *image.Gray:
		if !(image.Point{X: x, Y: y}.In(im.Rect)) {
			return 0, 0, 0, 0xFF
		}
		v := im.Pix[im.PixOffset(x, y)]
		return v, v, v, 0xFF
	case *image.NRGBA64:
		if sourceAlpha && (image.Point{X: x, Y: y}.In(im.Rect)) {
			off := im.PixOffset(x, y)
			return im.Pix[off], im.Pix[off+2], im.Pix[off+4], im.Pix[off+6]
		}
	case *image.RGBA64:
		if !(image.Point{X: x, Y: y}.In(im.Rect)) {
			return 0, 0, 0, 0
		}
		off := im.PixOffset(x, y)
		r8, g8, b8, a8 := im.Pix[off], im.Pix[off+2], im.Pix[off+4], im.Pix[off+6]
		if sourceAlpha && a8 != 0 && a8 != 0xFF {
			r8 = unpremultiplyByte(r8, a8)
			g8 = unpremultiplyByte(g8, a8)
			b8 = unpremultiplyByte(b8, a8)
		}
		return r8, g8, b8, a8
	case *image.YCbCr:
		if !(image.Point{X: x, Y: y}.In(im.Rect)) {
			return 0, 0, 0, 0xFF
		}
		yi := im.YOffset(x, y)
		ci := im.COffset(x, y)
		r8, g8, b8 := color.YCbCrToRGB(im.Y[yi], im.Cb[ci], im.Cr[ci])
		return r8, g8, b8, 0xFF
	}

	r16, g16, b16, a16 := img.At(x, y).RGBA()
	r8 := byte(r16 >> 8)
	g8 := byte(g16 >> 8)
	b8 := byte(b16 >> 8)
	a8 := byte(a16 >> 8)
	if sourceAlpha && a8 != 0 && a8 != 0xFF {
		r8 = unpremultiplyByte(r8, a8)
		g8 = unpremultiplyByte(g8, a8)
		b8 = unpremultiplyByte(b8, a8)
	}
	return r8, g8, b8, a8
}

func writeSplashPixel(mode ColorMode, colorLine []byte, col int, r8, g8, b8 byte) {
	switch mode {
	case ModeMono8:
		y := (2126*uint32(r8) + 7152*uint32(g8) + 722*uint32(b8) + 5000) / 10000
		if y > 0xFF {
			y = 0xFF
		}
		colorLine[col] = byte(y)
	case ModeBGR8:
		off := col * 3
		colorLine[off+0] = b8
		colorLine[off+1] = g8
		colorLine[off+2] = r8
	case ModeXBGR8:
		off := col * 4
		colorLine[off+0] = b8
		colorLine[off+1] = g8
		colorLine[off+2] = r8
		colorLine[off+3] = 0
	case ModeCMYK8:
		k := r8
		if g8 < k {
			k = g8
		}
		if b8 < k {
			k = b8
		}
		off := col * 4
		colorLine[off+0] = 0xFF - r8
		colorLine[off+1] = 0xFF - g8
		colorLine[off+2] = 0xFF - b8
		colorLine[off+3] = 0xFF - k
	default: // ModeRGB8 (and DeviceN8 fallback)
		off := col * 3
		colorLine[off+0] = r8
		colorLine[off+1] = g8
		colorLine[off+2] = b8
	}
}

type splashRGB8DataProvider interface {
	RGB8Data() ([]byte, int)
}

type splashRGB8RowProvider interface {
	RGB8Row(y int, dst []byte) bool
}

func fillSplashImageRow(img image.Image, minX, srcY, srcW int, mode ColorMode, sourceAlpha bool, colorLine, alphaLine []byte) {
	if srcW <= 0 {
		return
	}
	if dp, ok := img.(splashRGB8DataProvider); ok {
		bounds := img.Bounds()
		pix, stride := dp.RGB8Data()
		if srcY >= bounds.Min.Y && srcY < bounds.Max.Y && minX >= bounds.Min.X && minX+srcW <= bounds.Max.X && stride >= bounds.Dx()*3 {
			off := (srcY-bounds.Min.Y)*stride + (minX-bounds.Min.X)*3
			if off >= 0 && off+srcW*3 <= len(pix) {
				if mode == ModeRGB8 {
					copy(colorLine[:srcW*3], pix[off:off+srcW*3])
				} else {
					row := pix[off : off+srcW*3]
					for col := 0; col < srcW; col++ {
						si := col * 3
						writeSplashPixel(mode, colorLine, col, row[si], row[si+1], row[si+2])
					}
				}
				if alphaLine != nil {
					for col := 0; col < srcW; col++ {
						alphaLine[col] = 0xFF
					}
				}
				return
			}
		}
	}
	if rp, ok := img.(splashRGB8RowProvider); ok {
		bounds := img.Bounds()
		if mode == ModeRGB8 && minX == bounds.Min.X && srcW == bounds.Dx() && srcY >= bounds.Min.Y && srcY < bounds.Max.Y {
			if rp.RGB8Row(srcY, colorLine[:srcW*3]) {
				if alphaLine != nil {
					for col := 0; col < srcW; col++ {
						alphaLine[col] = 0xFF
					}
				}
				return
			}
		}
	}
	switch im := img.(type) {
	case *image.RGBA:
		if srcY >= im.Rect.Min.Y && srcY < im.Rect.Max.Y && minX >= im.Rect.Min.X && minX+srcW <= im.Rect.Max.X {
			off := im.PixOffset(minX, srcY)
			pix := im.Pix[off : off+srcW*4]
			_ = pix[srcW*4-1]
			if mode == ModeRGB8 {
				_ = colorLine[srcW*3-1]
				if alphaLine != nil {
					_ = alphaLine[srcW-1]
				}
				si, di := 0, 0
				for col := 0; col < srcW; col++ {
					r8, g8, b8, a8 := pix[si], pix[si+1], pix[si+2], pix[si+3]
					if a8 != 0xFF && a8 != 0 {
						r8 = unpremultiplyByte(r8, a8)
						g8 = unpremultiplyByte(g8, a8)
						b8 = unpremultiplyByte(b8, a8)
					}
					colorLine[di] = r8
					colorLine[di+1] = g8
					colorLine[di+2] = b8
					if alphaLine != nil {
						alphaLine[col] = a8
					}
					si += 4
					di += 3
				}
				return
			}
			for col := 0; col < srcW; col++ {
				si := col * 4
				r8, g8, b8, a8 := pix[si], pix[si+1], pix[si+2], pix[si+3]
				if a8 != 0xFF && a8 != 0 {
					r8 = unpremultiplyByte(r8, a8)
					g8 = unpremultiplyByte(g8, a8)
					b8 = unpremultiplyByte(b8, a8)
				}
				writeSplashPixel(mode, colorLine, col, r8, g8, b8)
				if alphaLine != nil {
					alphaLine[col] = a8
				}
			}
			return
		}
	case *image.NRGBA:
		if srcY >= im.Rect.Min.Y && srcY < im.Rect.Max.Y && minX >= im.Rect.Min.X && minX+srcW <= im.Rect.Max.X {
			off := im.PixOffset(minX, srcY)
			pix := im.Pix[off : off+srcW*4]
			_ = pix[srcW*4-1]
			for col := 0; col < srcW; col++ {
				si := col * 4
				r8, g8, b8, a8 := pix[si], pix[si+1], pix[si+2], pix[si+3]
				if !sourceAlpha && a8 != 0xFF {
					if a8 == 0 {
						r8, g8, b8 = 0, 0, 0
					} else {
						a16 := uint32(a8) * 0x101
						r8 = unpremultiplyByte(byte(((uint32(r8)*0x101*a16)/0xffff)>>8), a8)
						g8 = unpremultiplyByte(byte(((uint32(g8)*0x101*a16)/0xffff)>>8), a8)
						b8 = unpremultiplyByte(byte(((uint32(b8)*0x101*a16)/0xffff)>>8), a8)
					}
				}
				writeSplashPixel(mode, colorLine, col, r8, g8, b8)
				if alphaLine != nil {
					alphaLine[col] = a8
				}
			}
			return
		}
	case *image.Gray:
		if srcY >= im.Rect.Min.Y && srcY < im.Rect.Max.Y && minX >= im.Rect.Min.X && minX+srcW <= im.Rect.Max.X {
			off := im.PixOffset(minX, srcY)
			pix := im.Pix[off : off+srcW]
			_ = pix[srcW-1]
			if mode == ModeRGB8 {
				_ = colorLine[srcW*3-1]
				di := 0
				for col := 0; col < srcW; col++ {
					v := pix[col]
					colorLine[di] = v
					colorLine[di+1] = v
					colorLine[di+2] = v
					di += 3
				}
				if alphaLine != nil {
					for col := 0; col < srcW; col++ {
						alphaLine[col] = 0xFF
					}
				}
				return
			}
			for col := 0; col < srcW; col++ {
				v := pix[col]
				writeSplashPixel(mode, colorLine, col, v, v, v)
				if alphaLine != nil {
					alphaLine[col] = 0xFF
				}
			}
			return
		}
	case *image.YCbCr:
		if srcY >= im.Rect.Min.Y && srcY < im.Rect.Max.Y && minX >= im.Rect.Min.X && minX+srcW <= im.Rect.Max.X {
			yOffBase := im.YOffset(minX, srcY)
			if mode == ModeRGB8 {
				_ = colorLine[srcW*3-1]
				di := 0
				for col := 0; col < srcW; col++ {
					ci := im.COffset(minX+col, srcY)
					r8, g8, b8 := color.YCbCrToRGB(im.Y[yOffBase+col], im.Cb[ci], im.Cr[ci])
					colorLine[di] = r8
					colorLine[di+1] = g8
					colorLine[di+2] = b8
					di += 3
				}
				if alphaLine != nil {
					for col := 0; col < srcW; col++ {
						alphaLine[col] = 0xFF
					}
				}
				return
			}
			for col := 0; col < srcW; col++ {
				ci := im.COffset(minX+col, srcY)
				r8, g8, b8 := color.YCbCrToRGB(im.Y[yOffBase+col], im.Cb[ci], im.Cr[ci])
				writeSplashPixel(mode, colorLine, col, r8, g8, b8)
				if alphaLine != nil {
					alphaLine[col] = 0xFF
				}
			}
			return
		}
	}

	for col := 0; col < srcW; col++ {
		r8, g8, b8, a8 := sampleImageRGBA8(img, minX+col, srcY, sourceAlpha)
		if !sourceAlpha && a8 != 0 && a8 != 0xFF {
			r8 = unpremultiplyByte(r8, a8)
			g8 = unpremultiplyByte(g8, a8)
			b8 = unpremultiplyByte(b8, a8)
		}
		writeSplashPixel(mode, colorLine, col, r8, g8, b8)
		if alphaLine != nil {
			alphaLine[col] = a8
		}
	}
}

// composeMatrix returns the column-major composition outer ∘ inner — i.e. the
// transform that applies inner first, then outer (PDF column-vector convention,
// Splash.cc:1539 SplashMatrixMultiply).
func composeMatrix(outer, inner [6]float64) [6]float64 {
	return [6]float64{
		outer[0]*inner[0] + outer[2]*inner[1],
		outer[1]*inner[0] + outer[3]*inner[1],
		outer[0]*inner[2] + outer[2]*inner[3],
		outer[1]*inner[2] + outer[3]*inner[3],
		outer[0]*inner[4] + outer[2]*inner[5] + outer[4],
		outer[1]*inner[4] + outer[3]*inner[5] + outer[5],
	}
}

// flipYMatrix folds [1, 0, 0, -1, 0, yOrigin] into the LEFT side of m, so the
// composed matrix maps PDF Y-up device-pixel space to splash Y-down bitmap
// pixels in one step (mirrors the per-vertex flipY done in MoveTo/LineTo).
func flipYMatrix(m [6]float64, yOrigin float64) [6]float64 {
	return [6]float64{m[0], -m[1], m[2], -m[3], m[4], yOrigin - m[5]}
}

func splashTransformPoint(m [6]float64, x, y float64) (float64, float64) {
	return m[0]*x + m[2]*y + m[4], m[1]*x + m[3]*y + m[5]
}

func (c *splashCanvas) pathYFlipMatrix() [6]float64 {
	if c.yDownBase {
		return [6]float64{1, 0, 0, 1, 0, 0}
	}
	return [6]float64{1, 0, 0, -1, 0, c.flipYOrigin()}
}

func popplerImageMatrixFromCTM(ctm [6]float64) [6]float64 {
	return [6]float64{
		ctm[0],
		ctm[1],
		-ctm[2],
		-ctm[3],
		ctm[2] + ctm[4],
		ctm[3] + ctm[5],
	}
}

func (c *splashCanvas) imageDrawMatrixForRegularImage(composed [6]float64) [6]float64 {
	if c.yDownBase {
		return popplerImageMatrixFromCTM(composed)
	}
	return popplerImageMatrixFromCTM(flipYMatrix(composed, c.flipYOrigin()))
}

func (c *splashCanvas) imageDrawMatrix(composed [6]float64) [6]float64 {
	if c.yDownBase {
		if c.inType3Glyph() {
			return popplerImageMatrixFromCTM(composed)
		}
		return composed
	}
	if c.inType3Glyph() {
		// Poppler evaluates Type3 CharProcs with a device-space CTM, then
		// SplashOutputDev::drawSoftMaskedImage converts that CTM to a Splash
		// image matrix with [a b -c -d c+e d+f]. Our evaluator keeps CTMs Y-up,
		// so first convert to Poppler's Y-down CTM with the exact page origin.
		return popplerImageMatrixFromCTM(flipYMatrix(composed, c.flipYOrigin()))
	}
	return flipYMatrix(composed, c.flipYOrigin())
}

func (c *splashCanvas) inType3Glyph() bool {
	return c.type3Depth > 0
}

func (c *splashCanvas) inType3GlyphCache() bool {
	return c.type3CacheDepth > 0
}

// flipYOrigin returns the float page Y origin used to convert PDF Y-up coords
// to splash Y-down — preferring the renderer-supplied float origin over the
// integer canvas height (mirrors flipY()).
func (c *splashCanvas) flipYOrigin() float64 {
	if c.pageYOriginPx > 0 {
		return c.pageYOriginPx
	}
	return float64(c.height)
}

func (c *splashCanvas) imageFlipYOrigin() float64 {
	return c.flipYOrigin()
}
