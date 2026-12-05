package xpath

import (
	"reflect"
	"testing"
)

func TestScannerDirectPassesParityWithVisitIntersections(t *testing.T) {
	p := NewPath()
	_ = p.MoveTo(10, 10)
	_ = p.CurveTo(90, 5, 130, 80, 180, 120)
	_ = p.LineTo(180, 220)
	_ = p.LineTo(30, 220)
	_ = p.CurveTo(10, 160, 40, 80, 10, 10)
	_ = p.Close(false)

	x := NewXPath(p, [6]float64{1, 0, 0, 1, 0, 0}, 1.0, true)
	x.AAScale()
	x.Sort()

	s := AcquireScanner(x, false, 0, 0, 1000, 1000)
	defer ReleaseScanner(s)

	ref := &Scanner{
		xPath: x,
		eo:    false,
		yMin:  s.yMin,
		yMax:  s.yMax,
	}
	rowCount := s.yMax - s.yMin + 1
	refCounts := make([]int32, rowCount)
	ref.visitIntersections(func(_ int, _ string, _ *XPathSeg, _ float64, _ float64, y int, _ int, _ int, _ int) {
		row := y - ref.yMin
		if row >= 0 && row < len(refCounts) {
			refCounts[row]++
		}
	})
	gotCounts := make([]int32, rowCount)
	for r, line := range s.allIntersections {
		gotCounts[r] = int32(len(line))
	}
	if !reflect.DeepEqual(gotCounts, refCounts) {
		t.Fatalf("per-row intersection counts mismatch between direct pass and visitIntersections")
	}
}

func BenchmarkScannerComputeIntersectionsCurvyPooled(b *testing.B) {
	p := benchCurvyPath(b, 200)
	_ = p.Close(false)
	xp := NewXPath(p, [6]float64{1, 0, 0, 1, 0, 0}, 1.0, true)
	xp.AAScale()
	xp.Sort()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s := AcquireScanner(xp, false, 0, 0, 4096, 4096)
		ReleaseScanner(s)
	}
}
