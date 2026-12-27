package splash

import (
	"github.com/dh-kam/pdf-go/internal/infrastructure/splash/xpath"
)

// scaleImageYdownXdown — both axes shrink (Splash.cc:3990).
func (s *Splash) scaleImageYdownXdown(src ImageSource, srcW, srcH, dstW, dstH int, dest *Bitmap, usePopplerFixedAverage bool) error {
	nComps := nCompsForMode(s.bitmap.mode)
	hasAlpha := dest.alpha != nil

	yp := srcH / dstH
	yq := srcH % dstH
	xp := srcW / dstW
	xq := srcW % dstW

	// Specialized L1-resident X-first register accumulation for ModeRGB8 without alpha:
	// reduces pixBuf from srcW*3*4B (e.g. 48 KB) to dstW*3*4B (~3 KB) and hoists
	// fixed-point divisors d0/d1 once per output row (zero per-pixel IDIV).
	if s.bitmap.mode == ModeRGB8 && dest.mode == ModeRGB8 && !hasAlpha {
		buffers := acquireImageScaleBuffers(srcW*3, dstW*3, dstW)
		defer releaseImageScaleBuffers(buffers)
		lineBuf := buffers.line
		pixBuf := buffers.pix
		xStarts := buffers.xStarts
		xSteps := buffers.xSteps
		fillXDownRuns(xStarts, xSteps, srcW, dstW)

		yt := 0
		rowIdx := 0
		destOff := 0
		for y := 0; y < dstH; y++ {
			var yStep int
			yt += yq
			if yt >= dstH {
				yt -= dstH
				yStep = yp + 1
			} else {
				yStep = yp
			}

			clear(pixBuf)
			for i := 0; i < yStep; i++ {
				if err := s.readImageRow(src, srcW, lineBuf, nil, rowIdx); err != nil {
					return err
				}
				rowIdx++
				pixOff := 0
				for x, xStep := range xSteps {
					srcOff := xStarts[x] * 3
					var rSum, gSum, bSum uint32
					for col := 0; col < xStep; col++ {
						rSum += uint32(lineBuf[srcOff])
						gSum += uint32(lineBuf[srcOff+1])
						bSum += uint32(lineBuf[srcOff+2])
						srcOff += 3
					}
					pixBuf[pixOff] += rSum
					pixBuf[pixOff+1] += gSum
					pixBuf[pixOff+2] += bSum
					pixOff += 3
				}
			}

			d0 := popplerScaleFixedDivisor(yStep * xp)
			d1 := popplerScaleFixedDivisor(yStep * (xp + 1))
			pixOff := 0
			for _, xStep := range xSteps {
				d := d0
				if xStep != xp {
					d = d1
				}
				dest.data[destOff] = byte((pixBuf[pixOff] * d) >> 23)
				dest.data[destOff+1] = byte((pixBuf[pixOff+1] * d) >> 23)
				dest.data[destOff+2] = byte((pixBuf[pixOff+2] * d) >> 23)
				destOff += 3
				pixOff += 3
			}
		}
		return nil
	}

	buffers := acquireImageScaleBuffers(srcW*nComps, srcW*nComps, 0)
	defer releaseImageScaleBuffers(buffers)
	lineBuf := buffers.line
	pixBuf := buffers.pix
	var alphaLine []byte
	var alphaPix []uint32
	if hasAlpha {
		alphaLine = make([]byte, srcW)
		alphaPix = make([]uint32, srcW)
	}

	yt := 0
	rowIdx := 0
	destOff := 0
	destAlphaOff := 0
	for y := 0; y < dstH; y++ {
		var yStep int
		yt += yq
		if yt >= dstH {
			yt -= dstH
			yStep = yp + 1
		} else {
			yStep = yp
		}

		clear(pixBuf)
		if hasAlpha {
			clear(alphaPix)
		}
		for i := 0; i < yStep; i++ {
			if err := s.readImageRow(src, srcW, lineBuf, alphaLine, rowIdx); err != nil {
				return err
			}
			rowIdx++
			for j := 0; j < srcW*nComps; j++ {
				pixBuf[j] += uint32(lineBuf[j])
			}
			if hasAlpha {
				for j := 0; j < srcW; j++ {
					alphaPix[j] += uint32(alphaLine[j])
				}
			}
		}

		d0 := popplerScaleFixedDivisor(yStep * xp)
		d1 := popplerScaleFixedDivisor(yStep * (xp + 1))
		xt := 0
		xx := 0
		xxa := 0
		for x := 0; x < dstW; x++ {
			var xStep int
			xt += xq
			if xt >= dstW {
				xt -= dstW
				xStep = xp + 1
			} else {
				xStep = xp
			}
			d := d0
			if xStep != xp {
				d = d1
			}

			var pix [splashMaxColorComps]uint32
			for i := 0; i < xStep; i++ {
				for c := 0; c < nComps; c++ {
					pix[c] += pixBuf[xx+c]
				}
				xx += nComps
			}
			for c := 0; c < nComps; c++ {
				pix[c] = (pix[c] * d) >> 23
			}
			storeScaledPixel(dest.data, &destOff, dest.mode, pix[:])

			if hasAlpha {
				var a uint32
				for i := 0; i < xStep; i++ {
					a += alphaPix[xxa]
					xxa++
				}
				dest.alpha[destAlphaOff] = byte((a * d) >> 23)
				destAlphaOff++
			}
		}
	}
	return nil
}

func (s *Splash) canDrawYdownXdownDirect(
	srcW, srcH, dstW, dstH int,
	interpolate bool,
	sourceAlpha bool,
	postTransform postScaleRGBTransform,
	clipRes xpath.ClipResult,
) bool {
	// Downscale always uses box averaging and ignores interpolate (Splash.cc:3990).
	_ = interpolate
	return s != nil &&
		s.bitmap != nil &&
		s.bitmap.mode == ModeRGB8 &&
		!sourceAlpha &&
		postTransform == nil &&
		clipRes != xpath.ClipAllOutside &&
		dstW > 0 &&
		dstH > 0 &&
		dstW < srcW &&
		dstH < srcH
}

func (s *Splash) drawYdownXdownDirect(
	src ImageSource,
	srcW, srcH, dstW, dstH int,
	xDest, yDest int,
	clipRes xpath.ClipResult,
	usePopplerFixedAverage bool,
) error {
	return s.drawYdownXdownDirectWithOptions(src, srcW, srcH, dstW, dstH, xDest, yDest, clipRes, usePopplerFixedAverage, nil, false, "drawYdownXdownDirect")
}

func (s *Splash) canDrawYdownXdownScaleThenVFlipDirect(
	srcW, srcH, dstW, dstH int,
	interpolate bool,
	sourceAlpha bool,
	clipRes xpath.ClipResult,
) bool {
	_ = interpolate
	return s != nil &&
		s.bitmap != nil &&
		s.bitmap.mode == ModeRGB8 &&
		!sourceAlpha &&
		clipRes != xpath.ClipAllOutside &&
		dstW > 0 &&
		dstH > 0 &&
		dstW < srcW &&
		dstH < srcH
}

func (s *Splash) drawYdownXdownScaleThenVFlipDirect(
	src ImageSource,
	srcW, srcH, dstW, dstH int,
	xDest, yDest int,
	clipRes xpath.ClipResult,
	usePopplerFixedAverage bool,
	postTransform postScaleRGBTransform,
) error {
	return s.drawYdownXdownDirectWithOptions(src, srcW, srcH, dstW, dstH, xDest, yDest, clipRes, usePopplerFixedAverage, postTransform, true, "drawYdownXdownScaleThenVFlipDirect")
}

func (s *Splash) drawYdownXdownDirectWithOptions(
	src ImageSource,
	srcW, srcH, dstW, dstH int,
	xDest, yDest int,
	clipRes xpath.ClipResult,
	usePopplerFixedAverage bool,
	postTransform postScaleRGBTransform,
	vFlip bool,
	traceOp string,
) error {
	const nComps = 3
	yp := srcH / dstH
	yq := srcH % dstH
	xp := srcW / dstW

	buffers := acquireImageScaleBuffers(srcW*nComps, dstW*nComps, dstW)
	lineBuf := buffers.line
	pixBuf := buffers.pix
	xStarts := buffers.xStarts
	xSteps := buffers.xSteps
	fillXDownRuns(xStarts, xSteps, srcW, dstW)

	alphaIn := byte(Round(s.state.fillAlpha * 255))
	p := imagePipePool.Get().(*pipe)
	clip, _ := s.state.clip.(*xpath.Clip)
	useClipAA := clipRes != xpath.ClipAllInside && s.vectorAA && clip != nil
	s.pipeInit(p, xDest, yDest, nil, &Color{}, alphaIn, useClipAA, false)
	directOpaqueWrite := clipRes == xpath.ClipAllInside &&
		p.noTransparency &&
		p.blendFunc == nil &&
		p.softMask == nil &&
		p.alpha0 == nil &&
		xDest >= 0 &&
		xDest+dstW <= s.bitmap.width
	identTransfer := s.state.transferTables == nil || s.state.transferTables == &identityTransferTables
	trR := &s.state.rgbTransferR
	trG := &s.state.rgbTransferG
	trB := &s.state.rgbTransferB
	rowSize := 0
	aaLen := 0
	if useClipAA {
		rowSize = (s.bitmap.width*splashAASize + 7) >> 3
		aaLen = rowSize * splashAASize
		if len(s.aaBuf) < aaLen {
			s.aaBuf = make([]byte, aaLen)
		}
	}

	yt := 0
	rowIdx := 0
	for y := 0; y < dstH; y++ {
		var yStep int
		yt += yq
		if yt >= dstH {
			yt -= dstH
			yStep = yp + 1
		} else {
			yStep = yp
		}

		clear(pixBuf)
		for i := 0; i < yStep; i++ {
			if err := s.readImageRow(src, srcW, lineBuf, nil, rowIdx); err != nil {
				*p = pipe{}
				imagePipePool.Put(p)
				releaseImageScaleBuffers(buffers)
				return err
			}
			rowIdx++
			pixOff := 0
			for x, xStep := range xSteps {
				srcOff := xStarts[x] * nComps
				var rSum, gSum, bSum uint32
				for col := 0; col < xStep; col++ {
					rSum += uint32(lineBuf[srcOff])
					gSum += uint32(lineBuf[srcOff+1])
					bSum += uint32(lineBuf[srcOff+2])
					srcOff += nComps
				}
				pixBuf[pixOff] += rSum
				pixBuf[pixOff+1] += gSum
				pixBuf[pixOff+2] += bSum
				pixOff += nComps
			}
		}

		dy := yDest + y
		if vFlip {
			dy = yDest + dstH - 1 - y
		}
		if dy < 0 || dy >= s.bitmap.height {
			continue
		}
		d0 := popplerScaleFixedDivisor(yStep * xp)
		d1 := popplerScaleFixedDivisor(yStep * (xp + 1))

		if directOpaqueWrite {
			dstRow := s.bitmap.data[dy*s.bitmap.rowSize+xDest*3 : dy*s.bitmap.rowSize+(xDest+dstW)*3]
			pixOff := 0
			for x, xStep := range xSteps {
				d := d0
				if xStep != xp {
					d = d1
				}
				r := byte((pixBuf[pixOff] * d) >> 23)
				g := byte((pixBuf[pixOff+1] * d) >> 23)
				b := byte((pixBuf[pixOff+2] * d) >> 23)
				if postTransform != nil {
					r, g, b = postTransform(r, g, b)
				}
				if !identTransfer {
					r = trR[r]
					g = trG[g]
					b = trB[b]
				}
				dstRow[x*3] = r
				dstRow[x*3+1] = g
				dstRow[x*3+2] = b
				pixOff += nComps
			}
			if s.bitmap.alpha != nil {
				fillBitmapBytes(s.bitmap.alpha[dy*s.bitmap.width+xDest:dy*s.bitmap.width+xDest+dstW], 0xff)
			}
			continue
		}

		if useClipAA {
			fillBitmapBytes(s.aaBuf[:aaLen], 0xff)
			clip.ClipAALine(dy, s.aaBuf, 0, s.bitmap.width-1)
		}
		if clipRes == xpath.ClipAllInside {
			s.pipeSetXY(p, xDest, dy)
		}
		for x, xStep := range xSteps {
			d := d0
			if xStep != xp {
				d = d1
			}
			pixOff := x * nComps
			var c Color
			c[0] = byte((pixBuf[pixOff] * d) >> 23)
			c[1] = byte((pixBuf[pixOff+1] * d) >> 23)
			c[2] = byte((pixBuf[pixOff+2] * d) >> 23)
			if postTransform != nil {
				c[0], c[1], c[2] = postTransform(c[0], c[1], c[2])
			}

			dx := xDest + x
			if dx < 0 || dx >= s.bitmap.width {
				continue
			}
			shape := byte(255)
			if clipRes != xpath.ClipAllInside && clip != nil {
				if useClipAA {
					t := s.aaCoverageAt(dx, rowSize)
					if t == 0 {
						continue
					}
					shape = byte(Div255(int(s.aaGamma[t]) * 255))
					if shape == 0 {
						continue
					}
					p.shape = shape
				} else if !clip.Test(dx, dy) {
					// Poppler's non-AA clipped image blit uses the per-pixel
					// point test (state->clip->test, Splash.cc:5010/5027) —
					// TestSpan can never report AllOutside from a path
					// scanner, so span-culling silently ignored path clips.
					continue
				}
			}
			p.cSrc = c
			if clipRes != xpath.ClipAllInside {
				s.pipeSetXY(p, dx, dy)
			}
			p.run(p)
		}
	}
	*p = pipe{}
	imagePipePool.Put(p)
	releaseImageScaleBuffers(buffers)
	return nil
}

func (s *Splash) canDrawYupXdownVFlipDirect(
	srcW, srcH, dstW, dstH int,
	interpolate bool,
	sourceAlpha bool,
	postTransform postScaleRGBTransform,
	clipRes xpath.ClipResult,
) bool {
	return s != nil &&
		s.bitmap != nil &&
		s.bitmap.mode == ModeRGB8 &&
		!interpolate &&
		!sourceAlpha &&
		postTransform == nil &&
		clipRes != xpath.ClipAllOutside &&
		srcW > 0 &&
		srcH > 0 &&
		dstW > 0 &&
		dstH > 0 &&
		dstW < srcW &&
		dstH >= srcH
}

func (s *Splash) drawYupXdownVFlipDirect(
	src ImageSource,
	srcW, srcH, dstW, dstH, xDest, yDest int,
	clipRes xpath.ClipResult,
	usePopplerFixedAverage bool,
) error {
	xStart := make([]int, dstW)
	xStep := make([]int, dstW)
	fillXDownRuns(xStart, xStep, srcW, dstW)

	yMap := make([]int, dstH)
	fillYupVFlipMap(yMap, srcH, dstH)

	lineBuf := make([]byte, srcW*3)
	rowBuf := make([]byte, dstW*3)
	lastSrcY := -1
	readLine := func(scaledY int) (int, error) {
		srcY := yMap[scaledY]
		if srcY == lastSrcY {
			return srcY, nil
		}
		if err := s.readImageRow(src, srcW, lineBuf, nil, srcY); err != nil {
			return srcY, err
		}
		for x := 0; x < dstW; x++ {
			start := xStart[x] * 3
			step := xStep[x]
			var r, g, b uint32
			for i := 0; i < step; i++ {
				off := start + i*3
				r += uint32(lineBuf[off])
				g += uint32(lineBuf[off+1])
				b += uint32(lineBuf[off+2])
			}
			out := x * 3
			rowBuf[out] = byte(splashScaleAverage(r, step, usePopplerFixedAverage))
			rowBuf[out+1] = byte(splashScaleAverage(g, step, usePopplerFixedAverage))
			rowBuf[out+2] = byte(splashScaleAverage(b, step, usePopplerFixedAverage))
		}
		lastSrcY = srcY
		return srcY, nil
	}
	sample := func(x int) Color {
		off := x * 3
		return Color{rowBuf[off], rowBuf[off+1], rowBuf[off+2]}
	}
	return s.blitMappedRGBDirect(dstW, dstH, xDest, yDest, clipRes, readLine, sample, xStart)
}

func fillXDownRuns(xStart, xStep []int, srcW, dstW int) {
	xp := srcW / dstW
	xq := srcW % dstW
	xt := 0
	xx := 0
	for x := 0; x < dstW; x++ {
		step := xp
		xt += xq
		if xt >= dstW {
			xt -= dstW
			step++
		}
		xStart[x] = xx
		xStep[x] = step
		xx += step
	}
}

func fillYupVFlipMap(dstToSrc []int, srcH, dstH int) {
	yp := dstH / srcH
	yq := dstH % srcH
	yt := 0
	rawY := 0
	for srcY := 0; srcY < srcH && rawY < dstH; srcY++ {
		step := yp
		yt += yq
		if yt >= srcH {
			yt -= srcH
			step++
		}
		for i := 0; i < step && rawY < dstH; i++ {
			dstToSrc[dstH-1-rawY] = srcY
			rawY++
		}
	}
	for rawY < dstH {
		dstToSrc[dstH-1-rawY] = srcH - 1
		rawY++
	}
}

// scaleImageYdownXup — Y shrinks, X grows (Splash.cc:4230).
func (s *Splash) scaleImageYdownXup(src ImageSource, srcW, srcH, dstW, dstH int, dest *Bitmap, usePopplerFixedAverage bool) error {
	nComps := nCompsForMode(s.bitmap.mode)
	hasAlpha := dest.alpha != nil

	yp := srcH / dstH
	yq := srcH % dstH
	xp := dstW / srcW
	xq := dstW % srcW

	buffers := acquireImageScaleBuffers(srcW*nComps, srcW*nComps, 0)
	defer releaseImageScaleBuffers(buffers)
	lineBuf := buffers.line
	pixBuf := buffers.pix
	var alphaLine []byte
	var alphaPix []uint32
	if hasAlpha {
		alphaLine = make([]byte, srcW)
		alphaPix = make([]uint32, srcW)
	}

	yt := 0
	rowIdx := 0
	destOff := 0
	destAlphaOff := 0
	for y := 0; y < dstH; y++ {
		var yStep int
		yt += yq
		if yt >= dstH {
			yt -= dstH
			yStep = yp + 1
		} else {
			yStep = yp
		}

		for j := range pixBuf {
			pixBuf[j] = 0
		}
		if hasAlpha {
			for j := range alphaPix {
				alphaPix[j] = 0
			}
		}
		for i := 0; i < yStep; i++ {
			if err := s.readImageRow(src, srcW, lineBuf, alphaLine, rowIdx); err != nil {
				return err
			}
			rowIdx++
			for j := 0; j < srcW*nComps; j++ {
				pixBuf[j] += uint32(lineBuf[j])
			}
			if hasAlpha {
				for j := 0; j < srcW; j++ {
					alphaPix[j] += uint32(alphaLine[j])
				}
			}
		}

		xt := 0
		for x := 0; x < srcW; x++ {
			var xStep int
			xt += xq
			if xt >= srcW {
				xt -= srcW
				xStep = xp + 1
			} else {
				xStep = xp
			}
			var pix [splashMaxColorComps]uint32
			for c := 0; c < nComps; c++ {
				pix[c] = splashScaleAverage(pixBuf[x*nComps+c], yStep, usePopplerFixedAverage)
			}
			for i := 0; i < xStep; i++ {
				storeScaledPixel(dest.data, &destOff, dest.mode, pix[:])
			}
			if hasAlpha {
				a := splashScaleAverage(alphaPix[x], yStep, usePopplerFixedAverage)
				for i := 0; i < xStep; i++ {
					dest.alpha[destAlphaOff] = byte(a)
					destAlphaOff++
				}
			}
		}
	}
	return nil
}

// scaleImageYupXdown — Y grows, X shrinks (Splash.cc:4382).
func (s *Splash) scaleImageYupXdown(src ImageSource, srcW, srcH, dstW, dstH int, dest *Bitmap, usePopplerFixedAverage bool) error {
	nComps := nCompsForMode(s.bitmap.mode)
	hasAlpha := dest.alpha != nil
	bpp := bytesPerPixel(dest.mode)

	yp := dstH / srcH
	yq := dstH % srcH
	xp := srcW / dstW
	xq := srcW % dstW

	buffers := acquireImageScaleBuffers(srcW*nComps, 0, 0)
	defer releaseImageScaleBuffers(buffers)
	lineBuf := buffers.line
	var alphaLine []byte
	if hasAlpha {
		alphaLine = make([]byte, srcW)
	}

	yt := 0
	destRowBase := 0
	destAlphaRowBase := 0
	for y := 0; y < srcH; y++ {
		var yStep int
		yt += yq
		if yt >= srcH {
			yt -= srcH
			yStep = yp + 1
		} else {
			yStep = yp
		}
		if err := s.readImageRow(src, srcW, lineBuf, alphaLine, y); err != nil {
			return err
		}

		xt := 0
		xx := 0
		xxa := 0
		for x := 0; x < dstW; x++ {
			var xStep int
			xt += xq
			if xt >= dstW {
				xt -= dstW
				xStep = xp + 1
			} else {
				xStep = xp
			}

			var pix [splashMaxColorComps]uint32
			for i := 0; i < xStep; i++ {
				for c := 0; c < nComps; c++ {
					pix[c] += uint32(lineBuf[xx])
					xx++
				}
			}
			for c := 0; c < nComps; c++ {
				pix[c] = splashScaleAverage(pix[c], xStep, usePopplerFixedAverage)
			}
			for i := 0; i < yStep; i++ {
				off := destRowBase + (i*dstW+x)*bpp
				writePixel(dest.data, off, dest.mode, pix[:])
			}
			if hasAlpha {
				var a uint32
				for i := 0; i < xStep; i++ {
					a += uint32(alphaLine[xxa])
					xxa++
				}
				a = splashScaleAverage(a, xStep, usePopplerFixedAverage)
				for i := 0; i < yStep; i++ {
					dest.alpha[destAlphaRowBase+i*dstW+x] = byte(a)
				}
			}
		}
		destRowBase += yStep * dstW * bpp
		if hasAlpha {
			destAlphaRowBase += yStep * dstW
		}
	}
	return nil
}
