package splash

import (
	"encoding/binary"
	"image"
	"image/color"

	domaincanvas "github.com/dh-kam/pdf-go/internal/domain/canvas"
	"github.com/dh-kam/pdf-go/internal/infrastructure/splash/xpath"
)

// Image returns the rendered bitmap as an *image.RGBA (SplashBitmap::getRGBLine).
//
// Splash's internal RGB8 bitmap is packed [R,G,B] per pixel, no alpha plane in
// the colour bytes. We expand it to the stdlib's RGBA layout so callers
// (concurrent_renderer, PNG encoder) get a fully opaque visible image.
func (c *splashCanvas) Image() image.Image {
	img := image.NewRGBA(image.Rect(0, 0, c.width, c.height))
	if c.s == nil || c.s.bitmap == nil {
		return img
	}
	bm := c.s.bitmap
	src := bm.Data()
	if len(src) == 0 {
		return img
	}
	bpp := bytesPerPixel(bm.mode)
	rs := bm.rowSize
	if rs == 0 {
		rs = bm.width * bpp
	}
	dst := img.Pix
	dstStride := img.Stride
	w := bm.width
	h := bm.height
	if w <= 0 || h <= 0 {
		return img
	}
	switch bm.mode {
	case ModeRGB8:
		alpha := bm.Alpha()
		compositePaper := usePopplerTransparentPageAlpha() && len(alpha) >= w*h
		if compositePaper {
			const white8 = uint64(0xFFFFFFFFFFFFFFFF)
			for y := 0; y < h; y++ {
				srcRow := src[y*rs : y*rs+w*3]
				dstRow := dst[y*dstStride : y*dstStride+w*4]
				alphaRow := alpha[y*w : y*w+w]
				_ = srcRow[w*3-1]
				_ = dstRow[w*4-1]
				_ = alphaRow[w-1]
				x, si, di := 0, 0, 0
				for x+8 <= w {
					if binary.LittleEndian.Uint64(alphaRow[x:x+8]) == 0 {
						binary.LittleEndian.PutUint64(dstRow[di:di+8], white8)
						binary.LittleEndian.PutUint64(dstRow[di+8:di+16], white8)
						binary.LittleEndian.PutUint64(dstRow[di+16:di+24], white8)
						binary.LittleEndian.PutUint64(dstRow[di+24:di+32], white8)
						x += 8
						si += 24
						di += 32
						continue
					}
					for k := 0; k < 8; k++ {
						a := alphaRow[x]
						if a == 0 {
							dstRow[di+0] = 255
							dstRow[di+1] = 255
							dstRow[di+2] = 255
							dstRow[di+3] = 255
						} else if a == 255 {
							dstRow[di+0] = srcRow[si+0]
							dstRow[di+1] = srcRow[si+1]
							dstRow[di+2] = srcRow[si+2]
							dstRow[di+3] = 255
						} else {
							ai := int(a)
							invA255 := (255 - ai) * 255
							dstRow[di+0] = byte(Div255(invA255 + ai*int(srcRow[si+0])))
							dstRow[di+1] = byte(Div255(invA255 + ai*int(srcRow[si+1])))
							dstRow[di+2] = byte(Div255(invA255 + ai*int(srcRow[si+2])))
							dstRow[di+3] = 255
						}
						x++
						si += 3
						di += 4
					}
				}
				for x < w {
					a := alphaRow[x]
					if a == 0 {
						dstRow[di+0] = 255
						dstRow[di+1] = 255
						dstRow[di+2] = 255
						dstRow[di+3] = 255
					} else if a == 255 {
						dstRow[di+0] = srcRow[si+0]
						dstRow[di+1] = srcRow[si+1]
						dstRow[di+2] = srcRow[si+2]
						dstRow[di+3] = 255
					} else {
						ai := int(a)
						invA255 := (255 - ai) * 255
						dstRow[di+0] = byte(Div255(invA255 + ai*int(srcRow[si+0])))
						dstRow[di+1] = byte(Div255(invA255 + ai*int(srcRow[si+1])))
						dstRow[di+2] = byte(Div255(invA255 + ai*int(srcRow[si+2])))
						dstRow[di+3] = 255
					}
					x++
					si += 3
					di += 4
				}
			}
		} else {
			for y := 0; y < h; y++ {
				srcRow := src[y*rs : y*rs+w*3]
				dstRow := dst[y*dstStride : y*dstStride+w*4]
				_ = srcRow[w*3-1]
				_ = dstRow[w*4-1]
				si, di := 0, 0
				for x := 0; x < w; x++ {
					dstRow[di+0] = srcRow[si+0]
					dstRow[di+1] = srcRow[si+1]
					dstRow[di+2] = srcRow[si+2]
					dstRow[di+3] = 255
					si += 3
					di += 4
				}
			}
		}
	case ModeMono8:
		alpha := bm.Alpha()
		compositePaper := usePopplerTransparentPageAlpha() && len(alpha) >= w*h
		if compositePaper {
			for y := 0; y < h; y++ {
				srcRow := src[y*rs : y*rs+w]
				dstRow := dst[y*dstStride : y*dstStride+w*4]
				alphaRow := alpha[y*w : y*w+w]
				_ = srcRow[w-1]
				_ = dstRow[w*4-1]
				_ = alphaRow[w-1]
				di := 0
				for x := 0; x < w; x++ {
					a := alphaRow[x]
					var v byte
					if a == 0 {
						v = 255
					} else if a == 255 {
						v = srcRow[x]
					} else {
						ai := int(a)
						v = byte(Div255((255-ai)*255 + ai*int(srcRow[x])))
					}
					dstRow[di+0] = v
					dstRow[di+1] = v
					dstRow[di+2] = v
					dstRow[di+3] = 255
					di += 4
				}
			}
		} else {
			for y := 0; y < h; y++ {
				srcRow := src[y*rs : y*rs+w]
				dstRow := dst[y*dstStride : y*dstStride+w*4]
				_ = srcRow[w-1]
				_ = dstRow[w*4-1]
				di := 0
				for x := 0; x < w; x++ {
					v := srcRow[x]
					dstRow[di+0] = v
					dstRow[di+1] = v
					dstRow[di+2] = v
					dstRow[di+3] = 255
					di += 4
				}
			}
		}
	}
	return img
}

// NewAnnotationMaskCanvas returns a Splash-backed temporary canvas for
// generated annotation masks. Poppler renders generated highlight appearances
// through a transparent Form XObject, so the mask's alpha plane is the source
// coverage used by the later Multiply application.
func (c *splashCanvas) NewAnnotationMaskCanvas(bounds image.Rectangle, pageYOriginPx float64) domaincanvas.Canvas {
	if bounds.Empty() {
		return nil
	}
	mask := newAnnotationMaskBackend(bounds.Dx(), bounds.Dy())
	if mask == nil {
		return nil
	}
	if pageYOriginPx > 0 {
		mask.SetPageYOriginPx(pageYOriginPx)
	} else if c != nil && c.pageYOriginPx > 0 {
		mask.SetPageYOriginPx(c.pageYOriginPx)
	}
	return mask
}

// ApplyAnnotationMultiplyMaskCanvas applies a generated annotation highlight
// mask to the live Splash bitmap. Generated Splash masks use their alpha plane
// as source coverage; legacy/non-annotation Splash masks fall back to
// black-on-white luminance recovery.
func (c *splashCanvas) ApplyAnnotationMultiplyMaskCanvas(mask domaincanvas.Canvas, fill color.RGBA) {
	if maskSplash, ok := mask.(*splashCanvas); ok {
		c.applyAnnotationMultiplyMaskSplash(maskSplash, fill)
		return
	}
	if mask != nil {
		c.ApplyAnnotationMultiplyMask(mask.Image(), fill)
	}
}

// ApplyAnnotationMultiplyMask applies a generated annotation highlight mask to
// the live Splash bitmap. Image() returns a copy, so renderer-side pixel edits
// cannot update this backend directly.
func (c *splashCanvas) ApplyAnnotationMultiplyMask(mask image.Image, fill color.RGBA) {
	if c == nil || c.s == nil || c.s.bitmap == nil || mask == nil {
		return
	}
	bm := c.s.bitmap
	if bm.mode != ModeRGB8 {
		return
	}
	data := bm.Data()
	if len(data) == 0 {
		return
	}
	bounds := image.Rect(0, 0, bm.width, bm.height).Intersect(mask.Bounds())
	if bounds.Empty() {
		return
	}
	rs := bm.rowSize
	if rs == 0 {
		rs = bm.width * 3
	}
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		row := y * rs
		alphaOff := y * bm.width
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			_, _, _, a16 := mask.At(x, y).RGBA()
			maskAlpha := int(a16 >> 8)
			if maskAlpha == 0 {
				continue
			}
			off := row + x*3
			if off+2 >= len(data) {
				continue
			}
			applyAnnotationMultiplyPixel(bm, data, off, alphaOff+x, maskAlpha, fill)
		}
	}
}

func (c *splashCanvas) applyAnnotationMultiplyMaskSplash(mask *splashCanvas, fill color.RGBA) {
	if c == nil || c.s == nil || c.s.bitmap == nil || mask == nil || mask.s == nil || mask.s.bitmap == nil {
		return
	}
	bm := c.s.bitmap
	maskBM := mask.s.bitmap
	if bm.mode != ModeRGB8 || maskBM.mode != ModeRGB8 {
		c.ApplyAnnotationMultiplyMask(mask.Image(), fill)
		return
	}
	data := bm.Data()
	maskData := maskBM.Data()
	if len(data) == 0 || len(maskData) == 0 {
		return
	}
	bounds := image.Rect(0, 0, bm.width, bm.height).Intersect(image.Rect(0, 0, maskBM.width, maskBM.height))
	if bounds.Empty() {
		return
	}
	rs := bm.rowSize
	if rs == 0 {
		rs = bm.width * 3
	}
	maskRS := maskBM.rowSize
	if maskRS == 0 {
		maskRS = maskBM.width * 3
	}
	maskAlphaPlane := maskBM.Alpha()
	useAlphaMask := mask.annotationMask && len(maskAlphaPlane) >= maskBM.width*maskBM.height
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		row := y * rs
		maskRow := y * maskRS
		alphaOff := y * bm.width
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			var maskAlpha int
			if useAlphaMask {
				maskAlphaOff := y*maskBM.width + x
				if maskAlphaOff >= len(maskAlphaPlane) {
					continue
				}
				maskAlpha = int(maskAlphaPlane[maskAlphaOff])
			} else {
				maskOff := maskRow + x*3
				if maskOff+2 >= len(maskData) {
					continue
				}
				maskAlpha = 255 - min3Int(int(maskData[maskOff]), int(maskData[maskOff+1]), int(maskData[maskOff+2]))
			}
			if maskAlpha == 0 {
				continue
			}
			off := row + x*3
			if off+2 >= len(data) {
				continue
			}
			applyAnnotationMultiplyPixel(bm, data, off, alphaOff+x, maskAlpha, fill)
		}
	}
}

func applyAnnotationMultiplyPixel(bm *Bitmap, data []byte, colorOff, alphaOff, maskAlpha int, fill color.RGBA) {
	if bm == nil || colorOff < 0 || colorOff+2 >= len(data) || maskAlpha <= 0 {
		return
	}

	src := Color{fill.R, fill.G, fill.B}
	dst := Color{data[colorOff], data[colorOff+1], data[colorOff+2]}
	blend := BlendMultiply(src, dst, bm.mode)

	aDest := 255
	if alphaOff >= 0 && alphaOff < len(bm.alpha) {
		aDest = int(bm.alpha[alphaOff])
	}
	aSrc := maskAlpha
	aResult := aSrc + aDest - Div255(aSrc*aDest)
	if aResult <= 0 {
		data[colorOff], data[colorOff+1], data[colorOff+2] = 0, 0, 0
		if alphaOff >= 0 && alphaOff < len(bm.alpha) {
			bm.alpha[alphaOff] = 0
		}
		return
	}

	invDest := 255 - aDest
	diff := aResult - aSrc
	for i := 0; i < 3; i++ {
		inner := invDest*int(src[i]) + aDest*int(blend[i])
		v := (diff*int(dst[i]) + aSrc*inner/255) / aResult
		if v < 0 {
			v = 0
		} else if v > 255 {
			v = 255
		}
		data[colorOff+i] = byte(v)
	}
	if alphaOff >= 0 && alphaOff < len(bm.alpha) {
		bm.alpha[alphaOff] = byte(aResult)
	}
}

func min3Int(a, b, c int) int {
	if b < a {
		a = b
	}
	if c < a {
		a = c
	}
	return a
}

// Reset clears the in-progress path (SplashPath::reset, SplashPath.h).
func (c *splashCanvas) Reset() {
	c.path = xpath.NewPath()
	c.hasCur = false
}

// TrimMemoryPools drops released Splash bitmap buffers retained for reuse.
func TrimMemoryPools() {}
