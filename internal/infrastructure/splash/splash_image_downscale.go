package splash

import (
	"math"

	"github.com/dh-kam/pdf-go/internal/infrastructure/splash/xpath"
)

// isIntegerAligned2xDownscale reports whether the supplied image-placement
// matrix is an axis-aligned vertical-flip 2× integer downscale anchored at
// integer device coordinates — the canonical "page-pixel" image case where
// pdftoppm uses Poppler's asymmetric box grouping rather than Splash's
// Bresenham. mat must already satisfy mat[0]>0 && mat[1]==0 && mat[2]==0 &&
// mat[3]<0 (the caller's branch guard).
func isIntegerAligned2xDownscale(mat [6]float64, w, h int) bool {
	if w <= 0 || h <= 0 || w%2 != 0 || h%2 != 0 {
		return false
	}
	dstW := float64(w / 2)
	dstH := float64(h / 2)
	if mat[0] != dstW || mat[3] != -dstH {
		return false
	}
	if !isNearlyIntegerCoord(mat[4]) || !isNearlyIntegerCoord(mat[5]) {
		return false
	}
	return true
}

func isIntegerAligned2xDownscaleNoFlip(mat [6]float64, w, h int) bool {
	if w <= 0 || h <= 0 || w%2 != 0 || h%2 != 0 {
		return false
	}
	dstW := float64(w / 2)
	dstH := float64(h / 2)
	if mat[0] != dstW || mat[3] != dstH {
		return false
	}
	if !isNearlyIntegerCoord(mat[4]) || !isNearlyIntegerCoord(mat[5]) {
		return false
	}
	return true
}

func isNearlyIntegerCoord(v float64) bool {
	return math.Abs(v-math.Round(v)) < 1e-9
}

// drawIntegerAligned2xDownscaleVFlip mirrors canvas's
// drawAxisAlignedPopplerStyle2xBox (image_canvas_image_fastpath.go:129) for
// the splash mat[3]<0 branch. It reads the ImageSource row-by-row (the
// closure already supplies stdlib-Y rows in PDF Y-up order — i.e. closure
// row 0 = top of the image as it should appear top-down on the splash
// bitmap) and applies the asymmetric `popplerSourceRange1D` 2× grouping.
//
// Source row mapping (16→8, dstH=8, srcH=16):
//
//	dst row 0 ← src row 0 (alone)
//	dst row j (1≤j<4) ← mean(src rows 2j-1, 2j)
//	dst row 4 ← src row 7 (alone)
//	dst row j (5≤j<8) ← mean(src rows 8+2(j-5), 8+2(j-5)+1)
//	src rows 14, 15 are unused.
//
// Same mapping is applied along X.
//
// NOTE: the splash ImageSource closure (backend.go:651) flips stdlib Y so
// closure row k = stdlib row (srcH-1-k). The mat[3]<0 branch is itself a
// vertical flip path — Splash normally pairs scaleImage + vertFlipBitmap to
// re-flip. To emulate the same end-to-end orientation here without that
// pair, we read closure rows in REVERSE (closure[srcH-1] first, closure[0]
// last) so the iteration sees stdlib top-to-bottom.
func (s *Splash) drawIntegerAligned2xDownscaleVFlip(
	src ImageSource,
	srcW, srcH, dstW, dstH, dstX, dstY int,
	clipRes xpath.ClipResult,
	sourceAlpha bool,
	postTransform postScaleRGBTransform,
) error {
	nComps := nCompsForMode(s.bitmap.mode)
	hasAlpha := sourceAlpha

	// Buffer all source rows (top-to-bottom in stdlib order). Splash's
	// closure delivers row k = stdlib row (srcH-1-k), so closureRow[srcH-1]
	// is the stdlib top row.
	rows := make([][]byte, srcH)
	var alphaRows [][]byte
	if hasAlpha {
		alphaRows = make([][]byte, srcH)
	}
	for k := 0; k < srcH; k++ {
		row := make([]byte, srcW*nComps)
		var alpha []byte
		if hasAlpha {
			alpha = make([]byte, srcW)
		}
		if err := src(k, row, alpha); err != nil {
			return err
		}
		// closure row k = stdlib row (srcH-1-k).
		stdlibRow := srcH - 1 - k
		rows[stdlibRow] = row
		if hasAlpha {
			alphaRows[stdlibRow] = alpha
		}
	}

	// Build a temporary scaled bitmap, then blit it through the same
	// pipeline as the standard path (so clipping / fill-alpha composition
	// stay consistent).
	scaled := NewBitmap(dstW, dstH, s.bitmap.mode, hasAlpha)
	if scaled.data == nil {
		return ErrZeroImage
	}
	bpp := bytesPerPixel(scaled.mode)

	for dy := 0; dy < dstH; dy++ {
		ry0, ry1 := popplerRange1D(dy, dstH, srcH)
		for dx := 0; dx < dstW; dx++ {
			rx0, rx1 := popplerRange1D(dx, dstW, srcW)
			var pix [splashMaxColorComps]uint32
			var aSum uint32
			count := uint32((ry1 - ry0) * (rx1 - rx0))
			if count == 0 {
				continue
			}
			for sy := ry0; sy < ry1; sy++ {
				row := rows[sy]
				for sx := rx0; sx < rx1; sx++ {
					base := sx * nComps
					for c := 0; c < nComps; c++ {
						pix[c] += uint32(row[base+c])
					}
					if hasAlpha {
						aSum += uint32(alphaRows[sy][sx])
					}
				}
			}
			for c := 0; c < nComps; c++ {
				pix[c] /= count
			}
			off := (dy*dstW + dx) * bpp
			writePixel(scaled.data, off, scaled.mode, pix[:])
			if hasAlpha {
				scaled.alpha[dy*dstW+dx] = byte(aSum / count)
			}
		}
	}

	s.applyPostScaleRGBTransform(scaled, postTransform)
	return s.blitImage(scaled, dstX, dstY, clipRes)
}

func (s *Splash) drawIntegerAligned2xDownscale(
	src ImageSource,
	srcW, srcH, dstW, dstH, dstX, dstY int,
	clipRes xpath.ClipResult,
	sourceAlpha bool,
	postTransform postScaleRGBTransform,
) error {
	nComps := nCompsForMode(s.bitmap.mode)
	hasAlpha := sourceAlpha

	rows := make([][]byte, srcH)
	var alphaRows [][]byte
	if hasAlpha {
		alphaRows = make([][]byte, srcH)
	}
	for rowIdx := 0; rowIdx < srcH; rowIdx++ {
		row := make([]byte, srcW*nComps)
		var alpha []byte
		if hasAlpha {
			alpha = make([]byte, srcW)
		}
		if err := src(rowIdx, row, alpha); err != nil {
			return err
		}
		rows[rowIdx] = row
		if hasAlpha {
			alphaRows[rowIdx] = alpha
		}
	}

	scaled := NewBitmap(dstW, dstH, s.bitmap.mode, hasAlpha)
	if scaled.data == nil {
		return ErrZeroImage
	}
	bpp := bytesPerPixel(scaled.mode)

	for dy := 0; dy < dstH; dy++ {
		ry0, ry1 := popplerRange1D(dy, dstH, srcH)
		for dx := 0; dx < dstW; dx++ {
			rx0, rx1 := popplerRange1D(dx, dstW, srcW)
			var pix [splashMaxColorComps]uint32
			var aSum uint32
			count := uint32((ry1 - ry0) * (rx1 - rx0))
			if count == 0 {
				continue
			}
			for sy := ry0; sy < ry1; sy++ {
				row := rows[sy]
				for sx := rx0; sx < rx1; sx++ {
					base := sx * nComps
					for c := 0; c < nComps; c++ {
						pix[c] += uint32(row[base+c])
					}
					if hasAlpha {
						aSum += uint32(alphaRows[sy][sx])
					}
				}
			}
			for c := 0; c < nComps; c++ {
				pix[c] /= count
			}
			off := (dy*dstW + dx) * bpp
			writePixel(scaled.data, off, scaled.mode, pix[:])
			if hasAlpha {
				scaled.alpha[dy*dstW+dx] = byte(aSum / count)
			}
		}
	}

	s.applyPostScaleRGBTransform(scaled, postTransform)
	return s.blitImage(scaled, dstX, dstY, clipRes)
}

// scaleImageYdownXdown — both axes shrink (Splash.cc:3990).
func (s *Splash) scaleImageYdownXdown(src ImageSource, srcW, srcH, dstW, dstH int, dest *Bitmap, usePopplerFixedAverage bool) error {
	nComps := nCompsForMode(s.bitmap.mode)
	hasAlpha := dest.alpha != nil

	yp := srcH / dstH
	yq := srcH % dstH
	xp := srcW / dstW
	xq := srcW % dstW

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
			denom := xStep * yStep

			var pix [splashMaxColorComps]uint32
			for i := 0; i < xStep; i++ {
				for c := 0; c < nComps; c++ {
					pix[c] += pixBuf[xx+c]
				}
				xx += nComps
			}
			for c := 0; c < nComps; c++ {
				pix[c] = splashScaleAverage(pix[c], denom, usePopplerFixedAverage)
			}
			storeScaledPixel(dest.data, &destOff, dest.mode, pix[:])

			if hasAlpha {
				var a uint32
				for i := 0; i < xStep; i++ {
					a += alphaPix[xxa]
					xxa++
				}
				a = splashScaleAverage(a, denom, usePopplerFixedAverage)
				dest.alpha[destAlphaOff] = byte(a)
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
	return s != nil &&
		s.bitmap != nil &&
		s.bitmap.mode == ModeRGB8 &&
		!interpolate &&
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
	return s != nil &&
		s.bitmap != nil &&
		s.bitmap.mode == ModeRGB8 &&
		!interpolate &&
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

		for j := range pixBuf {
			pixBuf[j] = 0
		}
		for i := 0; i < yStep; i++ {
			if err := s.readImageRow(src, srcW, lineBuf, nil, rowIdx); err != nil {
				*p = pipe{}
				imagePipePool.Put(p)
				releaseImageScaleBuffers(buffers)
				return err
			}
			rowIdx++
			for x, xStep := range xSteps {
				srcOff := xStarts[x] * nComps
				pixOff := x * nComps
				for col := 0; col < xStep; col++ {
					pixBuf[pixOff] += uint32(lineBuf[srcOff])
					pixBuf[pixOff+1] += uint32(lineBuf[srcOff+1])
					pixBuf[pixOff+2] += uint32(lineBuf[srcOff+2])
					srcOff += nComps
				}
			}
		}

		dy := yDest + y
		if vFlip {
			dy = yDest + dstH - 1 - y
		}
		if dy < 0 || dy >= s.bitmap.height {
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
			denom := xStep * yStep
			pixOff := x * nComps
			var c Color
			c[0] = byte(splashScaleAverage(pixBuf[pixOff], denom, usePopplerFixedAverage))
			c[1] = byte(splashScaleAverage(pixBuf[pixOff+1], denom, usePopplerFixedAverage))
			c[2] = byte(splashScaleAverage(pixBuf[pixOff+2], denom, usePopplerFixedAverage))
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
