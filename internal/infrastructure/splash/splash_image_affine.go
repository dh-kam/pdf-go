package splash

import (
	"math"

	"github.com/dh-kam/pdf-go/internal/infrastructure/splash/xpath"
)

// arbitraryTransformImage rasterises a non-axis-aligned image via Poppler's
// three-section quadrilateral scan (Splash.cc:3750-4074).
func (s *Splash) arbitraryTransformImage(
	src ImageSource,
	srcW, srcH int,
	mat [6]float64,
	interpolate bool,
	sourceAlpha bool,
	postTransform postScaleRGBTransform,
	options imageDrawOptions,
) error {
	// four target-quad vertices (Splash.cc:3645-3652).
	vx := [4]float64{mat[4], mat[2] + mat[4], mat[0] + mat[2] + mat[4], mat[0] + mat[4]}
	vy := [4]float64{mat[5], mat[3] + mat[5], mat[1] + mat[3] + mat[5], mat[1] + mat[5]}

	// device bbox.
	xMin := imgCoordMungeLower(vx[0])
	xMax := imgCoordMungeUpper(vx[0])
	yMin := imgCoordMungeLower(vy[0])
	yMax := imgCoordMungeUpper(vy[0])
	for i := 1; i < 4; i++ {
		if t := imgCoordMungeLower(vx[i]); t < xMin {
			xMin = t
		}
		if t := imgCoordMungeUpper(vx[i]); t > xMax {
			xMax = t
		}
		if t := imgCoordMungeLower(vy[i]); t < yMin {
			yMin = t
		}
		if t := imgCoordMungeUpper(vy[i]); t > yMax {
			yMax = t
		}
	}
	clipRes := s.testRect(xMin, yMin, xMax, yMax)
	if clipRes == xpath.ClipAllOutside {
		return nil
	}

	// Compute scale factors as in Splash.cc:3798-3847.
	var scaledW, scaledH int
	if math.Abs(mat[0]) >= math.Abs(mat[1]) {
		scaledW = xMax - xMin
		scaledH = yMax - yMin
	} else {
		scaledW = yMax - yMin
		scaledH = xMax - xMin
	}
	if scaledH <= 1 || scaledW <= 1 {
		var t0, t1, th int
		if mat[0] >= 0 {
			t0 = imgCoordMungeUpper(mat[0]+mat[4]) - imgCoordMungeLower(mat[4])
		} else {
			t0 = imgCoordMungeUpper(mat[4]) - imgCoordMungeLower(mat[0]+mat[4])
		}
		if mat[1] >= 0 {
			t1 = imgCoordMungeUpper(mat[1]+mat[5]) - imgCoordMungeLower(mat[5])
		} else {
			t1 = imgCoordMungeUpper(mat[5]) - imgCoordMungeLower(mat[1]+mat[5])
		}
		scaledW = t0
		if t1 > scaledW {
			scaledW = t1
		}
		if mat[2] >= 0 {
			t0 = imgCoordMungeUpper(mat[2]+mat[4]) - imgCoordMungeLower(mat[4])
			if math.Abs(mat[1]) >= 1 {
				th = imgCoordMungeUpper(mat[2]) - imgCoordMungeLower(mat[0]*mat[3]/mat[1])
				if th > t0 {
					t0 = th
				}
			}
		} else {
			t0 = imgCoordMungeUpper(mat[4]) - imgCoordMungeLower(mat[2]+mat[4])
			if math.Abs(mat[1]) >= 1 {
				th = imgCoordMungeUpper(mat[0]*mat[3]/mat[1]) - imgCoordMungeLower(mat[2])
				if th > t0 {
					t0 = th
				}
			}
		}
		if mat[3] >= 0 {
			t1 = imgCoordMungeUpper(mat[3]+mat[5]) - imgCoordMungeLower(mat[5])
			if math.Abs(mat[0]) >= 1 {
				th = imgCoordMungeUpper(mat[3]) - imgCoordMungeLower(mat[1]*mat[2]/mat[0])
				if th > t1 {
					t1 = th
				}
			}
		} else {
			t1 = imgCoordMungeUpper(mat[5]) - imgCoordMungeLower(mat[3]+mat[5])
			if math.Abs(mat[0]) >= 1 {
				th = imgCoordMungeUpper(mat[1]*mat[2]/mat[0]) - imgCoordMungeLower(mat[3])
				if th > t1 {
					t1 = th
				}
			}
		}
		scaledH = t0
		if t1 > scaledH {
			scaledH = t1
		}
	}
	if scaledW == 0 {
		scaledW = 1
	}
	if scaledH == 0 {
		scaledH = 1
	}

	// Scale the source to the bbox-derived device resolution, passing the real
	// interpolate flag (Poppler Splash.cc:3851: scaledImg = scaleImage(src,
	// srcW, srcH, scaledWidth, scaledHeight, interpolate)). Poppler's
	// arbitraryTransformImage is a two-pass scale-then-nearest-warp — NOT a
	// one-pass bilinear warp — so we must NOT keep the source at 1:1 here.
	scaled, err := s.scaleImageWithSourceAlphaOptions(src, srcW, srcH, scaledW, scaledH, interpolate, sourceAlpha, options)
	if err != nil {
		return err
	}
	s.applyPostScaleRGBTransform(scaled, postTransform)

	// Compute the inverse of the (image→device) matrix in Poppler's exact
	// formulation (Splash.cc:3763-3776): first scale the linear part into
	// scaled-image space (r = mat/scaled), then invert THAT. The result maps
	// device points straight to scaled-image pixel coords, so the warp below
	// needs no ·sampleW/·sampleH re-scale, and every float op matches
	// Poppler's — deriving the same values in a different op-order flips
	// splashFloor at pixel boundaries on rotated images.
	r00 := mat[0] / float64(scaledW)
	r01 := mat[1] / float64(scaledW)
	r10 := mat[2] / float64(scaledH)
	r11 := mat[3] / float64(scaledH)
	det := r00*r11 - r01*r10
	if math.Abs(det) < 1e-6 {
		return nil
	}
	ir00 := r11 / det
	ir01 := -r01 / det
	ir10 := -r10 / det
	ir11 := r00 / det

	var sections [3]imageMaskSection
	i := 0
	if vy[1] < vy[i] {
		i = 1
	}
	if vy[2] < vy[i] {
		i = 2
	}
	if vy[3] < vy[i] {
		i = 3
	}
	if math.Abs(vy[i]-vy[(i+3)&3]) <= 0.000001 && vy[(i+3)&3] < vy[(i+1)&3] {
		i = (i + 3) & 3
	}
	nSections := 1
	if math.Abs(vy[i]-vy[(i+1)&3]) <= 0.000001 {
		sections[0].y0 = imgCoordMungeLower(vy[i])
		sections[0].y1 = imgCoordMungeUpper(vy[(i+2)&3]) - 1
		if vx[i] < vx[(i+1)&3] {
			sections[0].ia0 = i
			sections[0].ia1 = (i + 3) & 3
			sections[0].ib0 = (i + 1) & 3
			sections[0].ib1 = (i + 2) & 3
		} else {
			sections[0].ia0 = (i + 1) & 3
			sections[0].ia1 = (i + 2) & 3
			sections[0].ib0 = i
			sections[0].ib1 = (i + 3) & 3
		}
	} else {
		sections[0].y0 = imgCoordMungeLower(vy[i])
		sections[2].y1 = imgCoordMungeUpper(vy[(i+2)&3]) - 1
		sections[0].ia0 = i
		sections[0].ib0 = i
		sections[2].ia1 = (i + 2) & 3
		sections[2].ib1 = (i + 2) & 3
		if vx[(i+1)&3] < vx[(i+3)&3] {
			sections[0].ia1 = (i + 1) & 3
			sections[2].ia0 = (i + 1) & 3
			sections[0].ib1 = (i + 3) & 3
			sections[2].ib0 = (i + 3) & 3
		} else {
			sections[0].ia1 = (i + 3) & 3
			sections[2].ia0 = (i + 3) & 3
			sections[0].ib1 = (i + 1) & 3
			sections[2].ib0 = (i + 1) & 3
		}
		if vy[(i+1)&3] < vy[(i+3)&3] {
			sections[1].y0 = imgCoordMungeLower(vy[(i+1)&3])
			sections[2].y0 = imgCoordMungeUpper(vy[(i+3)&3])
			if vx[(i+1)&3] < vx[(i+3)&3] {
				sections[1].ia0 = (i + 1) & 3
				sections[1].ia1 = (i + 2) & 3
				sections[1].ib0 = i
				sections[1].ib1 = (i + 3) & 3
			} else {
				sections[1].ia0 = i
				sections[1].ia1 = (i + 3) & 3
				sections[1].ib0 = (i + 1) & 3
				sections[1].ib1 = (i + 2) & 3
			}
		} else {
			sections[1].y0 = imgCoordMungeLower(vy[(i+3)&3])
			sections[2].y0 = imgCoordMungeUpper(vy[(i+1)&3])
			if vx[(i+1)&3] < vx[(i+3)&3] {
				sections[1].ia0 = i
				sections[1].ia1 = (i + 1) & 3
				sections[1].ib0 = (i + 3) & 3
				sections[1].ib1 = (i + 2) & 3
			} else {
				sections[1].ia0 = (i + 3) & 3
				sections[1].ia1 = (i + 2) & 3
				sections[1].ib0 = i
				sections[1].ib1 = (i + 1) & 3
			}
		}
		sections[0].y1 = sections[1].y0 - 1
		sections[1].y1 = sections[2].y0 - 1
		nSections = 3
	}
	for j := 0; j < nSections; j++ {
		sec := &sections[j]
		sec.xa0 = vx[sec.ia0]
		sec.ya0 = vy[sec.ia0]
		sec.xa1 = vx[sec.ia1]
		sec.ya1 = vy[sec.ia1]
		sec.xb0 = vx[sec.ib0]
		sec.yb0 = vy[sec.ib0]
		sec.xb1 = vx[sec.ib1]
		sec.yb1 = vy[sec.ib1]
		sec.dxdya = (sec.xa1 - sec.xa0) / (sec.ya1 - sec.ya0)
		sec.dxdyb = (sec.xb1 - sec.xb0) / (sec.yb1 - sec.yb0)
	}

	sampleW := scaled.width
	sampleH := scaled.height
	if sampleW <= 0 || sampleH <= 0 {
		return nil
	}
	bpp := bytesPerPixel(scaled.mode)
	hasAlpha := scaled.alpha != nil
	alphaIn := byte(Round(s.state.fillAlpha * 255))
	var p pipe
	usesShape := hasAlpha || (s.vectorAA && clipRes != xpath.ClipAllInside)
	s.pipeInit(&p, 0, 0, nil, &Color{}, alphaIn, usesShape, false)
	clip, _ := s.state.clip.(*xpath.Clip)
	rowSize := (s.bitmap.width*splashAASize + 7) >> 3
	aaLen := rowSize * splashAASize
	if s.vectorAA && clipRes != xpath.ClipAllInside && len(s.aaBuf) < aaLen {
		s.aaBuf = make([]byte, aaLen)
	}

	if nSections == 1 {
		if sections[0].y0 == sections[0].y1 {
			sections[0].y1++
			clipRes = xpath.ClipPartial
		}
	} else if sections[0].y0 == sections[2].y1 {
		sections[1].y1++
		clipRes = xpath.ClipPartial
	}

	for j := 0; j < nSections; j++ {
		sec := sections[j]
		for y := sec.y0; y <= sec.y1; y++ {
			// Poppler samples the section edges at the row CENTER
			// (Splash.cc:3903: xa0 + (y + 0.5 - ya0) * dxdya). Omitting the
			// +0.5 is invisible for axis-aligned quads (dxdy = 0) but shifts
			// every span boundary of a ROTATED image by half a row.
			xa := imgCoordMungeLower(sec.xa0 + (float64(y)+0.5-sec.ya0)*sec.dxdya)
			if xa < 0 {
				xa = 0
			}
			xb := imgCoordMungeUpper(sec.xb0 + (float64(y)+0.5-sec.yb0)*sec.dxdyb)
			if xa == xb {
				xb++
			}
			if clipRes == xpath.ClipAllInside && xb > s.bitmap.width {
				xb = s.bitmap.width
			}
			clipRes2 := clipRes
			if clipRes != xpath.ClipAllInside && clip != nil {
				clipRes2 = clip.TestSpan(xa, xb-1, y)
			}
			aaReady := false
			if s.vectorAA && clipRes2 != xpath.ClipAllInside && clip != nil {
				if y >= 0 && y < s.bitmap.height {
					for k := 0; k < aaLen; k++ {
						s.aaBuf[k] = 0xff
					}
					clip.ClipAALineFullWidth(y, s.aaBuf, 0, s.bitmap.width-1, s.bitmap.width)
					aaReady = true
				}
			}
			for x := xa; x < xb; x++ {
				if x < 0 || x >= s.bitmap.width || y < 0 || y >= s.bitmap.height {
					continue
				}
				fx := float64(x) + 0.5
				fy := float64(y) + 0.5

				var c Color
				shape := byte(255)

				// Nearest-neighbor warp of the scaled bitmap (Poppler
				// Splash.cc:3920-3923): map (x+0.5, y+0.5) back to the scaled
				// image with Poppler's exact expression — translation
				// subtracted BEFORE the multiply, no interpolation in the warp.
				// The bilinear case is handled by scaleImage above, which is
				// given the real interpolate flag.
				srcXf := (fx-mat[4])*ir00 + (fy-mat[5])*ir10
				srcYf := (fx-mat[4])*ir01 + (fy-mat[5])*ir11
				ix := int(math.Floor(srcXf))
				iy := int(math.Floor(srcYf))
				if ix < 0 {
					ix = 0
				} else if ix >= sampleW {
					ix = sampleW - 1
				}
				if iy < 0 {
					iy = 0
				} else if iy >= sampleH {
					iy = sampleH - 1
				}
				readScaledPixel(scaled.data, (iy*sampleW+ix)*bpp, scaled.mode, &c)
				if hasAlpha {
					shape = scaled.alpha[iy*sampleW+ix]
					if shouldUnpremultiplyImageColor() {
						unpremultiplyImageColor(&c, scaled.mode, shape)
					}
				}

				if s.vectorAA && clipRes2 != xpath.ClipAllInside {
					if !aaReady {
						continue
					}
					t := s.aaCoverageAt(x, rowSize)
					if t == 0 {
						continue
					}
					shape = byte(Div255(int(s.aaGamma[t]) * int(shape)))
					if shape == 0 {
						continue
					}
				} else if clipRes2 != xpath.ClipAllInside && clip != nil && !clip.Test(x, y) {
					continue
				}
				p.cSrc = c
				p.shape = shape
				s.pipeSetXY(&p, x, y)
				p.run(&p)
			}
		}
	}
	return nil
}
