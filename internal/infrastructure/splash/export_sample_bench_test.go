package splash

import (
	"bytes"
	"image"
	"image/color"
	"testing"
)

func TestSplashCanvasImagePaperCompositeBitExact(t *testing.T) {
	// Width 259 exercises both 8-pixel fast chunks and non-multiple-of-8 tail pixels.
	const w, h = 259, 64
	bm := NewBitmap(w, h, ModeRGB8, true)
	data := bm.Data()
	alpha := bm.Alpha()
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			idx := y*w + x
			var a byte
			switch {
			case y < 16:
				a = 0 // full white paper runs (8-pixel uint64 fast path)
			case y < 32:
				a = 255 // solid opaque runs
			default:
				a = byte((x*7 + y*13) & 0xFF) // mixed 0, 255, and all semi-transparent alpha levels
			}
			alpha[idx] = a
			off := y*bm.rowSize + x*3
			data[off+0] = byte((x*3 + y*5) & 0xFF)
			data[off+1] = byte((x*11 + y*2) & 0xFF)
			data[off+2] = byte((x*17 + y*19) & 0xFF)
		}
	}

	canvas := &splashCanvas{
		s:      &Splash{bitmap: bm},
		width:  w,
		height: h,
	}
	got := canvas.Image().(*image.RGBA)

	// Reference formula matching original splashCanvas.Image()
	compositePaper := usePopplerTransparentPageAlpha()
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			off := y*bm.rowSize + x*3
			dstOff := y*got.Stride + x*4
			wantR, wantG, wantB := data[off+0], data[off+1], data[off+2]
			if compositePaper {
				a := int(alpha[y*w+x])
				invA := 255 - a
				wantR = byte(Div255(invA*255 + a*int(wantR)))
				wantG = byte(Div255(invA*255 + a*int(wantG)))
				wantB = byte(Div255(invA*255 + a*int(wantB)))
			}
			if got.Pix[dstOff+0] != wantR || got.Pix[dstOff+1] != wantG || got.Pix[dstOff+2] != wantB || got.Pix[dstOff+3] != 255 {
				t.Fatalf("pixel (%d,%d) alpha=%d mismatch: got (%d,%d,%d,%d) want (%d,%d,%d,255)",
					x, y, alpha[y*w+x],
					got.Pix[dstOff+0], got.Pix[dstOff+1], got.Pix[dstOff+2], got.Pix[dstOff+3],
					wantR, wantG, wantB)
			}
		}
	}
}

func referenceSampleRow(img image.Image, minX, srcY, srcW int, mode ColorMode, sourceAlpha bool, colorLine, alphaLine []byte) {
	for col := 0; col < srcW; col++ {
		var r8, g8, b8, a8 byte
		handled := false
		if sourceAlpha {
			switch im := img.(type) {
			case *image.NRGBA:
				if image.Pt(minX+col, srcY).In(im.Rect) {
					off := im.PixOffset(minX+col, srcY)
					r8, g8, b8, a8 = im.Pix[off], im.Pix[off+1], im.Pix[off+2], im.Pix[off+3]
					handled = true
				}
			case *image.NRGBA64:
				if image.Pt(minX+col, srcY).In(im.Rect) {
					off := im.PixOffset(minX+col, srcY)
					r8, g8, b8, a8 = im.Pix[off], im.Pix[off+2], im.Pix[off+4], im.Pix[off+6]
					handled = true
				}
			}
		}
		if !handled {
			r16, g16, b16, a16 := img.At(minX+col, srcY).RGBA()
			r8, g8, b8, a8 = byte(r16>>8), byte(g16>>8), byte(b16>>8), byte(a16>>8)
			if sourceAlpha && a8 != 0 && a8 != 0xFF {
				r8 = unpremultiplyByte(r8, a8)
				g8 = unpremultiplyByte(g8, a8)
				b8 = unpremultiplyByte(b8, a8)
			}
		}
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

func TestFillSplashImageRowBitExactAndZeroAlloc(t *testing.T) {
	rect := image.Rect(2, 3, 66, 7)
	rgba := image.NewRGBA(rect)
	nrgba := image.NewNRGBA(rect)
	gray := image.NewGray(rect)
	ycbcr := image.NewYCbCr(rect, image.YCbCrSubsampleRatio444)

	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			a := byte((x*19 + y*31) & 0xFF)
			if x%5 == 0 {
				a = 0xFF
			} else if x%7 == 0 {
				a = 0
			}
			// Premultiplied values for RGBA
			r := byte((int((x*11)&0xFF) * int(a)) / 255)
			g := byte((int((x*23)&0xFF) * int(a)) / 255)
			b := byte((int((x*37)&0xFF) * int(a)) / 255)
			rgba.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: a})
			nrgba.SetNRGBA(x, y, color.NRGBA{R: byte(x * 11), G: byte(x * 23), B: byte(x * 37), A: a})
			gray.SetGray(x, y, color.Gray{Y: byte(x*7 + y*13)})
			yi := ycbcr.YOffset(x, y)
			ci := ycbcr.COffset(x, y)
			ycbcr.Y[yi] = byte(x * 5)
			ycbcr.Cb[ci] = byte(100 + x)
			ycbcr.Cr[ci] = byte(150 - x)
		}
	}

	images := []struct {
		name string
		img  image.Image
	}{
		{"RGBA", rgba},
		{"NRGBA", nrgba},
		{"Gray", gray},
		{"YCbCr", ycbcr},
	}
	modes := []ColorMode{ModeRGB8, ModeBGR8, ModeXBGR8, ModeMono8, ModeCMYK8}

	srcW := rect.Dx()
	gotColor := make([]byte, srcW*4)
	wantColor := make([]byte, srcW*4)
	gotAlpha := make([]byte, srcW)
	wantAlpha := make([]byte, srcW)

	for _, tc := range images {
		for _, mode := range modes {
			for _, sourceAlpha := range []bool{false, true} {
				clear(gotColor)
				clear(wantColor)
				clear(gotAlpha)
				clear(wantAlpha)
				fillSplashImageRow(tc.img, rect.Min.X, rect.Min.Y+1, srcW, mode, sourceAlpha, gotColor, gotAlpha)
				referenceSampleRow(tc.img, rect.Min.X, rect.Min.Y+1, srcW, mode, sourceAlpha, wantColor, wantAlpha)
				if !bytes.Equal(gotColor, wantColor) || !bytes.Equal(gotAlpha, wantAlpha) {
					t.Fatalf("mismatch for %s mode=%v sourceAlpha=%v", tc.name, mode, sourceAlpha)
				}
			}
		}
	}

	// Verify zero heap allocations on RGBA fast path
	allocs := testing.AllocsPerRun(50, func() {
		fillSplashImageRow(rgba, rect.Min.X, rect.Min.Y, srcW, ModeRGB8, false, gotColor, gotAlpha)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs on RGBA row sampling, got %v", allocs)
	}
}

func BenchmarkSplashCanvasImage150DPI(b *testing.B) {
	// Typical 150 DPI US Letter page: ~85% blank white paper, 15% opaque/AA ink
	const w, h = 1275, 1650
	bm := NewBitmap(w, h, ModeRGB8, true)
	alpha := bm.Alpha()
	data := bm.Data()
	for y := 200; y < 450; y++ {
		for x := 120; x < 1100; x++ {
			alpha[y*w+x] = 255
			off := y*bm.rowSize + x*3
			data[off+0], data[off+1], data[off+2] = 30, 40, 50
		}
	}
	canvas := &splashCanvas{s: &Splash{bitmap: bm}, width: w, height: h}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		img := canvas.Image()
		if img == nil {
			b.Fatal("nil image")
		}
	}
}

func BenchmarkFillSplashImageRowRGBA1275(b *testing.B) {
	const w = 1275
	img := image.NewRGBA(image.Rect(0, 0, w, 1))
	for x := 0; x < w; x++ {
		img.SetRGBA(x, 0, color.RGBA{R: byte(x), G: byte(x * 3), B: byte(x * 7), A: 255})
	}
	colorLine := make([]byte, w*3)
	alphaLine := make([]byte, w)
	b.Run("Optimized_ZeroBoxing", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			fillSplashImageRow(img, 0, 0, w, ModeRGB8, false, colorLine, alphaLine)
		}
	})
	b.Run("Legacy_InterfaceAt", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			referenceSampleRow(img, 0, 0, w, ModeRGB8, false, colorLine, alphaLine)
		}
	})
}
