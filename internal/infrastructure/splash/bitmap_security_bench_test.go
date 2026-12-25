package splash

import (
	"math"
	"testing"
)

func TestNewBitmapCheckedGuardsOverflowAndBudget(t *testing.T) {
	// Overflow width * height * bpp must fail safely without panicking.
	if _, err := NewBitmapChecked(math.MaxInt/2, 4, ModeRGB8, true, DefaultMaxBitmapBytes); err != ErrBitmapTooLarge {
		t.Fatalf("expected ErrBitmapTooLarge on overflow, got %v", err)
	}
	// Negative dimensions must return ErrBadArg.
	if _, err := NewBitmapChecked(-10, 10, ModeRGB8, true, DefaultMaxBitmapBytes); err != ErrBadArg {
		t.Fatalf("expected ErrBadArg on negative width, got %v", err)
	}
	// Exceeding explicit byte budget must return ErrBitmapTooLarge.
	if _, err := NewBitmapChecked(2000, 2000, ModeRGB8, true, 1<<20); err != ErrBitmapTooLarge {
		t.Fatalf("expected ErrBitmapTooLarge above 1MB cap, got %v", err)
	}
	// Valid bitmap succeeds.
	bm, err := NewBitmapChecked(64, 32, ModeRGB8, true, 1<<20)
	if err != nil || bm == nil || len(bm.Data()) != 64*32*3 || len(bm.Alpha()) != 64*32 {
		t.Fatalf("unexpected valid NewBitmapChecked result: bm=%v err=%v", bm, err)
	}
	// NewBitmap must also survive overflow without panicking.
	safe := NewBitmap(math.MaxInt/2, 4, ModeRGB8, true)
	if safe == nil || len(safe.Data()) != 0 {
		t.Fatalf("expected empty safe bitmap on overflow, got %+v", safe)
	}
}

func TestClearWithAlphaByteExact(t *testing.T) {
	modes := []ColorMode{ModeMono8, ModeRGB8, ModeBGR8, ModeXBGR8, ModeCMYK8}
	color := Color{0x12, 0x34, 0x56, 0x78}
	for _, mode := range modes {
		bm := NewBitmap(37, 29, mode, true)
		bm.ClearWithAlpha(color, 0xAB)
		bpp := bytesPerPixel(mode)
		data := bm.Data()
		for y := 0; y < 29; y++ {
			for x := 0; x < 37; x++ {
				off := y*bm.RowSize() + x*bpp
				for c := 0; c < bpp; c++ {
					if data[off+c] != color[c] {
						t.Fatalf("mode=%v pixel(%d,%d)[%d] got %x want %x", mode, x, y, c, data[off+c], color[c])
					}
				}
			}
		}
		for i, a := range bm.Alpha() {
			if a != 0xAB {
				t.Fatalf("mode=%v alpha[%d] got %x want 0xAB", mode, i, a)
			}
		}
	}
}

func TestTransientGroupBitmapPoolZeroesOnIsolatedReuse(t *testing.T) {
	s, err := New(NewBitmap(128, 128, ModeRGB8, true), false)
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	// First group: fill with non-zero bytes, then paint (releases bitmap to pool).
	if err := s.BeginTransparencyGroup([4]float64{0, 0, 128, 128}, true, false, nil); err != nil {
		t.Fatalf("begin 1 failed: %v", err)
	}
	s.bitmap.ClearWithAlpha(Color{0xAA, 0xBB, 0xCC}, 0xDD)
	if err := s.PaintTransparencyGroup(); err != nil {
		t.Fatalf("paint 1 failed: %v", err)
	}
	// Second isolated group must start completely zeroed even when reusing pooled memory.
	if err := s.BeginTransparencyGroup([4]float64{0, 0, 128, 128}, true, false, nil); err != nil {
		t.Fatalf("begin 2 failed: %v", err)
	}
	for i, v := range s.bitmap.Data() {
		if v != 0 {
			t.Fatalf("pooled isolated group data[%d] not zeroed: %x", i, v)
		}
	}
	for i, v := range s.bitmap.Alpha() {
		if v != 0 {
			t.Fatalf("pooled isolated group alpha[%d] not zeroed: %x", i, v)
		}
	}
	if err := s.EndTransparencyGroup(); err != nil {
		t.Fatalf("end 2 failed: %v", err)
	}
}

func BenchmarkClearWithAlpha150DPI(b *testing.B) {
	bm := NewBitmap(1240, 1754, ModeRGB8, true) // A4 @ 150 DPI (~8.7MB)
	paper := Color{255, 255, 255}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		bm.ClearWithAlpha(paper, 0)
	}
}

func BenchmarkTransparencyGroupLifecycle(b *testing.B) {
	parent := NewBitmap(512, 512, ModeRGB8, true)
	parent.Clear(Color{255, 255, 255})
	s, err := New(parent, false)
	if err != nil {
		b.Fatal(err)
	}
	bbox := [4]float64{32, 32, 288, 288}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _, err := s.BeginCroppedTransparencyGroup(bbox, true, false, nil)
		if err != nil {
			b.Fatal(err)
		}
		if err := s.PaintTransparencyGroup(); err != nil {
			b.Fatal(err)
		}
	}
}
