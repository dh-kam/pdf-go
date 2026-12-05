package renderer

import (
	stdimage "image"
	"testing"

	domainimage "github.com/dh-kam/pdf-go/internal/domain/image"
	infraimage "github.com/dh-kam/pdf-go/internal/infrastructure/image"
)

func TestStreamingRawImageAdaptersBitExactParity(t *testing.T) {
	const w, h = 64, 32
	dec := infraimage.NewDecoder()

	grayBytes := make([]byte, w*h)
	for i := range grayBytes {
		grayBytes[i] = byte((i*37 + 11) & 0xFF)
	}
	grayMeta := &domainimage.ImageData{
		Data:             grayBytes,
		Width:            w,
		Height:           h,
		BitsPerComponent: 8,
		ColorSpace:       domainimage.ColorSpaceDeviceGray,
		Filter:           domainimage.FilterNone,
	}
	streamGray, ok := newStreamingRawImageForCanvas(grayBytes, grayMeta, false, nil, nil)
	if !ok {
		t.Fatal("expected streaming DeviceGray fast path")
	}
	refGray, err := dec.Decode(grayMeta)
	if err != nil {
		t.Fatalf("decode gray: %v", err)
	}
	assertImagesBitExact(t, "DeviceGray", streamGray, refGray.Image())

	cmykBytes := make([]byte, w*h*4)
	for i := range cmykBytes {
		cmykBytes[i] = byte((i*53 + 7) & 0xFF)
	}
	cmykMeta := &domainimage.ImageData{
		Data:               cmykBytes,
		Width:              w,
		Height:             h,
		BitsPerComponent:   8,
		ColorSpace:         domainimage.ColorSpaceDeviceCMYK,
		CMYKConversionMode: domainimage.CMYKConversionModeDefault,
		Filter:             domainimage.FilterNone,
	}
	streamCMYK, ok := newStreamingRawImageForCanvas(cmykBytes, cmykMeta, false, nil, nil)
	if !ok {
		t.Fatal("expected streaming DeviceCMYK fast path")
	}
	refCMYK, err := dec.Decode(cmykMeta)
	if err != nil {
		t.Fatalf("decode cmyk: %v", err)
	}
	assertImagesBitExact(t, "DeviceCMYK", streamCMYK, refCMYK.Image())

	idxBytes := make([]byte, w*h)
	for i := range idxBytes {
		idxBytes[i] = byte((i * 19) & 0xFF)
	}
	palette := make([]byte, 256*3)
	for i := 0; i < 256; i++ {
		palette[i*3] = byte(i)
		palette[i*3+1] = byte(255 - i)
		palette[i*3+2] = byte((i * 7) & 0xFF)
	}
	idxMeta := &domainimage.ImageData{
		Data:             idxBytes,
		Width:            w,
		Height:           h,
		BitsPerComponent: 8,
		ColorSpace:       domainimage.ColorSpaceIndexed,
		IndexedBase:      domainimage.ColorSpaceDeviceRGB,
		IndexedLookup:    palette,
		Filter:           domainimage.FilterNone,
	}
	streamIdx, ok := newStreamingRawImageForCanvas(idxBytes, idxMeta, false, nil, nil)
	if !ok {
		t.Fatal("expected streaming Indexed fast path")
	}
	refIdx, err := dec.Decode(idxMeta)
	if err != nil {
		t.Fatalf("decode indexed: %v", err)
	}
	assertImagesBitExact(t, "IndexedRGB", streamIdx, refIdx.Image())
}

func assertImagesBitExact(t *testing.T, label string, got, want stdimage.Image) {
	t.Helper()
	b := want.Bounds()
	if got.Bounds() != b {
		t.Fatalf("%s bounds mismatch: got %v want %v", label, got.Bounds(), b)
	}
	rowBuf := make([]byte, b.Dx()*3)
	rowProvider, hasRow := got.(interface{ RGB8Row(int, []byte) bool })
	for y := b.Min.Y; y < b.Max.Y; y++ {
		if hasRow && !rowProvider.RGB8Row(y, rowBuf) {
			t.Fatalf("%s RGB8Row(%d) returned false", label, y)
		}
		for x := b.Min.X; x < b.Max.X; x++ {
			wr, wg, wb, wa := want.At(x, y).RGBA()
			gr, gg, gb, ga := got.At(x, y).RGBA()
			if gr != wr || gg != wg || gb != wb || ga != wa {
				t.Fatalf("%s At(%d,%d) mismatch: got (%d,%d,%d,%d) want (%d,%d,%d,%d)",
					label, x, y, gr>>8, gg>>8, gb>>8, ga>>8, wr>>8, wg>>8, wb>>8, wa>>8)
			}
			if hasRow {
				off := (x - b.Min.X) * 3
				if rowBuf[off] != byte(wr>>8) || rowBuf[off+1] != byte(wg>>8) || rowBuf[off+2] != byte(wb>>8) {
					t.Fatalf("%s RGB8Row(%d,%d) mismatch", label, x, y)
				}
			}
		}
	}
}

func BenchmarkStreamingImageMaterialization2048(b *testing.B) {
	const w, h = 2048, 2048
	data := make([]byte, w*h)
	for i := range data {
		data[i] = byte(i)
	}
	palette := make([]byte, 256*3)
	for i := 0; i < 256; i++ {
		palette[i*3], palette[i*3+1], palette[i*3+2] = byte(i), byte(255-i), byte(i>>1)
	}
	meta := &domainimage.ImageData{
		Data:             data,
		Width:            w,
		Height:           h,
		BitsPerComponent: 8,
		ColorSpace:       domainimage.ColorSpaceIndexed,
		IndexedBase:      domainimage.ColorSpaceDeviceRGB,
		IndexedLookup:    palette,
		Filter:           domainimage.FilterNone,
	}
	dec := infraimage.NewDecoder()
	rowDst := make([]byte, w*3)

	b.Run("Legacy_FullRGBAMaterialize", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			img, err := dec.Decode(meta)
			if err != nil || img == nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Streaming_RowOnDemand", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			img, ok := newStreamingRawImageForCanvas(data, meta, false, nil, nil)
			if !ok {
				b.Fatal("expected streaming adapter")
			}
			rp := img.(interface{ RGB8Row(int, []byte) bool })
			for y := 0; y < h; y += 4 {
				rp.RGB8Row(y, rowDst)
			}
		}
	})
}
