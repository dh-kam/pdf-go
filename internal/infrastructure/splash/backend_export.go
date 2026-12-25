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
					aw := binary.LittleEndian.Uint64(alphaRow[x : x+8])
					if aw == 0 {
						binary.LittleEndian.PutUint64(dstRow[di:di+8], white8)
						binary.LittleEndian.PutUint64(dstRow[di+8:di+16], white8)
						binary.LittleEndian.PutUint64(dstRow[di+16:di+24], white8)
						binary.LittleEndian.PutUint64(dstRow[di+24:di+32], white8)
						x += 8
						si += 24
						di += 32
						continue
					}
					if aw == white8 {
						packRGB8ToOpaqueRGBA8(dstRow[di:di+32], srcRow[si:si+24])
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
				x, si, di := 0, 0, 0
				for x+8 <= w {
					packRGB8ToOpaqueRGBA8(dstRow[di:di+32], srcRow[si:si+24])
					x += 8
					si += 24
					di += 32
				}
				for x < w {
					dstRow[di+0] = srcRow[si+0]
					dstRow[di+1] = srcRow[si+1]
					dstRow[di+2] = srcRow[si+2]
					dstRow[di+3] = 255
					x++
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
	if c.path != nil {
		c.path.Reset()
	} else {
		c.path = xpath.NewPath()
	}
	c.hasCur = false
}

// packRGB8ToOpaqueRGBA8 expands 8 packed RGB8 pixels (24 bytes) into 8 opaque
// RGBA pixels (32 bytes) using four 64-bit stores.
func packRGB8ToOpaqueRGBA8(dst, src []byte) {
	_ = src[23]
	_ = dst[31]
	const alphaMask = uint64(0xFF000000FF000000)
	w0 := uint64(src[0]) | uint64(src[1])<<8 | uint64(src[2])<<16 |
		uint64(src[3])<<32 | uint64(src[4])<<40 | uint64(src[5])<<48 | alphaMask
	w1 := uint64(src[6]) | uint64(src[7])<<8 | uint64(src[8])<<16 |
		uint64(src[9])<<32 | uint64(src[10])<<40 | uint64(src[11])<<48 | alphaMask
	w2 := uint64(src[12]) | uint64(src[13])<<8 | uint64(src[14])<<16 |
		uint64(src[15])<<32 | uint64(src[16])<<40 | uint64(src[17])<<48 | alphaMask
	w3 := uint64(src[18]) | uint64(src[19])<<8 | uint64(src[20])<<16 |
		uint64(src[21])<<32 | uint64(src[22])<<40 | uint64(src[23])<<48 | alphaMask
	binary.LittleEndian.PutUint64(dst[0:8], w0)
	binary.LittleEndian.PutUint64(dst[8:16], w1)
	binary.LittleEndian.PutUint64(dst[16:24], w2)
	binary.LittleEndian.PutUint64(dst[24:32], w3)
}

// RGB8Scanline copies one composited RGB8 scanline directly into dst without
// allocating an intermediate *image.RGBA buffer (consumed by pdfrender's
// streaming canonical PNG encoder).
func (c *splashCanvas) RGB8Scanline(y int, dst []byte) bool {
	if c == nil || c.s == nil || c.s.bitmap == nil {
		return false
	}
	bm := c.s.bitmap
	w := bm.width
	h := bm.height
	if y < 0 || y >= h || w <= 0 || len(dst) < w*3 {
		return false
	}
	src := bm.Data()
	if len(src) == 0 {
		return false
	}
	rs := bm.rowSize
	if rs == 0 {
		rs = w * bytesPerPixel(bm.mode)
	}
	out := dst[:w*3]
	switch bm.mode {
	case ModeRGB8:
		srcRow := src[y*rs : y*rs+w*3]
		alpha := bm.Alpha()
		if !usePopplerTransparentPageAlpha() || len(alpha) < w*h {
			copy(out, srcRow)
			return true
		}
		alphaRow := alpha[y*w : y*w+w]
		_ = srcRow[w*3-1]
		_ = out[w*3-1]
		_ = alphaRow[w-1]
		const allOpaque = uint64(0xFFFFFFFFFFFFFFFF)
		x, off := 0, 0
		for x+8 <= w {
			aw := binary.LittleEndian.Uint64(alphaRow[x : x+8])
			if aw == 0 {
				binary.LittleEndian.PutUint64(out[off:off+8], allOpaque)
				binary.LittleEndian.PutUint64(out[off+8:off+16], allOpaque)
				binary.LittleEndian.PutUint64(out[off+16:off+24], allOpaque)
				x += 8
				off += 24
				continue
			}
			if aw == allOpaque {
				copy(out[off:off+24], srcRow[off:off+24])
				x += 8
				off += 24
				continue
			}
			for k := 0; k < 8; k++ {
				a := alphaRow[x]
				if a == 0 {
					out[off+0] = 255
					out[off+1] = 255
					out[off+2] = 255
				} else if a == 255 {
					out[off+0] = srcRow[off+0]
					out[off+1] = srcRow[off+1]
					out[off+2] = srcRow[off+2]
				} else {
					ai := int(a)
					invA255 := (255 - ai) * 255
					out[off+0] = byte(Div255(invA255 + ai*int(srcRow[off+0])))
					out[off+1] = byte(Div255(invA255 + ai*int(srcRow[off+1])))
					out[off+2] = byte(Div255(invA255 + ai*int(srcRow[off+2])))
				}
				x++
				off += 3
			}
		}
		for x < w {
			a := alphaRow[x]
			if a == 0 {
				out[off+0] = 255
				out[off+1] = 255
				out[off+2] = 255
			} else if a == 255 {
				out[off+0] = srcRow[off+0]
				out[off+1] = srcRow[off+1]
				out[off+2] = srcRow[off+2]
			} else {
				ai := int(a)
				invA255 := (255 - ai) * 255
				out[off+0] = byte(Div255(invA255 + ai*int(srcRow[off+0])))
				out[off+1] = byte(Div255(invA255 + ai*int(srcRow[off+1])))
				out[off+2] = byte(Div255(invA255 + ai*int(srcRow[off+2])))
			}
			x++
			off += 3
		}
		return true
	case ModeMono8:
		srcRow := src[y*rs : y*rs+w]
		alpha := bm.Alpha()
		compositePaper := usePopplerTransparentPageAlpha() && len(alpha) >= w*h
		off := 0
		if compositePaper {
			alphaRow := alpha[y*w : y*w+w]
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
				out[off+0] = v
				out[off+1] = v
				out[off+2] = v
				off += 3
			}
		} else {
			for x := 0; x < w; x++ {
				v := srcRow[x]
				out[off+0] = v
				out[off+1] = v
				out[off+2] = v
				off += 3
			}
		}
		return true
	default:
		return false
	}
}

// ReleaseTransientCaches clears per-page caches after evaluation finishes while
// keeping the rendered bitmap intact for Image() / RGB8Scanline().
func (c *splashCanvas) ReleaseTransientCaches() {
	if c == nil {
		return
	}
	if c.glyphCache != nil {
		releaseGlyphCache(c.glyphCache)
		c.glyphCache = nil
	}
	c.lastFillPathForClip = nil
	c.textClipPath = nil
	c.pendingFillTilingPattern = nil
	c.pendingFillShadingPattern = nil
	if c.s != nil && c.s.pooledAABuf && c.s.aaBuf != nil {
		releaseGroupBuf(c.s.aaBuf)
		c.s.aaBuf = nil
		c.s.pooledAABuf = false
	}
}

// Release returns pooled page bitmap buffers to Splash's bounded buffer pool.
// Callers must invoke Release only after finishing all Image()/RGB8Scanline() reads.
func (c *splashCanvas) Release() {
	if c == nil {
		return
	}
	c.ReleaseTransientCaches()
	if c.s != nil && c.pooledBitmap && c.s.bitmap != nil {
		releaseTransientGroupBitmap(c.s.bitmap)
		c.s.bitmap = nil
		c.pooledBitmap = false
	}
}

// TrimMemoryPools drops released Splash bitmap buffers retained for reuse.
func TrimMemoryPools() {
	for i := range transientGroupBufPools {
		for transientGroupBufPools[i].Get() != nil {
		}
	}
	for glyphCachePool.Get() != nil {
	}
	xpath.TrimMemoryPools()
}
