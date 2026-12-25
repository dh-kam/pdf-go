package splash

import (
	"image"
	"image/color"
	"testing"
)

func TestSplashCanvasRGB8ScanlineMatchesImage(t *testing.T) {
	const w, h = 29, 7 // non-multiple-of-8 width to exercise both 8px fast paths and tail loop
	c := NewBackend(w, h).(*splashCanvas)
	defer c.Release()

	bm := c.s.bitmap
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			off := y*bm.rowSize + x*3
			bm.data[off+0] = byte((x*17 + y*31) & 0xFF)
			bm.data[off+1] = byte((x*43 + y*13) & 0xFF)
			bm.data[off+2] = byte((x*7 + y*59) & 0xFF)
			switch {
			case y == 0:
				bm.alpha[y*w+x] = 0 // full transparent row
			case y == 1:
				bm.alpha[y*w+x] = 255 // full opaque row
			case x < 8:
				bm.alpha[y*w+x] = 0 // 8px transparent block
			case x < 16:
				bm.alpha[y*w+x] = 255 // 8px opaque block
			default:
				bm.alpha[y*w+x] = byte((x*29 + y*53) & 0xFF) // mixed partial alpha
			}
		}
	}

	img := c.Image().(*image.RGBA)
	row := make([]byte, w*3)
	for y := 0; y < h; y++ {
		if !c.RGB8Scanline(y, row) {
			t.Fatalf("RGB8Scanline(%d) returned false", y)
		}
		for x := 0; x < w; x++ {
			wantOff := img.PixOffset(x, y)
			gotOff := x * 3
			if row[gotOff] != img.Pix[wantOff] ||
				row[gotOff+1] != img.Pix[wantOff+1] ||
				row[gotOff+2] != img.Pix[wantOff+2] {
				t.Fatalf("pixel (%d,%d) mismatch: scanline=(%d,%d,%d) image=(%d,%d,%d)",
					x, y,
					row[gotOff], row[gotOff+1], row[gotOff+2],
					img.Pix[wantOff], img.Pix[wantOff+1], img.Pix[wantOff+2],
				)
			}
		}
	}
}

func TestSplashCanvasReleaseAndPoolReuse(t *testing.T) {
	c1 := NewBackend(64, 64).(*splashCanvas)
	c1.SetFillColor(color.RGBA{R: 12, G: 34, B: 56, A: 255})
	c1.Rectangle(0, 0, 64, 64)
	c1.Fill()
	img1 := c1.Image().(*image.RGBA)
	c1.Release()
	c1.Release() // idempotent

	// Subsequent canvas acquiring from the same pool bucket must start clean paper-white.
	c2 := NewBackend(64, 64).(*splashCanvas)
	defer c2.Release()
	img2 := c2.Image().(*image.RGBA)

	// img1 must remain intact after c1.Release() and c2 reuse.
	if img1.RGBAAt(10, 10) != (color.RGBA{R: 12, G: 34, B: 56, A: 255}) {
		t.Fatalf("img1 corrupted after pool reuse: got %v", img1.RGBAAt(10, 10))
	}
	if img2.RGBAAt(10, 10) != (color.RGBA{R: 255, G: 255, B: 255, A: 255}) {
		t.Fatalf("c2 did not start paper-white after pool reuse: got %v", img2.RGBAAt(10, 10))
	}

	TrimMemoryPools()
}
