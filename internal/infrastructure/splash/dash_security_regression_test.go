package splash

import (
	"math"
	"testing"

	"github.com/dh-kam/pdf-go/internal/infrastructure/splash/xpath"
)

func TestMakeDashedPathGuardsNegativeMicroAndNaNDashes(t *testing.T) {
	bmp := NewBitmap(64, 64, ModeRGB8, false)
	s, err := New(bmp, false)
	if err != nil {
		t.Fatalf("splash.New: %v", err)
	}

	p := xpath.NewPath()
	_ = p.MoveTo(0, 0)
	_ = p.LineTo(100000, 0)

	// 1. Negative dash entry: [-1, 2] has positive sum=1, previously caused infinite loop
	s.SetLineDash([]float64{-1, 2}, 0)
	if out, err := s.makeDashedPath(p); err != nil || out == nil {
		t.Fatalf("negative dash fallback failed: (%v, %v)", out, err)
	}

	// 2. Micro dash on long segment: [1e-10] on length 100000 -> 1e15 subdivisions
	s.SetLineDash([]float64{1e-10}, 0)
	if out, err := s.makeDashedPath(p); err != nil || out == nil {
		t.Fatalf("micro dash fallback failed: (%v, %v)", out, err)
	}

	// 3. NaN / Inf dash or phase
	s.SetLineDash([]float64{math.NaN(), 2}, 0)
	if out, err := s.makeDashedPath(p); err != nil || out == nil {
		t.Fatalf("NaN dash fallback failed: (%v, %v)", out, err)
	}
	s.SetLineDash([]float64{4, 2}, math.Inf(1))
	if out, err := s.makeDashedPath(p); err != nil || out == nil {
		t.Fatalf("Inf phase fallback failed: (%v, %v)", out, err)
	}

	// 4. Normal dashed path non-regression
	normalPath := xpath.NewPath()
	_ = normalPath.MoveTo(0, 0)
	_ = normalPath.LineTo(20, 0)
	s.SetLineDash([]float64{4, 4}, 0)
	dashed, err := s.makeDashedPath(normalPath)
	if err != nil {
		t.Fatalf("normal makeDashedPath failed: %v", err)
	}
	// Segment [0..20] with [4 on, 4 off] emits [0..4], [8..12], [16..20] = 6 points
	if dashed.Length() != 6 {
		t.Fatalf("normal dashed path points = %d, want 6", dashed.Length())
	}
}
