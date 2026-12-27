package splash

import (
	"encoding/binary"
	"math"

	"github.com/dh-kam/pdf-go/internal/infrastructure/splash/xpath"
)

// bitCount4 mirrors the static nibble popcount LUT at Splash.cc:1381.
// Used by the AA loop to count set sub-cells in each output column.
var bitCount4 = [16]int{0, 1, 1, 2, 1, 2, 2, 3, 1, 2, 2, 3, 2, 3, 3, 4}

// fillImpl is the body of Splash.Fill — Splash.cc:2282-2289 dispatcher.
//
// Forwards to fillWithPattern using the current fill pattern + alpha.
func (s *Splash) fillImpl(p *xpath.Path, eo bool) error {
	if p == nil || p.IsEmpty() {
		return ErrEmptyPath
	}
	return s.fillWithPattern(p, eo, s.state.fillPattern, s.state.fillAlpha)
}

// fillWithPattern mirrors Splash::fillWithPattern (Splash.cc:2324-2453).
//
// Phase 2 scope: vectorAA path only. inShading branch (Splash.cc:2373) is a
// Phase 3 TODO. thinLineMode adjustments (Splash.cc:2356-2370, 2419-2426) are
// not ported — thinLineMode is always splashThinLineDefault for our backend
// per the SP3 scope, so adjustVertLine/lineShape collapse to constants.
func (s *Splash) fillWithPattern(p *xpath.Path, eo bool, pat Pattern, alpha float64) error {
	if p == nil || p.IsEmpty() {
		return ErrEmptyPath
	}
	if s.inShading {
		// Splash.cc:2373 inShading branch runs at device resolution with a
		// different output path. Phase 3 — flagged TODO until shading lands.
		return errNotImplemented
	}

	// 1. Stroke-adjust hint injection for filled rectangles (Splash.cc:2343-2354).
	// Applies only to single-subpath paths with no existing hints.
	s.maybeInjectFillRectHints(p)

	// 2. Build XPath. closeSubpaths=true matches Splash.cc:2372.
	xPath := xpath.AcquireXPath()
	defer xpath.ReleaseXPath(xPath)
	xPath.Reset(p, s.state.matrix, s.state.flatness, true)
	if s.vectorAA {
		xPath.AAScale() // Splash.cc:2374
	}
	s.applyTinyGroupedFillYMinBoundaryTie(xPath)
	s.applyTextGlyphPathIntegerSlopeBias(xPath)
	xPath.Sort() // Splash.cc:2376

	// 3. Resolve clip-space yMin/yMax for the scanner (Splash.cc:2377-2382).
	clip, _ := s.state.clip.(*xpath.Clip)
	var clipXMinI, clipYMinI, clipXMaxI, clipYMaxI int
	if clip != nil {
		clipXMinI, clipYMinI, clipXMaxI, clipYMaxI = clip.IntBounds()
		if clipXMinI > clipXMaxI || clipYMinI > clipYMaxI {
			return nil
		}
	} else {
		clipXMinI, clipYMinI = 0, 0
		clipXMaxI, clipYMaxI = s.bitmap.width-1, s.bitmap.height-1
	}
	yMinScan := clipYMinI
	yMaxScan := clipYMaxI
	if s.vectorAA {
		yMinScan = clipYMinI * splashAASize
		yMaxScan = (clipYMaxI+1)*splashAASize - 1
	}

	// 4. Build Scanner (Splash.cc:2383).
	scanner := xpath.AcquireScanner(xPath, eo, clipXMinI, yMinScan, clipXMaxI, yMaxScan)
	defer xpath.ReleaseScanner(scanner)

	// 5. Pull device-pixel bbox of the path under the active scale (Splash.cc:2386-2390).
	var xMinI, yMinI, xMaxI, yMaxI int
	if s.vectorAA {
		xMinI, yMinI, xMaxI, yMaxI = scanner.BBoxAA()
	} else {
		xMinI, yMinI, xMaxI, yMaxI = scanner.BBox()
	}
	// Empty bbox (scanner saw no segs) → nothing to paint, but C++ still returns Ok.
	if yMinI > yMaxI || xMinI > xMaxI {
		return nil
	}

	// 6. xMinI == xMaxI zero-width gate (Splash.cc:2392-2399). Default thinLine mode
	// disables this gate in the C++; we skip to match (gate only fires under
	// thinLineSolid/thinLineShape, neither of which we expose).
	_ = xMinI
	_ = xMaxI

	// 7. Clamp the bbox to the bitmap (Splash.cc clipRes implicit via testRect).
	if xMinI < 0 {
		xMinI = 0
	}
	if yMinI < 0 {
		yMinI = 0
	}
	if xMaxI >= s.bitmap.width {
		xMaxI = s.bitmap.width - 1
	}
	if yMaxI >= s.bitmap.height {
		yMaxI = s.bitmap.height - 1
	}
	if clip != nil {
		if xMinI < clipXMinI {
			xMinI = clipXMinI
		}
		if yMinI < clipYMinI {
			yMinI = clipYMinI
		}
		if xMaxI > clipXMaxI {
			xMaxI = clipXMaxI
		}
		if yMaxI > clipYMaxI {
			yMaxI = clipYMaxI
		}
	}
	if xMinI > xMaxI || yMinI > yMaxI {
		return nil
	}

	// 8. Initialise the pipe (Splash.cc:2408).
	aInput := byte(Round(alpha * 255))
	pipeState := imagePipePool.Get().(*pipe)
	s.pipeInit(pipeState, 0, yMinI, pat, nil, aInput, s.vectorAA, false)
	defer func() {
		*pipeState = pipe{}
		imagePipePool.Put(pipeState)
	}()

	// 9. AA loop (Splash.cc:2411-2428) — render+clip+popcount+gamma+pipe per row.
	if s.vectorAA {
		s.fillAARows(pipeState, scanner, clip, xMinI, yMinI, xMaxI, yMaxI)
	} else {
		s.fillNoAARows(pipeState, scanner, clip, xMinI, yMinI, xMaxI, yMaxI)
	}

	return nil
}

const textGlyphIntegerSlopeBiasEpsilon = 1e-12

func (s *Splash) applyTextGlyphPathIntegerSlopeBias(xPath *xpath.XPath) {
	if s == nil || !s.textGlyphPathIntegerSlopeBias || xPath == nil {
		return
	}
	for i := range xPath.Segs {
		seg := &xPath.Segs[i]
		if seg.Flags&(xpath.XPathHoriz|xpath.XPathVert) != 0 || seg.DXDY == 0 {
			continue
		}
		rounded := math.Round(seg.DXDY)
		if math.Abs(seg.DXDY-rounded) > 1e-15 {
			continue
		}
		if seg.DXDY > 0 {
			seg.DXDY -= textGlyphIntegerSlopeBiasEpsilon
		} else {
			seg.DXDY += textGlyphIntegerSlopeBiasEpsilon
		}
		seg.DYDX = 1 / seg.DXDY
	}
}

func (s *Splash) applyTinyGroupedFillYMinBoundaryTie(xPath *xpath.XPath) {
	if xPath == nil {
		return
	}
	if s == nil || len(s.groupStack) == 0 {
		return
	}
	const eps = 1e-9
	if !tinyGroupedFillYMinBoundaryTieCandidate(xPath, eps) {
		return
	}
	yMin := xPath.Segs[0].Y0
	for i := range xPath.Segs {
		seg := &xPath.Segs[i]
		if seg.Y0 < yMin {
			yMin = seg.Y0
		}
		if seg.Y1 < yMin {
			yMin = seg.Y1
		}
	}
	nearest := math.Round(yMin)
	if !(yMin > nearest && yMin-nearest <= eps) {
		return
	}
	// Poppler lands these tiny grouped fills just below the AA row boundary.
	// Adjust only the lower boundary points instead of biasing the whole path.
	nudged := math.Nextafter(nearest, math.Inf(-1))
	for i := range xPath.Segs {
		seg := &xPath.Segs[i]
		if math.Abs(seg.Y0-yMin) <= eps {
			seg.Y0 = nudged
		}
		if math.Abs(seg.Y1-yMin) <= eps {
			seg.Y1 = nudged
		}
		recomputeXPathSegDerived(seg)
	}
}

func recomputeXPathSegDerived(seg *xpath.XPathSeg) {
	seg.Flags = 0
	seg.DXDY = 0
	seg.DYDX = 0
	switch {
	case seg.Y1 == seg.Y0:
		seg.Flags |= xpath.XPathHoriz
		if seg.X1 == seg.X0 {
			seg.Flags |= xpath.XPathVert
		}
	case seg.X1 == seg.X0:
		seg.Flags |= xpath.XPathVert
	default:
		seg.DXDY = (seg.X1 - seg.X0) / (seg.Y1 - seg.Y0)
		seg.DYDX = 1 / seg.DXDY
	}
	if seg.Y0 > seg.Y1 {
		seg.Flags |= xpath.XPathFlip
	}
}

// fillAARows runs the antialiased per-row AA pipeline (Splash.cc:2411-2428).
func (s *Splash) fillAARows(pipe *pipe, scanner *xpath.Scanner, clip *xpath.Clip, _, yMinI, _, yMaxI int) {
	if s.aaBuf == nil {
		return
	}
	s.fillAARowsFullWidth(pipe, scanner, clip, yMinI, yMaxI)
}

// fillAARowsFullWidth uses Poppler's full-destination AA bitmap contract
// (Splash.cc:2411-2428 with SplashXPathScanner.cc:353-519).
func (s *Splash) fillAARowsFullWidth(pipe *pipe, scanner *xpath.Scanner, clip *xpath.Clip, yMinI, yMaxI int) {
	if s.bitmap == nil || s.bitmap.width <= 0 {
		return
	}
	width := s.bitmap.width * splashAASize
	rowSize := (width + 7) >> 3
	if rowSize*splashAASize > len(s.aaBuf) {
		return
	}
	for y := yMinI; y <= yMaxI; y++ {
		x0, x1 := scanner.RenderAALineFullWidth(y, s.aaBuf, s.bitmap.width)
		if x0 > x1 {
			continue
		}
		if clip != nil {
			x0, x1 = clip.ClipAALineFullWidth(y, s.aaBuf, x0, x1, s.bitmap.width)
			if x0 > x1 {
				continue
			}
		}
		s.runAALineFullWidth(pipe, x0, x1, y, rowSize)
	}
}

// runAALine implements the C++ drawAALine inner loop (Splash.cc:1378-1427).
//
// For each output device-pixel column x in [xMinI, xMaxI], collect the four
// sub-cells across the four sub-rows of aaBuf, popcount via bitCount4 to a
// 0..16 count, look up aaGamma[count] for the 0..255 coverage, then either
// run the pipe (count > 0) or advance the pipe cursor (count == 0).
func (s *Splash) runAALine(p *pipe, xMinI, xMaxI, y, rowSize int) {
	s.pipeSetXY(p, xMinI, y)
	for x := xMinI; x <= xMaxI; x++ {
		// Sub-cell index within aaBuf row, MSB-on-left: local cell = (x-xMinI)*4.
		cell := (x - xMinI) * splashAASize
		t := 0
		for yy := 0; yy < splashAASize; yy++ {
			rowOff := yy * rowSize
			byteIdx := rowOff + (cell >> 3)
			if byteIdx >= len(s.aaBuf) {
				continue
			}
			b := s.aaBuf[byteIdx]
			if cell&7 == 0 {
				// Top nibble (bits 7..4): cells [cell..cell+3].
				t += bitCount4[(b>>4)&0x0f]
			} else {
				// Bottom nibble (bits 3..0): cells [cell..cell+3] when cell&7==4.
				t += bitCount4[b&0x0f]
			}
		}
		if t != 0 {
			p.shape = s.aaGamma[t]
			p.run(p)
		} else {
			s.pipeIncX(p)
		}
	}
}

func (s *Splash) runAALineFullWidth(p *pipe, xMinI, xMaxI, y, rowSize int) {
	if xMinI > xMaxI {
		return
	}
	if s.bitmap != nil &&
		s.bitmap.mode == ModeRGB8 &&
		p.pattern == nil &&
		p.softMask == nil &&
		p.alpha0 == nil &&
		p.usesShape &&
		xMinI >= 0 &&
		xMaxI < s.bitmap.width &&
		y >= 0 &&
		y < s.bitmap.height &&
		rowSize > 0 &&
		((xMaxI*splashAASize)>>3) < rowSize &&
		rowSize*splashAASize <= len(s.aaBuf) {
		if p.blendFunc == nil {
			s.runAALineFullWidthRGB8Fast(p, xMinI, xMaxI, y, rowSize)
			return
		}
		s.runAALineFullWidthRGB8BlendFast(p, xMinI, xMaxI, y, rowSize)
		return
	}
	s.pipeSetXY(p, xMinI, y)
	for x := xMinI; x <= xMaxI; x++ {
		p.sampleXOff = 0
		t := s.aaLineCoverage(x, rowSize)
		if t != 0 {
			p.shape = s.aaGamma[t]
			p.run(p)
		} else {
			s.pipeIncX(p)
		}
	}
	p.sampleXOff = 0
}

// runAALineFullWidthRGB8Fast is the inlined, division-free fast path of
// runAALineFullWidth for solid RGB8 AA fills without dynamic patterns, blend
// modes, soft masks, or alpha0. Bit-for-bit identical to pipeRunAARGB8NoPat.
func (s *Splash) runAALineFullWidthRGB8Fast(p *pipe, xMinI, xMaxI, y, rowSize int) {
	bm := s.bitmap
	aa := s.aaBuf
	r0 := aa[0:rowSize]
	r1 := aa[rowSize : 2*rowSize]
	r2 := aa[2*rowSize : 3*rowSize]
	r3 := aa[3*rowSize : 4*rowSize]
	dstRow := bm.data[y*bm.rowSize : y*bm.rowSize+(xMaxI+1)*3]
	alphaPlane := bm.alpha
	hasAlpha := alphaPlane != nil
	var aRow []byte
	if hasAlpha {
		aRow = alphaPlane[y*bm.width : y*bm.width+xMaxI+1]
	}

	srcR := int(p.cSrc[0])
	srcG := int(p.cSrc[1])
	srcB := int(p.cSrc[2])
	identTransfer := s.state.transferTables == nil || s.state.transferTables == &identityTransferTables
	trR := &s.state.rgbTransferR
	trG := &s.state.rgbTransferG
	trB := &s.state.rgbTransferB
	opaqueR := p.cSrc[0]
	opaqueG := p.cSrc[1]
	opaqueB := p.cSrc[2]
	if !identTransfer {
		opaqueR = trR[p.cSrc[0]]
		opaqueG = trG[p.cSrc[1]]
		opaqueB = trB[p.cSrc[2]]
	}
	aIn := int(p.aInput)
	fullAlpha := p.aInput == 255

	var aSrcLUT [aaGammaLen]byte
	if fullAlpha {
		aSrcLUT = s.aaGamma
	} else {
		for i := 1; i < aaGammaLen; i++ {
			aSrcLUT[i] = byte(Div255(aIn * int(s.aaGamma[i])))
		}
	}

	// Pre-pack 8 opaque RGB8 pixels (24 bytes = 3 uint64 words) for full-coverage spans.
	var patW0, patW1, patW2 uint64
	if fullAlpha {
		var pat24 [24]byte
		for k := 0; k < 24; k += 3 {
			pat24[k] = opaqueR
			pat24[k+1] = opaqueG
			pat24[k+2] = opaqueB
		}
		patW0 = binary.LittleEndian.Uint64(pat24[0:8])
		patW1 = binary.LittleEndian.Uint64(pat24[8:16])
		patW2 = binary.LittleEndian.Uint64(pat24[16:24])
	}

	paintPixel := func(x, di int, aSrc byte) {
		if aSrc == 255 {
			dstRow[di] = opaqueR
			dstRow[di+1] = opaqueG
			dstRow[di+2] = opaqueB
			if hasAlpha {
				aRow[x] = 255
			}
			return
		}
		if !hasAlpha {
			alphaSrc := int(aSrc)
			alphaDestWeight := 255 - alphaSrc
			c0 := div255Trunc(alphaDestWeight*int(dstRow[di]) + alphaSrc*srcR)
			c1 := div255Trunc(alphaDestWeight*int(dstRow[di+1]) + alphaSrc*srcG)
			c2 := div255Trunc(alphaDestWeight*int(dstRow[di+2]) + alphaSrc*srcB)
			if !identTransfer {
				c0 = trR[c0]
				c1 = trG[c1]
				c2 = trB[c2]
			}
			dstRow[di] = c0
			dstRow[di+1] = c1
			dstRow[di+2] = c2
			return
		}
		aDest := aRow[x]
		if aDest == 0 {
			if aSrc == 0 {
				dstRow[di] = 0
				dstRow[di+1] = 0
				dstRow[di+2] = 0
				aRow[x] = 0
			} else {
				dstRow[di] = opaqueR
				dstRow[di+1] = opaqueG
				dstRow[di+2] = opaqueB
				aRow[x] = aSrc
			}
			return
		}
		if aDest == 255 {
			alphaSrc := int(aSrc)
			alphaDestWeight := 255 - alphaSrc
			c0 := div255Trunc(alphaDestWeight*int(dstRow[di]) + alphaSrc*srcR)
			c1 := div255Trunc(alphaDestWeight*int(dstRow[di+1]) + alphaSrc*srcG)
			c2 := div255Trunc(alphaDestWeight*int(dstRow[di+2]) + alphaSrc*srcB)
			if !identTransfer {
				c0 = trR[c0]
				c1 = trG[c1]
				c2 = trB[c2]
			}
			dstRow[di] = c0
			dstRow[di+1] = c1
			dstRow[di+2] = c2
			aRow[x] = 255
			return
		}
		aResult := aSrc + aDest - byte(Div255(int(aSrc)*int(aDest)))
		alpha2 := int(aResult)
		alphaSrc := int(aSrc)
		alphaDestWeight := alpha2 - alphaSrc
		r24 := uint64(recip24Table[alpha2])
		c0 := byte((uint64(alphaDestWeight*int(dstRow[di])+alphaSrc*srcR) * r24) >> 24)
		c1 := byte((uint64(alphaDestWeight*int(dstRow[di+1])+alphaSrc*srcG) * r24) >> 24)
		c2 := byte((uint64(alphaDestWeight*int(dstRow[di+2])+alphaSrc*srcB) * r24) >> 24)
		if !identTransfer {
			c0 = trR[c0]
			c1 = trG[c1]
			c2 = trB[c2]
		}
		dstRow[di] = c0
		dstRow[di+1] = c1
		dstRow[di+2] = c2
		aRow[x] = aResult
	}

	const allFF64 = uint64(0xFFFFFFFFFFFFFFFF)
	x := xMinI
	di := x * 3

	// Align to even pixel (byte boundary in aaBuf).
	if x&1 != 0 {
		bi := x >> 1
		t := bitCount4[r0[bi]&0x0f] + bitCount4[r1[bi]&0x0f] + bitCount4[r2[bi]&0x0f] + bitCount4[r3[bi]&0x0f]
		if t != 0 {
			paintPixel(x, di, aSrcLUT[t])
		}
		x++
		di += 3
	}

	// 16-pixel (8-byte aaBuf) word-parallel fast loop for empty and full-coverage spans.
	preR := aIn * srcR
	preG := aIn * srcG
	preB := aIn * srcB
	invAIn := 255 - aIn
	for x+15 <= xMaxI {
		bi := x >> 1
		u0 := binary.LittleEndian.Uint64(r0[bi : bi+8])
		u1 := binary.LittleEndian.Uint64(r1[bi : bi+8])
		u2 := binary.LittleEndian.Uint64(r2[bi : bi+8])
		u3 := binary.LittleEndian.Uint64(r3[bi : bi+8])
		if (u0 | u1 | u2 | u3) == 0 {
			x += 16
			di += 48
			continue
		}
		if (u0 & u1 & u2 & u3) == allFF64 {
			if fullAlpha {
				binary.LittleEndian.PutUint64(dstRow[di:di+8], patW0)
				binary.LittleEndian.PutUint64(dstRow[di+8:di+16], patW1)
				binary.LittleEndian.PutUint64(dstRow[di+16:di+24], patW2)
				binary.LittleEndian.PutUint64(dstRow[di+24:di+32], patW0)
				binary.LittleEndian.PutUint64(dstRow[di+32:di+40], patW1)
				binary.LittleEndian.PutUint64(dstRow[di+40:di+48], patW2)
				if hasAlpha {
					binary.LittleEndian.PutUint64(aRow[x:x+8], allFF64)
					binary.LittleEndian.PutUint64(aRow[x+8:x+16], allFF64)
				}
				x += 16
				di += 48
				continue
			}
			if !hasAlpha {
				if identTransfer {
					for k := 0; k < 48; k += 3 {
						dstRow[di+k] = div255Trunc(invAIn*int(dstRow[di+k]) + preR)
						dstRow[di+k+1] = div255Trunc(invAIn*int(dstRow[di+k+1]) + preG)
						dstRow[di+k+2] = div255Trunc(invAIn*int(dstRow[di+k+2]) + preB)
					}
				} else {
					for k := 0; k < 48; k += 3 {
						dstRow[di+k] = trR[div255Trunc(invAIn*int(dstRow[di+k])+preR)]
						dstRow[di+k+1] = trG[div255Trunc(invAIn*int(dstRow[di+k+1])+preG)]
						dstRow[di+k+2] = trB[div255Trunc(invAIn*int(dstRow[di+k+2])+preB)]
					}
				}
				x += 16
				di += 48
				continue
			}
			aSrcFull := aSrcLUT[16]
			for k := 0; k < 16; k++ {
				paintPixel(x+k, di+k*3, aSrcFull)
			}
			x += 16
			di += 48
			continue
		}
		// Partial 16-pixel block: process 8 byte pairs (2 pixels per byte, single load).
		for k := 0; k < 8; k++ {
			b0 := r0[bi+k]
			b1 := r1[bi+k]
			b2 := r2[bi+k]
			b3 := r3[bi+k]
			if (b0 | b1 | b2 | b3) == 0 {
				x += 2
				di += 6
				continue
			}
			if t0 := bitCount4[b0>>4] + bitCount4[b1>>4] + bitCount4[b2>>4] + bitCount4[b3>>4]; t0 != 0 {
				paintPixel(x, di, aSrcLUT[t0])
			}
			if t1 := bitCount4[b0&0x0f] + bitCount4[b1&0x0f] + bitCount4[b2&0x0f] + bitCount4[b3&0x0f]; t1 != 0 {
				paintPixel(x+1, di+3, aSrcLUT[t1])
			}
			x += 2
			di += 6
		}
	}

	// Remaining pixel pairs.
	for x+1 <= xMaxI {
		bi := x >> 1
		b0 := r0[bi]
		b1 := r1[bi]
		b2 := r2[bi]
		b3 := r3[bi]
		if (b0 | b1 | b2 | b3) != 0 {
			if t0 := bitCount4[b0>>4] + bitCount4[b1>>4] + bitCount4[b2>>4] + bitCount4[b3>>4]; t0 != 0 {
				paintPixel(x, di, aSrcLUT[t0])
			}
			if t1 := bitCount4[b0&0x0f] + bitCount4[b1&0x0f] + bitCount4[b2&0x0f] + bitCount4[b3&0x0f]; t1 != 0 {
				paintPixel(x+1, di+3, aSrcLUT[t1])
			}
		}
		x += 2
		di += 6
	}

	// Final odd trailing pixel.
	if x <= xMaxI {
		bi := x >> 1
		if t0 := bitCount4[r0[bi]>>4] + bitCount4[r1[bi]>>4] + bitCount4[r2[bi]>>4] + bitCount4[r3[bi]>>4]; t0 != 0 {
			paintPixel(x, di, aSrcLUT[t0])
		}
	}
	p.sampleXOff = 0
}

// runAALineFullWidthRGB8BlendFast accelerates RGB8 AA fills with a blend mode
// (e.g. Multiply) by avoiding per-pixel pipe.run/aaLineCoverage/IDIV overhead.
func (s *Splash) runAALineFullWidthRGB8BlendFast(p *pipe, xMinI, xMaxI, y, rowSize int) {
	bm := s.bitmap
	aa := s.aaBuf
	r0 := aa[0:rowSize]
	r1 := aa[rowSize : 2*rowSize]
	r2 := aa[2*rowSize : 3*rowSize]
	r3 := aa[3*rowSize : 4*rowSize]
	dstRow := bm.data[y*bm.rowSize : y*bm.rowSize+(xMaxI+1)*3]
	alphaPlane := bm.alpha
	hasAlpha := alphaPlane != nil
	var aRow []byte
	if hasAlpha {
		aRow = alphaPlane[y*bm.width : y*bm.width+xMaxI+1]
	}

	src := p.cSrc
	srcR, srcG, srcB := int(src[0]), int(src[1]), int(src[2])
	identTransfer := s.state.transferTables == nil || s.state.transferTables == &identityTransferTables
	trR := &s.state.rgbTransferR
	trG := &s.state.rgbTransferG
	trB := &s.state.rgbTransferB
	aIn := int(p.aInput)
	fullAlpha := p.aInput == 255
	blendFn := p.blendFunc
	isMultiply := p.blendKind == blendKindMultiply

	var aSrcLUT [aaGammaLen]byte
	if fullAlpha {
		aSrcLUT = s.aaGamma
	} else {
		for i := 1; i < aaGammaLen; i++ {
			aSrcLUT[i] = byte(Div255(aIn * int(s.aaGamma[i])))
		}
	}

	paintBlendPixel := func(x, di int, aSrc byte) {
		aDest := byte(0xFF)
		if hasAlpha {
			aDest = aRow[x]
		}
		if aSrc == 0 && aDest == 0 {
			dstRow[di], dstRow[di+1], dstRow[di+2] = 0, 0, 0
			if hasAlpha {
				aRow[x] = 0
			}
			return
		}
		dR := int(dstRow[di])
		dG := int(dstRow[di+1])
		dB := int(dstRow[di+2])
		var b0, b1, b2 int
		if isMultiply {
			b0 = int(div255Trunc(srcR * dR))
			b1 = int(div255Trunc(srcG * dG))
			b2 = int(div255Trunc(srcB * dB))
		} else {
			var dstColor Color
			dstColor[0], dstColor[1], dstColor[2] = byte(dR), byte(dG), byte(dB)
			bl := blendFn(src, dstColor, ModeRGB8)
			b0, b1, b2 = int(bl[0]), int(bl[1]), int(bl[2])
		}
		aResult := aSrc + aDest - byte(Div255(int(aSrc)*int(aDest)))
		alphaI := int(aResult)
		if alphaI == 0 {
			dstRow[di], dstRow[di+1], dstRow[di+2] = 0, 0, 0
			if hasAlpha {
				aRow[x] = 0
			}
			return
		}
		alphaIm1 := int(aDest)
		inv := 255 - alphaIm1
		in0 := inv*srcR + alphaIm1*b0
		in1 := inv*srcG + alphaIm1*b1
		in2 := inv*srcB + alphaIm1*b2
		diff := alphaI - int(aSrc)
		aS := uint32(aSrc)
		num0 := diff*dR + int((aS*uint32(in0))/255)
		num1 := diff*dG + int((aS*uint32(in1))/255)
		num2 := diff*dB + int((aS*uint32(in2))/255)
		var c0, c1, c2 byte
		if alphaI == 255 {
			c0 = div255Trunc(num0)
			c1 = div255Trunc(num1)
			c2 = div255Trunc(num2)
		} else {
			r24 := uint64(recip24Table[alphaI])
			c0 = byte((uint64(num0) * r24) >> 24)
			c1 = byte((uint64(num1) * r24) >> 24)
			c2 = byte((uint64(num2) * r24) >> 24)
		}
		if !identTransfer {
			c0 = trR[c0]
			c1 = trG[c1]
			c2 = trB[c2]
		}
		dstRow[di], dstRow[di+1], dstRow[di+2] = c0, c1, c2
		if hasAlpha {
			aRow[x] = aResult
		}
	}

	x := xMinI
	di := x * 3
	if x&1 != 0 {
		bi := x >> 1
		if t := bitCount4[r0[bi]&0x0f] + bitCount4[r1[bi]&0x0f] + bitCount4[r2[bi]&0x0f] + bitCount4[r3[bi]&0x0f]; t != 0 {
			paintBlendPixel(x, di, aSrcLUT[t])
		}
		x++
		di += 3
	}
	for x+1 <= xMaxI {
		bi := x >> 1
		b0 := r0[bi]
		b1 := r1[bi]
		b2 := r2[bi]
		b3 := r3[bi]
		if (b0 | b1 | b2 | b3) != 0 {
			if t0 := bitCount4[b0>>4] + bitCount4[b1>>4] + bitCount4[b2>>4] + bitCount4[b3>>4]; t0 != 0 {
				paintBlendPixel(x, di, aSrcLUT[t0])
			}
			if t1 := bitCount4[b0&0x0f] + bitCount4[b1&0x0f] + bitCount4[b2&0x0f] + bitCount4[b3&0x0f]; t1 != 0 {
				paintBlendPixel(x+1, di+3, aSrcLUT[t1])
			}
		}
		x += 2
		di += 6
	}
	if x <= xMaxI {
		bi := x >> 1
		if t0 := bitCount4[r0[bi]>>4] + bitCount4[r1[bi]>>4] + bitCount4[r2[bi]>>4] + bitCount4[r3[bi]>>4]; t0 != 0 {
			paintBlendPixel(x, di, aSrcLUT[t0])
		}
	}
	p.sampleXOff = 0
}

func (s *Splash) aaLineCoverage(x, rowSize int) int {
	if x < 0 || rowSize <= 0 {
		return 0
	}
	return s.aaBufCoverageAt(x, rowSize)
}

func (s *Splash) aaBufCoverageAt(x, rowSize int) int {
	cell := x * splashAASize
	byteIdx := cell >> 3
	lastIdx := byteIdx + (splashAASize-1)*rowSize
	if lastIdx >= 0 && lastIdx < len(s.aaBuf) {
		if cell&7 == 0 {
			return bitCount4[(s.aaBuf[byteIdx]>>4)&0x0f] +
				bitCount4[(s.aaBuf[byteIdx+rowSize]>>4)&0x0f] +
				bitCount4[(s.aaBuf[byteIdx+rowSize*2]>>4)&0x0f] +
				bitCount4[(s.aaBuf[byteIdx+rowSize*3]>>4)&0x0f]
		}
		return bitCount4[s.aaBuf[byteIdx]&0x0f] +
			bitCount4[s.aaBuf[byteIdx+rowSize]&0x0f] +
			bitCount4[s.aaBuf[byteIdx+rowSize*2]&0x0f] +
			bitCount4[s.aaBuf[byteIdx+rowSize*3]&0x0f]
	}
	return s.aaBufCoverageAtSlow(cell, rowSize)
}

func (s *Splash) aaBufCoverageAtSlow(cell, rowSize int) int {
	t := 0
	for yy := 0; yy < splashAASize; yy++ {
		byteIdx := yy*rowSize + (cell >> 3)
		if byteIdx >= 0 && byteIdx < len(s.aaBuf) {
			b := s.aaBuf[byteIdx]
			if cell&7 == 0 {
				t += bitCount4[(b>>4)&0x0f]
			} else {
				t += bitCount4[b&0x0f]
			}
		}
	}
	return t
}

func tinyGroupedFillYMinBoundaryTieCandidate(xPath *xpath.XPath, eps float64) bool {
	if xPath == nil || xPath.Length() != 6 || eps <= 0 {
		return false
	}
	var xMin, xMax, yMin, yMax float64
	haveBounds := false
	horiz := 0
	for i := range xPath.Segs {
		seg := &xPath.Segs[i]
		if seg.Flags&xpath.XPathHoriz != 0 {
			horiz++
		}
		for _, pt := range [][2]float64{{seg.X0, seg.Y0}, {seg.X1, seg.Y1}} {
			if !haveBounds {
				xMin, xMax = pt[0], pt[0]
				yMin, yMax = pt[1], pt[1]
				haveBounds = true
				continue
			}
			if pt[0] < xMin {
				xMin = pt[0]
			}
			if pt[0] > xMax {
				xMax = pt[0]
			}
			if pt[1] < yMin {
				yMin = pt[1]
			}
			if pt[1] > yMax {
				yMax = pt[1]
			}
		}
	}
	if !haveBounds || horiz < 2 {
		return false
	}
	if xMax-xMin > 24 || yMax-yMin > 12 {
		return false
	}
	nearest := math.Round(yMin)
	return yMin > nearest && yMin-nearest <= eps
}

// fillNoAARows is the non-AA branch (Splash.cc:2429-2447). Iterates the
// scanner's iterator and emits drawSpan for each coalesced inside-span.
func (s *Splash) fillNoAARows(pipe *pipe, scanner *xpath.Scanner, clip *xpath.Clip, xMinI, yMinI, xMaxI, yMaxI int) {
	for y := yMinI; y <= yMaxI; y++ {
		it := scanner.Iterator(y)
		for {
			x0, x1, ok := it.NextSpan()
			if !ok {
				break
			}
			if x0 < xMinI {
				x0 = xMinI
			}
			if x1 > xMaxI {
				x1 = xMaxI
			}
			if x0 > x1 {
				continue
			}
			// Optional clip span test (Splash.cc:2443).
			if clip != nil {
				switch clip.TestSpan(x0, x1, y) {
				case xpath.ClipAllOutside:
					continue
				case xpath.ClipPartial:
					s.drawSpanPipeClipped(pipe, clip, x0, x1, y)
					continue
				}
			}
			s.drawSpanPipe(pipe, x0, x1, y)
		}
	}
}

// drawSpanPipe runs the pipe across [x0..x1] at row y for the non-AA branch
// (Splash.cc:1351-1376 noClip variant). Used by fillNoAARows.
func (s *Splash) drawSpanPipe(p *pipe, x0, x1, y int) {
	s.pipeSetXY(p, x0, y)
	for x := x0; x <= x1; x++ {
		p.run(p)
	}
}

// drawSpanPipeClipped mirrors Splash::drawSpan(noClip=false), testing every
// pixel in a partial clip span and advancing the pipe over clipped-out pixels.
func (s *Splash) drawSpanPipeClipped(p *pipe, clip *xpath.Clip, x0, x1, y int) {
	s.pipeSetXY(p, x0, y)
	for x := x0; x <= x1; x++ {
		if clip.Test(x, y) {
			p.run(p)
		} else {
			s.pipeIncX(p)
		}
	}
}

// maybeInjectFillRectHints implements the stroke-adjust filled-rectangle hint
// injection from Splash.cc:2343-2354. Mutates p in place.
//
// Conditions (all required):
//   - state.strokeAdjust is true
//   - p has no existing hints
//   - either:
//     (a) length == 4 AND first point is NOT closed AND points 1,2 are NOT last
//     → close(true) the path and add hints (0,2,0,4) and (1,3,0,4).
//     (b) length == 5 AND first point IS closed AND points 1,2,3 are NOT last
//     → just add hints (0,2,0,4) and (1,3,0,4).
//
// This snaps axis-aligned rectangle edges to integer columns/rows.
func (s *Splash) maybeInjectFillRectHints(p *xpath.Path) {
	if !s.state.strokeAdjust {
		return
	}
	if len(p.Hints()) > 0 {
		return
	}
	n := p.Length()
	if n == 4 {
		_, f0 := p.Point(0)
		_, f1 := p.Point(1)
		_, f2 := p.Point(2)
		if f0&pathFlagClosed == 0 && f1&pathFlagLast == 0 && f2&pathFlagLast == 0 {
			_ = p.Close(true)
			p.AddStrokeAdjustHint(0, 2, 0, 4)
			p.AddStrokeAdjustHint(1, 3, 0, 4)
		}
		return
	}
	if n == 5 {
		_, f0 := p.Point(0)
		_, f1 := p.Point(1)
		_, f2 := p.Point(2)
		_, f3 := p.Point(3)
		if f0&pathFlagClosed != 0 && f1&pathFlagLast == 0 && f2&pathFlagLast == 0 && f3&pathFlagLast == 0 {
			p.AddStrokeAdjustHint(0, 2, 0, 4)
			p.AddStrokeAdjustHint(1, 3, 0, 4)
		}
	}
}
