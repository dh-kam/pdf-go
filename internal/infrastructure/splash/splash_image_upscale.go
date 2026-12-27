package splash

import (
	"math"
	"sync"

	"github.com/dh-kam/pdf-go/internal/infrastructure/splash/xpath"
)

func (s *Splash) canDrawYupXupDirect(
	srcW, srcH, dstW, dstH int,
	sourceAlpha bool,
	postTransform postScaleRGBTransform,
	clipRes xpath.ClipResult,
	options imageDrawOptions,
) bool {
	return s != nil &&
		s.bitmap != nil &&
		s.bitmap.mode == ModeRGB8 &&
		!sourceAlpha &&
		postTransform == nil &&
		clipRes == xpath.ClipAllInside &&
		srcW > 0 &&
		srcH > 0 &&
		dstW > 0 &&
		dstH > 0 &&
		dstW >= srcW &&
		dstH >= srcH &&
		!shouldUseCenterMappedNearestUpscaleForImage(options, srcW, srcH)
}

func (s *Splash) drawYupXupDirect(
	src ImageSource,
	srcW, srcH, dstW, dstH, xDest, yDest int,
	clipRes xpath.ClipResult,
) error {
	xMap := make([]int, dstW)
	fillNearestUpscaleMap(xMap, srcW, dstW, false, 0)
	yMap := make([]int, dstH)
	fillNearestUpscaleMap(yMap, srcH, dstH, false, 0)

	lineBuf := make([]byte, srcW*3)
	lastSrcY := -1
	readLine := func(scaledY int) (int, error) {
		srcY := yMap[scaledY]
		if srcY == lastSrcY {
			return srcY, nil
		}
		if err := s.readImageRow(src, srcW, lineBuf, nil, srcY); err != nil {
			return srcY, err
		}
		lastSrcY = srcY
		return srcY, nil
	}
	sample := func(x int) Color {
		off := xMap[x] * 3
		return Color{lineBuf[off], lineBuf[off+1], lineBuf[off+2]}
	}
	return s.blitMappedRGBDirect(dstW, dstH, xDest, yDest, clipRes, readLine, sample, xMap)
}

func (s *Splash) canDrawYupXupBilinearDirect(
	srcW, srcH, dstW, dstH int,
	sourceAlpha bool,
	postTransform postScaleRGBTransform,
	clipRes xpath.ClipResult,
) bool {
	return s != nil &&
		s.bitmap != nil &&
		s.bitmap.mode == ModeRGB8 &&
		!sourceAlpha &&
		postTransform == nil &&
		// The direct blit performs no clip tests at all, so it is only valid
		// when the destination rect is entirely inside the clip. Partial
		// clips (e.g. a sub-pixel sliver path clip) must fall through to
		// scaleImage+blitImage, whose clipped blitters honor path scanners.
		clipRes == xpath.ClipAllInside &&
		srcW > 0 &&
		srcH > 0 &&
		dstW > 0 &&
		dstH > 0 &&
		dstW >= srcW &&
		dstH >= srcH
}

func (s *Splash) drawYupXupBilinearDirect(
	src ImageSource,
	srcW, srcH, dstW, dstH, xDest, yDest int,
	options imageDrawOptions,
) error {
	const nComps = 3
	srcBuf := make([]byte, (srcW+1)*nComps)
	lineBuf1 := make([]byte, dstW*nComps)
	lineBuf2 := make([]byte, dstW*nComps)
	// Poppler origin phase (see scaleImageYupXupBilinearWithOptions).
	expandPlan := newPopplerOriginExpandRowPlan(srcW, dstW)

	yStep := float64(srcH) / float64(dstH)
	ySrc := 0.0
	currentSrcRow := -1
	rowIdx := 0

	if err := s.readImageRow(src, srcW, srcBuf[:srcW*nComps], nil, rowIdx); err != nil {
		return err
	}
	rowIdx++
	expandRowWithPlan(srcBuf, lineBuf2, nComps, expandPlan)

	alphaIn := byte(Round(s.state.fillAlpha * 255))
	p := imagePipePool.Get().(*pipe)
	s.pipeInit(p, xDest, yDest, nil, &Color{}, alphaIn, false, false)
	defer func() {
		*p = pipe{}
		imagePipePool.Put(p)
	}()

	for y := 0; y < dstH; y++ {
		ySrcClamped := ySrc
		if ySrcClamped < 0 {
			ySrcClamped = 0
		}
		yInt, yFrac := math.Modf(ySrcClamped)
		for int(yInt) > currentSrcRow {
			currentSrcRow++
			copy(lineBuf1, lineBuf2)
			if currentSrcRow < srcH-1 {
				if err := s.readImageRow(src, srcW, srcBuf[:srcW*nComps], nil, rowIdx); err != nil {
					return err
				}
				rowIdx++
				expandRowWithPlan(srcBuf, lineBuf2, nComps, expandPlan)
			}
		}

		yWeight0 := 1.0 - yFrac
		s.pipeSetXY(p, xDest, yDest+y)
		srcOff := 0
		for x := 0; x < dstW; x++ {
			c := Color{
				byte(float64(lineBuf1[srcOff])*yWeight0 + float64(lineBuf2[srcOff])*yFrac),
				byte(float64(lineBuf1[srcOff+1])*yWeight0 + float64(lineBuf2[srcOff+1])*yFrac),
				byte(float64(lineBuf1[srcOff+2])*yWeight0 + float64(lineBuf2[srcOff+2])*yFrac),
			}
			p.cSrc = c
			p.run(p)
			srcOff += nComps
		}
		ySrc += yStep
	}
	return nil
}

func (s *Splash) blitMappedRGBDirect(
	dstW, dstH, xDest, yDest int,
	clipRes xpath.ClipResult,
	readLine func(int) (int, error),
	sample func(int) Color,
	xMap []int,
) error {
	x0, y0 := 0, 0
	x1, y1 := dstW, dstH
	clip, _ := s.state.clip.(*xpath.Clip)
	if clipRes != xpath.ClipAllInside {
		if clip != nil && clip.HasPathClip() {
			x0, x1 = dstW, dstW
			y0, y1 = dstH, dstH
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
		if err := s.blitCenterMappedNearestDirectRect(x0, y0, x1, y1, xDest, yDest, readLine, sample, xMap); err != nil {
			return err
		}
	}

	if clipRes == xpath.ClipAllInside {
		return nil
	}
	if y0 > 0 {
		if err := s.blitCenterMappedNearestDirectClipped(0, 0, xDest, yDest, dstW, y0, readLine, sample, xMap); err != nil {
			return err
		}
	}
	if y1 < dstH {
		if err := s.blitCenterMappedNearestDirectClipped(0, y1, xDest, yDest+y1, dstW, dstH-y1, readLine, sample, xMap); err != nil {
			return err
		}
	}
	if x0 > 0 && y0 < y1 {
		if err := s.blitCenterMappedNearestDirectClipped(0, y0, xDest, yDest+y0, x0, y1-y0, readLine, sample, xMap); err != nil {
			return err
		}
	}
	if x1 < dstW && y0 < y1 {
		if err := s.blitCenterMappedNearestDirectClipped(x1, y0, xDest+x1, yDest+y0, dstW-x1, y1-y0, readLine, sample, xMap); err != nil {
			return err
		}
	}
	return nil
}

// scaleImageYupXup — both grow nearest/box (Splash.cc:4542).
func (s *Splash) scaleImageYupXup(src ImageSource, srcW, srcH, dstW, dstH int, dest *Bitmap) error {
	nComps := nCompsForMode(s.bitmap.mode)
	hasAlpha := dest.alpha != nil
	bpp := bytesPerPixel(dest.mode)

	yp := dstH / srcH
	yq := dstH % srcH
	xp := dstW / srcW
	xq := dstW % srcW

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
				pix[c] = uint32(lineBuf[x*nComps+c])
			}
			for i := 0; i < yStep; i++ {
				for j := 0; j < xStep; j++ {
					off := destRowBase + (i*dstW+xx+j)*bpp
					writePixel(dest.data, off, dest.mode, pix[:])
				}
			}
			if hasAlpha {
				a := alphaLine[x]
				for i := 0; i < yStep; i++ {
					for j := 0; j < xStep; j++ {
						dest.alpha[destAlphaRowBase+i*dstW+xx+j] = a
					}
				}
			}
			xx += xStep
		}
		destRowBase += yStep * dstW * bpp
		if hasAlpha {
			destAlphaRowBase += yStep * dstW
		}
	}
	return nil
}

func (s *Splash) scaleImageYupXupWithOptions(src ImageSource, srcW, srcH, dstW, dstH int, dest *Bitmap, options imageDrawOptions) error {
	if shouldUseCenterMappedNearestUpscaleForImage(options, srcW, srcH) {
		return s.scaleImageYupXupCenterMapped(src, srcW, srcH, dstW, dstH, dest)
	}
	return s.scaleImageYupXup(src, srcW, srcH, dstW, dstH, dest)
}

func shouldUseCenterMappedNearestUpscaleForImage(options imageDrawOptions, srcW, srcH int) bool {
	if !options.centerMappedNearestUpscale {
		return false
	}
	return srcW >= 300 && srcH >= 200
}

func (s *Splash) canDrawCenterMappedNearestDirect(srcW, srcH, dstW, dstH int, sourceAlpha bool, options imageDrawOptions, clipRes xpath.ClipResult) bool {
	return s != nil &&
		s.bitmap != nil &&
		s.bitmap.mode == ModeRGB8 &&
		!sourceAlpha &&
		clipRes != xpath.ClipAllOutside &&
		dstW >= srcW &&
		dstH >= srcH &&
		shouldUseCenterMappedNearestUpscaleForImage(options, srcW, srcH) &&
		!isImageInterpolationRequiredWithOptions(srcW, srcH, dstW, dstH, false, shouldDisableRequiredInterpolationForImage(options, srcW, srcH))
}

func (s *Splash) drawCenterMappedNearestDirect(
	src ImageSource,
	srcW, srcH, dstW, dstH, xDest, yDest int,
	clipRes xpath.ClipResult,
	postTransform postScaleRGBTransform,
) error {
	if dstW <= 0 || dstH <= 0 || srcW <= 0 || srcH <= 0 {
		return ErrZeroImage
	}
	lineBuf := make([]byte, srcW*3)
	xMap := make([]int, dstW)
	fillNearestUpscaleMap(xMap, srcW, dstW, true, 0)

	lastSrcY := -1
	readLine := func(y int) (int, error) {
		srcY := centerMappedNearestSourceIndex(y, srcH, dstH)
		if srcY != lastSrcY {
			if err := s.readImageRow(src, srcW, lineBuf, nil, srcY); err != nil {
				return srcY, err
			}
			lastSrcY = srcY
		}
		return srcY, nil
	}
	sample := func(x int) Color {
		srcOff := xMap[x] * 3
		c := Color{lineBuf[srcOff], lineBuf[srcOff+1], lineBuf[srcOff+2]}
		if postTransform != nil {
			c[0], c[1], c[2] = postTransform(c[0], c[1], c[2])
		}
		return c
	}

	x0, y0 := 0, 0
	x1, y1 := dstW, dstH
	clip, _ := s.state.clip.(*xpath.Clip)
	if clipRes != xpath.ClipAllInside {
		if clip != nil && clip.HasPathClip() {
			x0, x1 = dstW, dstW
			y0, y1 = dstH, dstH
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
		if err := s.blitCenterMappedNearestDirectRect(x0, y0, x1, y1, xDest, yDest, readLine, sample, xMap); err != nil {
			return err
		}
	}

	if clipRes == xpath.ClipAllInside {
		return nil
	}
	if y0 > 0 {
		if err := s.blitCenterMappedNearestDirectClipped(0, 0, xDest, yDest, dstW, y0, readLine, sample, xMap); err != nil {
			return err
		}
	}
	if y1 < dstH {
		if err := s.blitCenterMappedNearestDirectClipped(0, y1, xDest, yDest+y1, dstW, dstH-y1, readLine, sample, xMap); err != nil {
			return err
		}
	}
	if x0 > 0 && y0 < y1 {
		if err := s.blitCenterMappedNearestDirectClipped(0, y0, xDest, yDest+y0, x0, y1-y0, readLine, sample, xMap); err != nil {
			return err
		}
	}
	if x1 < dstW && y0 < y1 {
		if err := s.blitCenterMappedNearestDirectClipped(x1, y0, xDest+x1, yDest+y0, dstW-x1, y1-y0, readLine, sample, xMap); err != nil {
			return err
		}
	}
	return nil
}

func (s *Splash) blitCenterMappedNearestDirectRect(
	x0, y0, x1, y1, xDest, yDest int,
	readLine func(int) (int, error),
	sample func(int) Color,
	xMap []int,
) error {
	alphaIn := byte(Round(s.state.fillAlpha * 255))
	p := imagePipePool.Get().(*pipe)
	s.pipeInit(p, xDest+x0, yDest+y0, nil, &Color{}, alphaIn, false, false)
	for y := y0; y < y1; y++ {
		if _, err := readLine(y); err != nil {
			*p = pipe{}
			imagePipePool.Put(p)
			return err
		}
		s.pipeSetXY(p, xDest+x0, yDest+y)
		for x := x0; x < x1; x++ {
			c := sample(x)
			p.cSrc = c
			p.run(p)
		}
	}
	*p = pipe{}
	imagePipePool.Put(p)
	return nil
}

func (s *Splash) blitCenterMappedNearestDirectClipped(
	xSrc, ySrc, xDest, yDest, w, h int,
	readLine func(int) (int, error),
	sample func(int) Color,
	xMap []int,
) error {
	if w <= 0 || h <= 0 {
		return nil
	}
	if s.vectorAA {
		return s.blitCenterMappedNearestDirectClippedAA(xSrc, ySrc, xDest, yDest, w, h, readLine, sample, xMap)
	}
	return s.blitCenterMappedNearestDirectClippedNoAA(xSrc, ySrc, xDest, yDest, w, h, readLine, sample, xMap)
}

func (s *Splash) blitCenterMappedNearestDirectClippedAA(
	xSrc, ySrc, xDest, yDest, w, h int,
	readLine func(int) (int, error),
	sample func(int) Color,
	xMap []int,
) error {
	clip, _ := s.state.clip.(*xpath.Clip)
	if clip == nil {
		return nil
	}
	_, clipYMin, _, clipYMax := clip.IntBounds()
	alphaIn := byte(Round(s.state.fillAlpha * 255))
	var p pipe
	s.pipeInit(&p, xDest, yDest, nil, &Color{}, alphaIn, true, false)

	rowSize := (s.bitmap.width*splashAASize + 7) >> 3
	aaLen := rowSize * splashAASize
	if len(s.aaBuf) < aaLen {
		s.aaBuf = make([]byte, aaLen)
	}

	for y := 0; y < h; y++ {
		scaledY := ySrc + y
		dy := yDest + y
		if dy < clipYMin || dy > clipYMax || dy < 0 || dy >= s.bitmap.height {
			continue
		}
		if _, err := readLine(scaledY); err != nil {
			return err
		}
		fillBitmapBytes(s.aaBuf[:aaLen], 0xff)
		_, _ = clip.ClipAALineFullWidth(dy, s.aaBuf, 0, s.bitmap.width-1, s.bitmap.width)

		for x := 0; x < w; x++ {
			scaledX := xSrc + x
			dx := xDest + x
			if dx < 0 || dx >= s.bitmap.width {
				continue
			}
			t := s.aaCoverageAt(dx, rowSize)
			if t == 0 {
				continue
			}
			shape := byte(s.aaGamma[t])
			if shape == 0 {
				continue
			}
			c := sample(scaledX)
			p.cSrc = c
			p.shape = shape
			s.pipeSetXY(&p, dx, dy)
			p.run(&p)
		}
	}
	return nil
}

func (s *Splash) blitCenterMappedNearestDirectClippedNoAA(
	xSrc, ySrc, xDest, yDest, w, h int,
	readLine func(int) (int, error),
	sample func(int) Color,
	xMap []int,
) error {
	clip, _ := s.state.clip.(*xpath.Clip)
	if clip == nil {
		return nil
	}
	alphaIn := byte(Round(s.state.fillAlpha * 255))
	var p pipe
	s.pipeInit(&p, xDest, yDest, nil, &Color{}, alphaIn, false, false)
	for y := 0; y < h; y++ {
		scaledY := ySrc + y
		dy := yDest + y
		if dy < 0 || dy >= s.bitmap.height {
			continue
		}
		if _, err := readLine(scaledY); err != nil {
			return err
		}
		for x := 0; x < w; x++ {
			scaledX := xSrc + x
			dx := xDest + x
			if dx < 0 || dx >= s.bitmap.width || !clip.Test(dx, dy) {
				continue
			}
			c := sample(scaledX)
			p.cSrc = c
			s.pipeSetXY(&p, dx, dy)
			p.run(&p)
		}
	}
	return nil
}

func (s *Splash) scaleImageYupXupCenterMapped(src ImageSource, srcW, srcH, dstW, dstH int, dest *Bitmap) error {
	return s.scaleImageYupXupMapped(src, srcW, srcH, dstW, dstH, dest, true, true, 0)
}

func (s *Splash) scaleImageYupXupMapped(src ImageSource, srcW, srcH, dstW, dstH int, dest *Bitmap, centerX, centerY bool, yDelta int) error {
	nComps := nCompsForMode(s.bitmap.mode)
	hasAlpha := dest.alpha != nil
	bpp := bytesPerPixel(dest.mode)
	buffers := acquireImageScaleBuffers(srcW*nComps, 0, 0)
	defer releaseImageScaleBuffers(buffers)
	lineBuf := buffers.line
	var alphaLine []byte
	if hasAlpha {
		alphaLine = make([]byte, srcW)
	}
	xMap := make([]int, dstW)
	fillNearestUpscaleMap(xMap, srcW, dstW, centerX, 0)
	yMap := make([]int, dstH)
	fillNearestUpscaleMap(yMap, srcH, dstH, centerY, yDelta)
	lastSrcY := -1
	for y := 0; y < dstH; y++ {
		srcY := yMap[y]
		if srcY != lastSrcY {
			if err := s.readImageRow(src, srcW, lineBuf, alphaLine, srcY); err != nil {
				return err
			}
			lastSrcY = srcY
		}
		destOff := y * dstW * bpp
		destAlphaOff := y * dstW
		for x := 0; x < dstW; x++ {
			srcX := xMap[x]
			var pix [splashMaxColorComps]uint32
			for c := 0; c < nComps; c++ {
				pix[c] = uint32(lineBuf[srcX*nComps+c])
			}
			writePixel(dest.data, destOff, dest.mode, pix[:])
			destOff += bpp
			if hasAlpha {
				dest.alpha[destAlphaOff] = alphaLine[srcX]
				destAlphaOff++
			}
		}
	}
	return nil
}

func fillNearestUpscaleMap(dstToSrc []int, srcSize, dstSize int, center bool, delta int) {
	if len(dstToSrc) == 0 {
		return
	}
	if center {
		for dst := range dstToSrc {
			src := centerMappedNearestSourceIndex(dst, srcSize, dstSize) + delta
			if src < 0 {
				src = 0
			} else if src >= srcSize {
				src = srcSize - 1
			}
			dstToSrc[dst] = src
		}
		return
	}
	if srcSize <= 0 {
		for dst := range dstToSrc {
			dstToSrc[dst] = 0
		}
		return
	}
	xp := dstSize / srcSize
	xq := dstSize % srcSize
	xt := 0
	dst := 0
	for src := 0; src < srcSize && dst < len(dstToSrc); src++ {
		step := xp
		xt += xq
		if xt >= srcSize {
			xt -= srcSize
			step++
		}
		for i := 0; i < step && dst < len(dstToSrc); i++ {
			v := src + delta
			if v < 0 {
				v = 0
			} else if v >= srcSize {
				v = srcSize - 1
			}
			dstToSrc[dst] = v
			dst++
		}
	}
	for dst < len(dstToSrc) {
		dstToSrc[dst] = srcSize - 1
		dst++
	}
}

func centerMappedNearestSourceIndex(dst, srcSize, dstSize int) int {
	if srcSize <= 1 || dstSize <= 1 {
		return 0
	}
	src := ((2*dst + 1) * srcSize) / (2 * dstSize)
	if src < 0 {
		return 0
	}
	if src >= srcSize {
		return srcSize - 1
	}
	return src
}

// expandRow expands one srcWidth row to scaledWidth via linear interpolation
// (Splash.cc:4697). srcBuf must have one extra pixel of slack at index srcWidth.
func expandRow(srcBuf, dstBuf []byte, srcWidth, scaledWidth, nComps int) {
	expandRowWithPlan(srcBuf, dstBuf, nComps, newExpandRowPlan(srcWidth, scaledWidth))
}

type expandTap struct {
	srcIndex int32
	frac     float64
	weight0  float64
}

type expandRowPlan struct {
	srcWidth    int
	scaledWidth int
	taps        []expandTap
	pooled      bool
}

const maxPooledExpandPlanTaps = 16384

var expandRowPlanPool = sync.Pool{
	New: func() any { return new([]expandTap) },
}

func (p *expandRowPlan) release() {
	if p == nil || !p.pooled || p.taps == nil {
		return
	}
	if cap(p.taps) <= maxPooledExpandPlanTaps {
		buf := p.taps[:0]
		expandRowPlanPool.Put(&buf)
	}
	p.taps = nil
	p.pooled = false
}

func newExpandRowPlan(srcWidth, scaledWidth int) expandRowPlan {
	if srcWidth == 0 || scaledWidth == 0 {
		return expandRowPlan{}
	}
	xStep := float64(srcWidth) / float64(scaledWidth)
	return newExpandRowPlanWithStart(srcWidth, scaledWidth, 0.5*xStep-0.5)
}

func newPopplerOriginExpandRowPlan(srcWidth, scaledWidth int) expandRowPlan {
	return newExpandRowPlanWithStart(srcWidth, scaledWidth, 0)
}

func newExpandRowPlanWithStart(srcWidth, scaledWidth int, xSrc float64) expandRowPlan {
	if srcWidth == 0 || scaledWidth == 0 {
		return expandRowPlan{}
	}
	xStep := float64(srcWidth) / float64(scaledWidth)
	var taps []expandTap
	pooled := false
	if scaledWidth <= maxPooledExpandPlanTaps {
		bp := expandRowPlanPool.Get().(*[]expandTap)
		if cap(*bp) >= scaledWidth {
			taps = (*bp)[:scaledWidth]
		} else {
			taps = make([]expandTap, scaledWidth)
		}
		pooled = true
	} else {
		taps = make([]expandTap, scaledWidth)
	}
	for x := 0; x < scaledWidth; x++ {
		xSrcClamped := xSrc
		if xSrcClamped < 0 {
			xSrcClamped = 0
		}
		xInt, xFrac := math.Modf(xSrcClamped)
		taps[x] = expandTap{
			srcIndex: int32(xInt),
			frac:     xFrac,
			weight0:  1.0 - xFrac,
		}
		xSrc += xStep
	}
	return expandRowPlan{
		srcWidth:    srcWidth,
		scaledWidth: scaledWidth,
		taps:        taps,
		pooled:      pooled,
	}
}

func expandRowWithPlan(srcBuf, dstBuf []byte, nComps int, plan expandRowPlan) {
	srcWidth := plan.srcWidth
	scaledWidth := plan.scaledWidth
	if srcWidth == 0 || scaledWidth == 0 {
		return
	}
	// pad slot equal to last pixel (Splash.cc:4707).
	for i := 0; i < nComps; i++ {
		srcBuf[srcWidth*nComps+i] = srcBuf[(srcWidth-1)*nComps+i]
	}
	taps := plan.taps[:scaledWidth]
	switch nComps {
	case 1:
		dst := dstBuf[:scaledWidth]
		prevIdx := int32(-1)
		var f0, f1 float64
		for x := 0; x < scaledWidth; x++ {
			tap := taps[x]
			if tap.srcIndex != prevIdx {
				prevIdx = tap.srcIndex
				p := int(prevIdx)
				f0 = float64(srcBuf[p])
				f1 = float64(srcBuf[p+1])
			}
			dst[x] = byte(f0*tap.weight0 + f1*tap.frac)
		}
	case 3:
		dst := dstBuf[:scaledWidth*3]
		_ = dst[scaledWidth*3-1]
		dstOff := 0
		prevIdx := int32(-1)
		var r0, g0, b0, r1, g1, b1 float64
		for x := 0; x < scaledWidth; x++ {
			tap := taps[x]
			if tap.srcIndex != prevIdx {
				prevIdx = tap.srcIndex
				srcOff := int(prevIdx) * 3
				r0 = float64(srcBuf[srcOff])
				g0 = float64(srcBuf[srcOff+1])
				b0 = float64(srcBuf[srcOff+2])
				r1 = float64(srcBuf[srcOff+3])
				g1 = float64(srcBuf[srcOff+4])
				b1 = float64(srcBuf[srcOff+5])
			}
			w0 := tap.weight0
			xf := tap.frac
			dst[dstOff] = byte(r0*w0 + r1*xf)
			dst[dstOff+1] = byte(g0*w0 + g1*xf)
			dst[dstOff+2] = byte(b0*w0 + b1*xf)
			dstOff += 3
		}
	default:
		for x := 0; x < scaledWidth; x++ {
			tap := taps[x]
			srcOff := nComps * int(tap.srcIndex)
			dstOff := nComps * x
			nextOff := srcOff + nComps
			for c := 0; c < nComps; c++ {
				dstBuf[dstOff+c] = byte(float64(srcBuf[srcOff+c])*tap.weight0 + float64(srcBuf[nextOff+c])*tap.frac)
			}
		}
	}
}

// scaleImageYupXupBilinear — both grow with bilinear interpolation (Splash.cc:4722).
//
// CRITICAL last-row clamp: when currentSrcRow reaches srcH-1 the kernel must
// NOT read another row past the source. lineBuf2 retains the previous (last
// valid) data, providing the row of "padding" the interpolation needs. This
// matches Splash.cc:4771 and is required by memory bilinear_lastrow_clamp_2026_04_26.
func (s *Splash) scaleImageYupXupBilinear(src ImageSource, srcW, srcH, dstW, dstH int, dest *Bitmap) error {
	return s.scaleImageYupXupBilinearWithOptions(src, srcW, srcH, dstW, dstH, dest, imageDrawOptions{})
}

func (s *Splash) scaleImageYupXupBilinearWithOptions(src ImageSource, srcW, srcH, dstW, dstH int, dest *Bitmap, options imageDrawOptions) error {
	if srcW < 1 || srcH < 1 {
		return ErrZeroImage
	}
	nComps := nCompsForMode(s.bitmap.mode)
	hasAlpha := dest.alpha != nil
	bpp := bytesPerPixel(dest.mode)

	srcBuf := acquireGroupBuf((srcW+1)*nComps, false)
	defer releaseGroupBuf(srcBuf)
	origLineBuf1 := acquireGroupBuf(dstW*nComps, false)
	defer releaseGroupBuf(origLineBuf1)
	origLineBuf2 := acquireGroupBuf(dstW*nComps, false)
	defer releaseGroupBuf(origLineBuf2)
	lineBuf1 := origLineBuf1
	lineBuf2 := origLineBuf2
	var alphaSrcBuf, origAlphaBuf1, origAlphaBuf2, alphaLineBuf1, alphaLineBuf2 []byte
	if hasAlpha {
		alphaSrcBuf = acquireGroupBuf(srcW+1, false)
		defer releaseGroupBuf(alphaSrcBuf)
		origAlphaBuf1 = acquireGroupBuf(dstW, false)
		defer releaseGroupBuf(origAlphaBuf1)
		origAlphaBuf2 = acquireGroupBuf(dstW, false)
		defer releaseGroupBuf(origAlphaBuf2)
		alphaLineBuf1 = origAlphaBuf1
		alphaLineBuf2 = origAlphaBuf2
	}
	// Poppler's scaleImageYupXupBilinear uses origin phase (Splash.cc:4700/4747:
	// xSrc=0, ySrc=0). Center phase (0.5*step-0.5) diverges for non-trivial
	// scales, so origin phase is the unconditional default.
	expandPlan := newPopplerOriginExpandRowPlan(srcW, dstW)
	defer expandPlan.release()

	yStep := float64(srcH) / float64(dstH)
	ySrc := 0.0
	currentSrcRow := -1
	rowIdx := 0

	if err := s.readImageRow(src, srcW, srcBuf[:srcW*nComps], alphaSrcBuf, rowIdx); err != nil {
		return err
	}
	rowIdx++
	expandRowWithPlan(srcBuf, lineBuf2, nComps, expandPlan)
	if hasAlpha {
		expandRowWithPlan(alphaSrcBuf, alphaLineBuf2, 1, expandPlan)
	}

	var w0LUT, w1LUT [256]float64
	for y := 0; y < dstH; y++ {
		ySrcClamped := ySrc
		if ySrcClamped < 0 {
			ySrcClamped = 0
		}
		yInt, yFrac := math.Modf(ySrcClamped)
		for int(yInt) > currentSrcRow {
			currentSrcRow++
			// last-row clamp: only swap and fetch the next row when not yet at
			// the final source row. At srcH-1, alias lineBuf1 = lineBuf2 (zero
			// copy) so both rows point to the final valid row without reviving
			// srcH-2. Splash.cc:4771; memory bilinear_lastrow_clamp_2026_04_26.
			if currentSrcRow < srcH-1 {
				lineBuf1, lineBuf2 = lineBuf2, lineBuf1
				if hasAlpha {
					alphaLineBuf1, alphaLineBuf2 = alphaLineBuf2, alphaLineBuf1
				}
				if err := s.readImageRow(src, srcW, srcBuf[:srcW*nComps], alphaSrcBuf, rowIdx); err != nil {
					return err
				}
				rowIdx++
				expandRowWithPlan(srcBuf, lineBuf2, nComps, expandPlan)
				if hasAlpha {
					expandRowWithPlan(alphaSrcBuf, alphaLineBuf2, 1, expandPlan)
				}
			} else {
				lineBuf1 = lineBuf2
				if hasAlpha {
					alphaLineBuf1 = alphaLineBuf2
				}
			}
		}

		yWeight0 := 1.0 - yFrac
		if dest.mode == ModeRGB8 {
			rowBytes := dstW * 3
			dstRow := dest.data[y*rowBytes : y*rowBytes+rowBytes]
			if yFrac == 0 {
				copy(dstRow, lineBuf1[:rowBytes])
				if hasAlpha {
					copy(dest.alpha[y*dstW:y*dstW+dstW], alphaLineBuf1[:dstW])
				}
			} else if dstW >= 64 {
				// Precompute 256-entry float64 product tables once per row: replaces
				// 2x CVTSI2SD + 2x MULSD per byte with 2x L1 loads + 1x ADDSD and
				// keeps IEEE-754 rounding bit-identical to x86-64 Poppler (non-FMA).
				for i := 0; i < 256; i++ {
					fi := float64(i)
					w0LUT[i] = fi * yWeight0
					w1LUT[i] = fi * yFrac
				}
				l1 := lineBuf1[:rowBytes]
				l2 := lineBuf2[:rowBytes]
				_ = l1[rowBytes-1]
				_ = l2[rowBytes-1]
				_ = dstRow[rowBytes-1]
				if !hasAlpha {
					off := 0
					for ; off+12 <= rowBytes; off += 12 {
						dstRow[off+0] = byte(w0LUT[l1[off+0]] + w1LUT[l2[off+0]])
						dstRow[off+1] = byte(w0LUT[l1[off+1]] + w1LUT[l2[off+1]])
						dstRow[off+2] = byte(w0LUT[l1[off+2]] + w1LUT[l2[off+2]])
						dstRow[off+3] = byte(w0LUT[l1[off+3]] + w1LUT[l2[off+3]])
						dstRow[off+4] = byte(w0LUT[l1[off+4]] + w1LUT[l2[off+4]])
						dstRow[off+5] = byte(w0LUT[l1[off+5]] + w1LUT[l2[off+5]])
						dstRow[off+6] = byte(w0LUT[l1[off+6]] + w1LUT[l2[off+6]])
						dstRow[off+7] = byte(w0LUT[l1[off+7]] + w1LUT[l2[off+7]])
						dstRow[off+8] = byte(w0LUT[l1[off+8]] + w1LUT[l2[off+8]])
						dstRow[off+9] = byte(w0LUT[l1[off+9]] + w1LUT[l2[off+9]])
						dstRow[off+10] = byte(w0LUT[l1[off+10]] + w1LUT[l2[off+10]])
						dstRow[off+11] = byte(w0LUT[l1[off+11]] + w1LUT[l2[off+11]])
					}
					for ; off < rowBytes; off++ {
						dstRow[off] = byte(w0LUT[l1[off]] + w1LUT[l2[off]])
					}
				} else {
					aDst := dest.alpha[y*dstW : y*dstW+dstW]
					_ = aDst[dstW-1]
					off := 0
					for x := 0; x < dstW; x++ {
						dstRow[off] = byte(w0LUT[l1[off]] + w1LUT[l2[off]])
						dstRow[off+1] = byte(w0LUT[l1[off+1]] + w1LUT[l2[off+1]])
						dstRow[off+2] = byte(w0LUT[l1[off+2]] + w1LUT[l2[off+2]])
						aDst[x] = byte(w0LUT[alphaLineBuf1[x]] + w1LUT[alphaLineBuf2[x]])
						off += 3
					}
				}
			} else if !hasAlpha {
				l1 := lineBuf1[:rowBytes]
				l2 := lineBuf2[:rowBytes]
				_ = l1[rowBytes-1]
				_ = l2[rowBytes-1]
				_ = dstRow[rowBytes-1]
				for off := 0; off < rowBytes; off += 3 {
					dstRow[off] = byte(float64(l1[off])*yWeight0 + float64(l2[off])*yFrac)
					dstRow[off+1] = byte(float64(l1[off+1])*yWeight0 + float64(l2[off+1])*yFrac)
					dstRow[off+2] = byte(float64(l1[off+2])*yWeight0 + float64(l2[off+2])*yFrac)
				}
			} else {
				l1 := lineBuf1[:rowBytes]
				l2 := lineBuf2[:rowBytes]
				aDst := dest.alpha[y*dstW : y*dstW+dstW]
				_ = l1[rowBytes-1]
				_ = l2[rowBytes-1]
				_ = dstRow[rowBytes-1]
				_ = aDst[dstW-1]
				off := 0
				for x := 0; x < dstW; x++ {
					dstRow[off] = byte(float64(l1[off])*yWeight0 + float64(l2[off])*yFrac)
					dstRow[off+1] = byte(float64(l1[off+1])*yWeight0 + float64(l2[off+1])*yFrac)
					dstRow[off+2] = byte(float64(l1[off+2])*yWeight0 + float64(l2[off+2])*yFrac)
					aDst[x] = byte(float64(alphaLineBuf1[x])*yWeight0 + float64(alphaLineBuf2[x])*yFrac)
					off += 3
				}
			}
		} else {
			for x := 0; x < dstW; x++ {
				var pix [splashMaxColorComps]uint32
				for i := 0; i < nComps; i++ {
					a := float64(lineBuf1[x*nComps+i])
					b := float64(lineBuf2[x*nComps+i])
					pix[i] = uint32(byte(a*yWeight0 + b*yFrac))
				}
				off := (y*dstW + x) * bpp
				writePixel(dest.data, off, dest.mode, pix[:])
				if hasAlpha {
					a := float64(alphaLineBuf1[x])
					b := float64(alphaLineBuf2[x])
					dest.alpha[y*dstW+x] = byte(a*yWeight0 + b*yFrac)
				}
			}
		}
		ySrc += yStep
	}
	return nil
}
