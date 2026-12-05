package renderer

import (
	"fmt"
	"image/color"
	"testing"
)

func TestColorSpaceZeroAllocGrayAndHexParity(t *testing.T) {
	for i := 0; i < 256; i++ {
		want := fmt.Sprintf("%02X%02X%02X", i, i, i)
		cs := colorSpaceForRGBBytes(uint8(i), uint8(i), uint8(i))
		col, ok := cs.Color.(*Color)
		if !ok || col.Hex != want {
			t.Fatalf("gray %d: got %+v want %s", i, cs.Color, want)
		}
		if gotHex := rgbBytesToHex(uint8(i), uint8(i), uint8(i)); gotHex != want {
			t.Fatalf("rgbBytesToHex(%d): got %s want %s", i, gotHex, want)
		}
	}

	samples := [][3]uint8{{0x12, 0xAB, 0xEF}, {0xFF, 0x00, 0x7F}, {0x00, 0x01, 0x02}}
	for _, s := range samples {
		want := fmt.Sprintf("%02X%02X%02X", s[0], s[1], s[2])
		if got := rgbBytesToHex(s[0], s[1], s[2]); got != want {
			t.Fatalf("rgbBytesToHex(%v): got %s want %s", s, got, want)
		}
	}
}

func BenchmarkEvaluatorSetFillGray(b *testing.B) {
	e := NewEvaluator(nil)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		e.graphics.fillColor = colorSpaceForGray(0.25)
	}
}

func BenchmarkEvaluatorSetFillColorBlack(b *testing.B) {
	e := NewEvaluator(nil)
	black := color.RGBA{0, 0, 0, 255}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		e.SetFillColor(black)
	}
}

func BenchmarkEvaluatorColorHexStackVsSprintf(b *testing.B) {
	b.Run("StackHex", func(b *testing.B) {
		b.ReportAllocs()
		var sink string
		for i := 0; i < b.N; i++ {
			sink = rgbBytesToHex(0x1A, 0x7F, 0xC4)
		}
		_ = sink
	})
	b.Run("SprintfBaseline", func(b *testing.B) {
		b.ReportAllocs()
		var sink string
		for i := 0; i < b.N; i++ {
			sink = fmt.Sprintf("%02X%02X%02X", uint8(0x1A), uint8(0x7F), uint8(0xC4))
		}
		_ = sink
	})
}
