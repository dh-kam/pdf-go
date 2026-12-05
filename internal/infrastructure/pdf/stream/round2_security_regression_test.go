package stream

import (
	"bytes"
	"math"
	"testing"

	"github.com/andybalholm/brotli"
	"github.com/dh-kam/pdf-go/internal/domain/entity"
)

func TestStreamFilterChainDepthCap(t *testing.T) {
	filterElems := make([]entity.Object, 32)
	for i := range filterElems {
		filterElems[i] = entity.Name("FlateDecode")
	}
	dict := entity.NewDict()
	dict.Set(entity.Name("Filter"), entity.NewArray(filterElems...))

	s := NewStream(dict, []byte("abc"))
	if _, err := s.Decode(); err == nil {
		t.Fatalf("expected error when filter chain depth exceeds safety limit")
	}
}

func TestPredictorsGuardOverflowAndDivideByZero(t *testing.T) {
	tiff := &TIFFPredictor{}
	if _, err := tiff.DecodeInPlace([]byte{1, 2, 3, 4}, math.MaxInt/2+1, 2, 8); err == nil {
		t.Fatalf("expected overflow error from TIFFPredictor instead of divide-by-zero")
	}
	if _, err := tiff.DecodeInPlace([]byte{1, 2}, 0, 1, 8); err == nil {
		t.Fatalf("expected zero-columns error from TIFFPredictor")
	}

	png := &PNGPredictor{predictorType: 12}
	if _, err := png.DecodeInPlace([]byte{0, 1, 2, 3}, math.MaxInt/8, 8, 8); err == nil {
		t.Fatalf("expected overflow error from PNGPredictor instead of divide-by-zero")
	}
	if _, err := png.DecodeInPlace([]byte{0, 1}, -1, 1, 8); err == nil {
		t.Fatalf("expected negative-columns error from PNGPredictor")
	}
}

func TestCCITTAndBrotliBoundsAndNonRegression(t *testing.T) {
	cc := &CCITTFaxDecoder{columns: 1_000_000, rows: 1_000_000, k: -1}
	if _, err := cc.Decode([]byte{0x00}); err == nil {
		t.Fatalf("expected error for oversized CCITT dimensions")
	}

	// Valid Brotli round-trip non-regression
	var buf bytes.Buffer
	w := brotli.NewWriter(&buf)
	want := []byte("hello pdf-go brotli bounded stream")
	if _, err := w.Write(want); err != nil {
		t.Fatalf("brotli write: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("brotli close: %v", err)
	}
	got, err := DecodeBrotli(buf.Bytes())
	if err != nil {
		t.Fatalf("DecodeBrotli valid input failed: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("DecodeBrotli mismatch: got %q, want %q", got, want)
	}
}
