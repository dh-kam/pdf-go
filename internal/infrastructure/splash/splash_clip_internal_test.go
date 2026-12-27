package splash

import (
	"testing"

	"github.com/dh-kam/pdf-go/internal/infrastructure/splash/xpath"
)

func TestSplashClipToRectMasksFillAA(t *testing.T) {
	bm := NewBitmap(8, 8, ModeRGB8, false)
	bm.Clear(Color{0xFF, 0xFF, 0xFF})
	s, err := New(bm, true)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.SetFillPattern(NewSolidColor(Color{}))
	if err := s.ClipToRect(2, 2, 6, 6); err != nil {
		t.Fatalf("ClipToRect: %v", err)
	}

	p := xpath.NewPath()
	if err := p.MoveTo(0, 0); err != nil {
		t.Fatalf("MoveTo: %v", err)
	}
	_ = p.LineTo(8, 0)
	_ = p.LineTo(8, 8)
	_ = p.LineTo(0, 8)
	_ = p.Close(true)
	if err := s.Fill(p, false); err != nil {
		t.Fatalf("Fill: %v", err)
	}

	assertRGB := func(x, y int, want Color) {
		t.Helper()
		off := y*bm.rowSize + x*3
		got := Color{bm.data[off], bm.data[off+1], bm.data[off+2]}
		if got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
			t.Fatalf("pixel (%d,%d) = %v, want %v", x, y, got[:3], want[:3])
		}
	}
	assertRGB(1, 3, Color{0xFF, 0xFF, 0xFF})
	assertRGB(2, 3, Color{})
	assertRGB(5, 5, Color{})
	// Poppler clips AA lines with splashFloor(xMax * splashAASize) + 1, so the
	// first subpixel beyond the right edge still contributes 1/8 black coverage.
	assertRGB(6, 5, Color{0xDF, 0xDF, 0xDF})
}

func TestSplashSaveRestoreCopyOnWriteClip(t *testing.T) {
	bm := NewBitmap(20, 20, ModeRGB8, true)
	s, err := New(bm, true)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := s.ClipToRect(1, 1, 18, 18); err != nil {
		t.Fatalf("initial ClipToRect: %v", err)
	}
	baseClip := s.state.clip.(*xpath.Clip)

	// SaveState must share the clip without cloning.
	s.SaveState()
	if !s.state.clipShared || s.state.clip.(*xpath.Clip) != baseClip {
		t.Fatalf("expected SaveState to share clip via CoW")
	}

	// Mutating clip via ClipToRect must clone first and preserve baseClip.
	if err := s.ClipToRect(4, 4, 10, 10); err != nil {
		t.Fatalf("inner ClipToRect: %v", err)
	}
	innerClip := s.state.clip.(*xpath.Clip)
	if innerClip == baseClip || s.state.clipShared {
		t.Fatalf("expected ClipToRect to clone shared clip")
	}
	if innerClip.Test(2, 2) {
		t.Fatalf("inner clip should exclude (2,2)")
	}
	if !baseClip.Test(2, 2) {
		t.Fatalf("parent baseClip was mutated by child ClipToRect")
	}

	// Nested SaveState + ClipResetToRect must not mutate innerClip.
	s.SaveState()
	s.ClipResetToRect(0, 0, 20, 20)
	if !s.state.clip.(*xpath.Clip).Test(0, 0) {
		t.Fatalf("ClipResetToRect should include (0,0)")
	}
	if innerClip.Test(0, 0) {
		t.Fatalf("innerClip was mutated by ClipResetToRect")
	}
	if err := s.RestoreState(); err != nil {
		t.Fatalf("RestoreState inner: %v", err)
	}
	if s.state.clip.(*xpath.Clip) != innerClip {
		t.Fatalf("expected innerClip restored")
	}

	// Restore back to baseClip.
	if err := s.RestoreState(); err != nil {
		t.Fatalf("RestoreState base: %v", err)
	}
	if s.state.clip.(*xpath.Clip) != baseClip {
		t.Fatalf("expected baseClip restored")
	}
	if !baseClip.Test(2, 2) {
		t.Fatalf("baseClip lost (2,2) after RestoreState")
	}

	// Transparency group must preserve savedClipShared across begin/end.
	s.SaveState()
	if !s.state.clipShared {
		t.Fatalf("expected clipShared after SaveState")
	}
	if err := s.BeginTransparencyGroup([4]float64{0, 0, 20, 20}, true, false, nil); err != nil {
		t.Fatalf("BeginTransparencyGroup: %v", err)
	}
	if s.state.clipShared {
		t.Fatalf("group clip should start unshared")
	}
	if err := s.EndTransparencyGroup(); err != nil {
		t.Fatalf("EndTransparencyGroup: %v", err)
	}
	if !s.state.clipShared {
		t.Fatalf("expected clipShared restored after EndTransparencyGroup")
	}
	if err := s.ClipToRect(5, 5, 12, 12); err != nil {
		t.Fatalf("post-group ClipToRect: %v", err)
	}
	if s.state.clip.(*xpath.Clip) == baseClip || !baseClip.Test(2, 2) {
		t.Fatalf("post-group ClipToRect failed CoW isolation")
	}
	if err := s.RestoreState(); err != nil {
		t.Fatalf("final RestoreState: %v", err)
	}
}
