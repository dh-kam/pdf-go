package splash

import "testing"

func TestBitmapClearWithAlphaClearsFreshAlpha(t *testing.T) {
	bm := NewBitmap(2, 2, ModeRGB8, true)
	bm.alpha[0] = 123

	bm.ClearWithAlpha(Color{}, 0)

	for i, alpha := range bm.alpha {
		if alpha != 0 {
			t.Fatalf("alpha[%d] = %d, want 0", i, alpha)
		}
	}
}

func TestBitmapClearTransparentPaperMaterializesOnlyTransparentPixels(t *testing.T) {
	bm := NewBitmap(3, 2, ModeRGB8, true)
	// Simulate stale recycled pooled bytes in both data and alpha planes.
	for i := range bm.data {
		bm.data[i] = 0x11
	}
	for i := range bm.alpha {
		bm.alpha[i] = 0x77
	}

	paper := Color{0xFA, 0xFB, 0xFC}
	bm.clearTransparentPaper(paper)
	if !bm.deferredPaperData {
		t.Fatalf("expected deferredPaperData to be true")
	}
	for i, a := range bm.alpha {
		if a != 0 {
			t.Fatalf("alpha[%d] = %d, want 0", i, a)
		}
	}

	// Paint pixel (1, 0) and (2, 1) while leaving others transparent.
	bm.data[1*3+0], bm.data[1*3+1], bm.data[1*3+2] = 10, 20, 30
	bm.alpha[1] = 255
	off := 1*bm.rowSize + 2*3
	bm.data[off+0], bm.data[off+1], bm.data[off+2] = 40, 50, 60
	bm.alpha[1*bm.width+2] = 128

	got := bm.Data()
	if bm.deferredPaperData {
		t.Fatalf("expected deferredPaperData to clear after Data()")
	}

	for y := 0; y < bm.height; y++ {
		for x := 0; x < bm.width; x++ {
			pOff := y*bm.rowSize + x*3
			r, g, b := got[pOff], got[pOff+1], got[pOff+2]
			switch {
			case x == 1 && y == 0:
				if r != 10 || g != 20 || b != 30 {
					t.Fatalf("painted (1,0) = [%d %d %d], want [10 20 30]", r, g, b)
				}
			case x == 2 && y == 1:
				if r != 40 || g != 50 || b != 60 {
					t.Fatalf("painted (2,1) = [%d %d %d], want [40 50 60]", r, g, b)
				}
			default:
				if r != paper[0] || g != paper[1] || b != paper[2] {
					t.Fatalf("transparent (%d,%d) = [%d %d %d], want [%d %d %d]", x, y, r, g, b, paper[0], paper[1], paper[2])
				}
			}
		}
	}
}
