package splash

import (
	"github.com/dh-kam/pdf-go/internal/infrastructure/splash/xpath"
)

// storeScaledPixel writes one nComps-mode pixel and advances destOff
// (used by Y*X* kernels that emit pixels sequentially) (Splash.cc:4080-4202).
func storeScaledPixel(dst []byte, destOff *int, mode ColorMode, pix []uint32) {
	switch mode {
	case ModeMono8:
		dst[*destOff] = byte(pix[0])
		*destOff = *destOff + 1
	case ModeRGB8:
		dst[*destOff] = byte(pix[0])
		dst[*destOff+1] = byte(pix[1])
		dst[*destOff+2] = byte(pix[2])
		*destOff += 3
	case ModeBGR8:
		dst[*destOff] = byte(pix[2])
		dst[*destOff+1] = byte(pix[1])
		dst[*destOff+2] = byte(pix[0])
		*destOff += 3
	case ModeXBGR8:
		dst[*destOff] = byte(pix[2])
		dst[*destOff+1] = byte(pix[1])
		dst[*destOff+2] = byte(pix[0])
		dst[*destOff+3] = 255
		*destOff += 4
	case ModeCMYK8:
		dst[*destOff] = byte(pix[0])
		dst[*destOff+1] = byte(pix[1])
		dst[*destOff+2] = byte(pix[2])
		dst[*destOff+3] = byte(pix[3])
		*destOff += 4
	case ModeDeviceN8:
		for i := 0; i < splashMaxColorComps; i++ {
			dst[*destOff+i] = byte(pix[i])
		}
		*destOff += splashMaxColorComps
	}
}

// writePixel stores one mode-specific pixel at offset off (random-access
// counterpart to storeScaledPixel) (Splash.cc:4467-4513).
func writePixel(dst []byte, off int, mode ColorMode, pix []uint32) {
	switch mode {
	case ModeMono8:
		dst[off] = byte(pix[0])
	case ModeRGB8:
		dst[off] = byte(pix[0])
		dst[off+1] = byte(pix[1])
		dst[off+2] = byte(pix[2])
	case ModeBGR8:
		dst[off] = byte(pix[2])
		dst[off+1] = byte(pix[1])
		dst[off+2] = byte(pix[0])
	case ModeXBGR8:
		dst[off] = byte(pix[2])
		dst[off+1] = byte(pix[1])
		dst[off+2] = byte(pix[0])
		dst[off+3] = 255
	case ModeCMYK8:
		dst[off] = byte(pix[0])
		dst[off+1] = byte(pix[1])
		dst[off+2] = byte(pix[2])
		dst[off+3] = byte(pix[3])
	case ModeDeviceN8:
		for i := 0; i < splashMaxColorComps; i++ {
			dst[off+i] = byte(pix[i])
		}
	}
}

// vertFlipBitmap mirrors Splash::vertFlipImage (Splash.cc:4844).
func vertFlipBitmap(b *Bitmap, nComps int) {
	if b == nil || b.data == nil {
		return
	}
	w := b.width * nComps
	tmp := make([]byte, w)
	for top, bot := 0, b.height-1; top < bot; top, bot = top+1, bot-1 {
		copy(tmp, b.data[top*w:top*w+w])
		copy(b.data[top*w:top*w+w], b.data[bot*w:bot*w+w])
		copy(b.data[bot*w:bot*w+w], tmp)
	}
	if b.alpha != nil {
		aw := b.width
		atmp := make([]byte, aw)
		for top, bot := 0, b.height-1; top < bot; top, bot = top+1, bot-1 {
			copy(atmp, b.alpha[top*aw:top*aw+aw])
			copy(b.alpha[top*aw:top*aw+aw], b.alpha[bot*aw:bot*aw+aw])
			copy(b.alpha[bot*aw:bot*aw+aw], atmp)
		}
	}
}

func (s *Splash) applyPostScaleRGBTransform(bitmap *Bitmap, transform postScaleRGBTransform) {
	if transform == nil || bitmap == nil || bitmap.data == nil {
		return
	}
	switch bitmap.mode {
	case ModeRGB8:
		for i := 0; i+2 < len(bitmap.data); i += 3 {
			bitmap.data[i], bitmap.data[i+1], bitmap.data[i+2] = transform(bitmap.data[i], bitmap.data[i+1], bitmap.data[i+2])
		}
	case ModeBGR8:
		for i := 0; i+2 < len(bitmap.data); i += 3 {
			r, g, b := transform(bitmap.data[i+2], bitmap.data[i+1], bitmap.data[i])
			bitmap.data[i] = b
			bitmap.data[i+1] = g
			bitmap.data[i+2] = r
		}
	case ModeXBGR8:
		for i := 0; i+3 < len(bitmap.data); i += 4 {
			r, g, b := transform(bitmap.data[i+2], bitmap.data[i+1], bitmap.data[i])
			bitmap.data[i] = b
			bitmap.data[i+1] = g
			bitmap.data[i+2] = r
		}
	}
}

// blitImage writes scaled onto the main bitmap with optional clip (Splash.cc:4880).
func (s *Splash) blitImage(scaled *Bitmap, xDest, yDest int, clipRes xpath.ClipResult) error {
	if scaled == nil || scaled.data == nil {
		return nil
	}
	w := scaled.width
	h := scaled.height
	hasAlpha := scaled.alpha != nil
	bpp := bytesPerPixel(s.bitmap.mode)
	srcBpp := bytesPerPixel(scaled.mode)
	if bpp != srcBpp {
		return ErrModeMismatch
	}

	// Resolve unclipped sub-rect in scaled coords (Splash.cc:4890-4919).
	x0, y0 := 0, 0
	x1, y1 := w, h
	clip, _ := s.state.clip.(*xpath.Clip)
	if clipRes != xpath.ClipAllInside {
		if clip != nil && clip.HasPathClip() {
			x0, x1 = w, w
			y0, y1 = h, h
		} else if clip != nil {
			clipXMin, clipYMin, clipXMax, clipYMax := clip.Bounds()
			if t := Ceil(clipXMin) - xDest; t > x0 {
				x0 = t
			}
			if t := Ceil(clipYMin) - yDest; t > y0 {
				y0 = t
			}
			if t := Floor(clipXMax) - xDest; t < x1 {
				x1 = t
			}
			if t := Floor(clipYMax) - yDest; t < y1 {
				y1 = t
			}
		} else {
			if t := -xDest; t > x0 {
				x0 = t
			}
			if t := -yDest; t > y0 {
				y0 = t
			}
			if t := s.bitmap.width - xDest; t < x1 {
				x1 = t
			}
			if t := s.bitmap.height - yDest; t < y1 {
				y1 = t
			}
		}
	}
	if x0 > x1 {
		x1 = x0
	}
	if y0 > y1 {
		y1 = y0
	}

	if x0 < x1 && y0 < y1 {
		alphaIn := byte(Round(s.state.fillAlpha * 255))
		inNonIsoAlpha0 := s.state.inNonIsolatedGroup && s.nonIsoAlpha0 != nil && s.nonIsoAlpha0.alpha != nil
		if s.bitmap.mode == ModeRGB8 &&
			!hasAlpha &&
			alphaIn == 255 &&
			s.state.blendFunc == nil &&
			s.state.softMask == nil &&
			!inNonIsoAlpha0 {
			// Fast path for opaque RGB8 image blits (bit-identical to pipeRunSimpleRGB8NoPat).
			spanPixels := x1 - x0
			spanBytes := spanPixels * 3
			dstData := s.bitmap.data
			dstRS := s.bitmap.rowSize
			dstAlpha := s.bitmap.alpha
			dstW := s.bitmap.width
			srcData := scaled.data
			srcRS := w * 3
			if s.state.transferTables == &identityTransferTables {
				for y := y0; y < y1; y++ {
					srcStart := y*srcRS + x0*3
					dstStart := (yDest+y)*dstRS + (xDest+x0)*3
					copy(dstData[dstStart:dstStart+spanBytes], srcData[srcStart:srcStart+spanBytes])
					if dstAlpha != nil {
						aStart := (yDest+y)*dstW + (xDest + x0)
						fillBitmapBytes(dstAlpha[aStart:aStart+spanPixels], 255)
					}
				}
			} else {
				trR := &s.state.rgbTransferR
				trG := &s.state.rgbTransferG
				trB := &s.state.rgbTransferB
				for y := y0; y < y1; y++ {
					srcRow := srcData[y*srcRS+x0*3 : y*srcRS+x0*3+spanBytes]
					dstRow := dstData[(yDest+y)*dstRS+(xDest+x0)*3 : (yDest+y)*dstRS+(xDest+x0)*3+spanBytes]
					for i := 0; i < spanBytes; i += 3 {
						dstRow[i] = trR[srcRow[i]]
						dstRow[i+1] = trG[srcRow[i+1]]
						dstRow[i+2] = trB[srcRow[i+2]]
					}
					if dstAlpha != nil {
						aStart := (yDest+y)*dstW + (xDest + x0)
						fillBitmapBytes(dstAlpha[aStart:aStart+spanPixels], 255)
					}
				}
			}
		} else {
			p := imagePipePool.Get().(*pipe)
			s.pipeInit(p, xDest+x0, yDest+y0, nil, &Color{}, alphaIn, hasAlpha, false)

			for y := y0; y < y1; y++ {
				s.pipeSetXY(p, xDest+x0, yDest+y)
				srcOff := (y*w + x0) * srcBpp
				var aOff int
				if hasAlpha {
					aOff = y*w + x0
				}
				for x := x0; x < x1; x++ {
					var c Color
					readScaledPixel(scaled.data, srcOff, scaled.mode, &c)
					shape := byte(255)
					if hasAlpha {
						shape = scaled.alpha[aOff]
						p.shape = shape
						if shouldUnpremultiplyImageColor() {
							unpremultiplyImageColor(&c, scaled.mode, shape)
						}
						aOff++
					}
					p.cSrc = c
					p.run(p)
					srcOff += srcBpp
				}
			}
			*p = pipe{}
			imagePipePool.Put(p)
		}
	}

	if clipRes == xpath.ClipAllInside {
		return nil
	}
	if y0 > 0 {
		if err := s.blitImageClipped(scaled, 0, 0, xDest, yDest, w, y0); err != nil {
			return err
		}
	}
	if y1 < h {
		if err := s.blitImageClipped(scaled, 0, y1, xDest, yDest+y1, w, h-y1); err != nil {
			return err
		}
	}
	if x0 > 0 && y0 < y1 {
		if err := s.blitImageClipped(scaled, 0, y0, xDest, yDest+y0, x0, y1-y0); err != nil {
			return err
		}
	}
	if x1 < w && y0 < y1 {
		if err := s.blitImageClipped(scaled, x1, y0, xDest+x1, yDest+y0, w-x1, y1-y0); err != nil {
			return err
		}
	}
	return nil
}

func (s *Splash) blitImageClipped(scaled *Bitmap, xSrc, ySrc, xDest, yDest, w, h int) error {
	if w <= 0 || h <= 0 {
		return nil
	}
	if s.vectorAA {
		return s.blitImageClippedAA(scaled, xSrc, ySrc, xDest, yDest, w, h)
	}
	return s.blitImageClippedNoAA(scaled, xSrc, ySrc, xDest, yDest, w, h)
}

func (s *Splash) blitImageClippedAA(scaled *Bitmap, xSrc, ySrc, xDest, yDest, w, h int) error {
	clip, _ := s.state.clip.(*xpath.Clip)
	if clip == nil {
		return nil
	}
	_, clipYMin, _, clipYMax := clip.IntBounds()
	bpp := bytesPerPixel(scaled.mode)
	alphaIn := byte(Round(s.state.fillAlpha * 255))
	hasAlpha := scaled.alpha != nil
	var p pipe
	s.pipeInit(&p, xDest, yDest, nil, &Color{}, alphaIn, true, false)

	rowSize := (s.bitmap.width*splashAASize + 7) >> 3
	aaLen := rowSize * splashAASize
	if len(s.aaBuf) < aaLen {
		s.aaBuf = make([]byte, aaLen)
	}

	for y := 0; y < h; y++ {
		dy := yDest + y
		if dy < clipYMin || dy > clipYMax || dy < 0 || dy >= s.bitmap.height {
			continue
		}
		fillBitmapBytes(s.aaBuf[:aaLen], 0xff)
		clip.ClipAALine(dy, s.aaBuf, 0, s.bitmap.width-1)

		srcOff := ((ySrc+y)*scaled.width + xSrc) * bpp
		alphaOff := (ySrc+y)*scaled.width + xSrc
		for x := 0; x < w; x++ {
			dx := xDest + x
			if dx < 0 || dx >= s.bitmap.width {
				srcOff += bpp
				alphaOff++
				continue
			}
			t := s.aaCoverageAt(dx, rowSize)
			if t == 0 {
				srcOff += bpp
				alphaOff++
				continue
			}
			var c Color
			readScaledPixel(scaled.data, srcOff, scaled.mode, &c)
			shape := byte(255)
			if hasAlpha {
				shape = scaled.alpha[alphaOff]
				if shouldUnpremultiplyImageColor() {
					unpremultiplyImageColor(&c, scaled.mode, shape)
				}
			}
			shape = byte(Div255(int(s.aaGamma[t]) * int(shape)))
			if shape != 0 {
				p.cSrc = c
				p.shape = shape
				s.pipeSetXY(&p, dx, dy)
				p.run(&p)
			}
			srcOff += bpp
			alphaOff++
		}
	}
	return nil
}

func (s *Splash) blitImageClippedNoAA(scaled *Bitmap, xSrc, ySrc, xDest, yDest, w, h int) error {
	clip, _ := s.state.clip.(*xpath.Clip)
	if clip == nil {
		return nil
	}
	bpp := bytesPerPixel(scaled.mode)
	alphaIn := byte(Round(s.state.fillAlpha * 255))
	hasAlpha := scaled.alpha != nil
	var p pipe
	s.pipeInit(&p, xDest, yDest, nil, &Color{}, alphaIn, hasAlpha, false)

	for y := 0; y < h; y++ {
		dy := yDest + y
		if dy < 0 || dy >= s.bitmap.height {
			continue
		}
		srcOff := ((ySrc+y)*scaled.width + xSrc) * bpp
		alphaOff := (ySrc+y)*scaled.width + xSrc
		for x := 0; x < w; x++ {
			dx := xDest + x
			if dx < 0 || dx >= s.bitmap.width || !clip.Test(dx, dy) {
				srcOff += bpp
				alphaOff++
				continue
			}
			var c Color
			readScaledPixel(scaled.data, srcOff, scaled.mode, &c)
			shape := byte(255)
			if hasAlpha {
				shape = scaled.alpha[alphaOff]
				p.shape = shape
				if shouldUnpremultiplyImageColor() {
					unpremultiplyImageColor(&c, scaled.mode, shape)
				}
			}
			p.cSrc = c
			s.pipeSetXY(&p, dx, dy)
			p.run(&p)
			srcOff += bpp
			alphaOff++
		}
	}
	return nil
}

func (s *Splash) aaCoverageAt(x, rowSize int) int {
	if x < 0 || rowSize <= 0 {
		return 0
	}
	return s.aaBufCoverageAt(x, rowSize)
}

// unpremultiplyImageColor is kept as an opt-in diagnostic for legacy callers
// that feed premultiplied color samples into ImageSource. The PDF image path
// mirrors Poppler's maskedImageSrc contract: color samples are already straight
// source colors, and source alpha is carried separately as pipe.shape.
func unpremultiplyImageColor(c *Color, mode ColorMode, alpha byte) {
	if alpha == 0 || alpha == 255 {
		return
	}
	switch mode {
	case ModeMono8:
		c[0] = unpremultiplyByte(c[0], alpha)
	case ModeRGB8, ModeBGR8:
		c[0] = unpremultiplyByte(c[0], alpha)
		c[1] = unpremultiplyByte(c[1], alpha)
		c[2] = unpremultiplyByte(c[2], alpha)
	}
}

func shouldUnpremultiplyImageColor() bool {
	return splashImageEnableAlphaUnpremultiply
}

func unpremultiplyByte(v byte, alpha byte) byte {
	out := (int(v)*255 + int(alpha)/2) / int(alpha)
	if out > 255 {
		return 255
	}
	return byte(out)
}

// readScaledPixel reads a single pixel from the scaled bitmap into c
// (Splash.cc:4929 src->getPixel).
func readScaledPixel(data []byte, off int, mode ColorMode, c *Color) {
	switch mode {
	case ModeMono8:
		c[0] = data[off]
	case ModeRGB8:
		c[0] = data[off]
		c[1] = data[off+1]
		c[2] = data[off+2]
	case ModeBGR8:
		c[0] = data[off+2]
		c[1] = data[off+1]
		c[2] = data[off]
	case ModeXBGR8:
		c[0] = data[off+2]
		c[1] = data[off+1]
		c[2] = data[off]
		c[3] = 255
	case ModeCMYK8:
		c[0] = data[off]
		c[1] = data[off+1]
		c[2] = data[off+2]
		c[3] = data[off+3]
	case ModeDeviceN8:
		for i := 0; i < splashMaxColorComps; i++ {
			c[i] = data[off+i]
		}
	}
}
