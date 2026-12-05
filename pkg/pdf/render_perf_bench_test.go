package pdf

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"path/filepath"
	"testing"
)

type corpusTarget struct {
	name      string
	relPath   string
	pageIndex int
	dpi       float64
	wantHash  string
	wantW     int
	wantH     int
}

var renderPerfCorpus = []corpusTarget{
	{name: "GeoTopo_p0_150dpi", relPath: "../../test/testdata/compare/pdfs/GeoTopo.pdf", pageIndex: 0, dpi: 150, wantW: 1241, wantH: 1754, wantHash: "cba23ca1e70bd4d931f66baa593392a3b55bf760adb36e1c80c0b21b3a998a26"},
	{name: "doc027_p0_150dpi", relPath: "../../test/testdata/compare/pdfs/doc_027.pdf", pageIndex: 0, dpi: 150, wantW: 1275, wantH: 1650, wantHash: "e9e42b85015866415640762e88e2b9e08b2c8544c2dff3ab29d3271cd51815b3"},
	{name: "doc078_p0_150dpi", relPath: "../../test/testdata/compare/pdfs/doc_078.pdf", pageIndex: 0, dpi: 150, wantW: 1241, wantH: 1754, wantHash: "76499ed9685d95697716b31223759b109baefb73f862aa099ce761ba2873b7a5"},
	{name: "cmyk_image_p0_150dpi", relPath: "../../test/testdata/compare/pdfs/cmyk-image.pdf", pageIndex: 0, dpi: 150, wantW: 1275, wantH: 1650, wantHash: "8c2309e4116c9f44c829a5a3f19987cc6ad786d5e502e2f4448655ea5490fd0d"},
	{name: "crazyones_p0_150dpi", relPath: "../../test/testdata/compare/pdfs/crazyones-pdfa.pdf", pageIndex: 0, dpi: 150, wantW: 1275, wantH: 1650, wantHash: "9220b14ed31b38e970e62e204a1e664bdec052d62bdfc49f6a0a1176b286428c"},
}

func hashImageRGBA(img image.Image) (string, int, int) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	h256 := sha256.New()
	fmt.Fprintf(h256, "%dx%d:", w, h)
	switch m := img.(type) {
	case *image.RGBA:
		for y := b.Min.Y; y < b.Max.Y; y++ {
			off := m.PixOffset(b.Min.X, y)
			h256.Write(m.Pix[off : off+w*4])
		}
	case *image.NRGBA:
		for y := b.Min.Y; y < b.Max.Y; y++ {
			off := m.PixOffset(b.Min.X, y)
			h256.Write(m.Pix[off : off+w*4])
		}
	default:
		row := make([]byte, w*4)
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := 0; x < w; x++ {
				r, g, bl, a := img.At(b.Min.X+x, y).RGBA()
				row[x*4+0] = byte(r >> 8)
				row[x*4+1] = byte(g >> 8)
				row[x*4+2] = byte(bl >> 8)
				row[x*4+3] = byte(a >> 8)
			}
			h256.Write(row)
		}
	}
	return hex.EncodeToString(h256.Sum(nil)), w, h
}

func renderCorpusTarget(t testing.TB, target corpusTarget) image.Image {
	t.Helper()
	absPath, err := filepath.Abs(target.relPath)
	if err != nil {
		t.Fatalf("abs path %s: %v", target.relPath, err)
	}
	doc, err := Open(absPath)
	if err != nil {
		t.Fatalf("Open %s: %v", target.name, err)
	}
	defer func() { _ = doc.Close() }()

	page, err := doc.Page(target.pageIndex)
	if err != nil {
		t.Fatalf("Page(%d) %s: %v", target.pageIndex, target.name, err)
	}

	r := NewRenderer(RendererOptions{
		MaxWorkers: 1,
		CacheSize:  0,
		Backend:    RendererBackendSplash,
	})
	opts := DefaultRenderOptions()
	opts.DPI = target.dpi
	opts.EnableCache = false

	img, err := r.RenderPage(context.Background(), page, opts)
	if err != nil {
		t.Fatalf("RenderPage %s: %v", target.name, err)
	}
	return img
}

func TestRenderCorpusPixelIdentity(t *testing.T) {
	for _, target := range renderPerfCorpus {
		t.Run(target.name, func(t *testing.T) {
			img := renderCorpusTarget(t, target)
			gotHash, w, h := hashImageRGBA(img)
			t.Logf("GOLDEN %s => %dx%d sha256=%s", target.name, w, h, gotHash)
			if target.wantHash != "" {
				if w != target.wantW || h != target.wantH || gotHash != target.wantHash {
					t.Fatalf("pixel regression on %s: got %dx%d %s, want %dx%d %s",
						target.name, w, h, gotHash, target.wantW, target.wantH, target.wantHash)
				}
			}
		})
	}
}

func BenchmarkRenderCorpusSplash150DPI(b *testing.B) {
	for _, target := range renderPerfCorpus {
		b.Run(target.name, func(b *testing.B) {
			absPath, err := filepath.Abs(target.relPath)
			if err != nil {
				b.Fatal(err)
			}
			doc, err := Open(absPath)
			if err != nil {
				b.Fatal(err)
			}
			defer func() { _ = doc.Close() }()
			page, err := doc.Page(target.pageIndex)
			if err != nil {
				b.Fatal(err)
			}
			r := NewRenderer(RendererOptions{
				MaxWorkers: 1,
				CacheSize:  0,
				Backend:    RendererBackendSplash,
			})
			opts := DefaultRenderOptions()
			opts.DPI = target.dpi
			opts.EnableCache = false

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				img, err := r.RenderPage(context.Background(), page, opts)
				if err != nil || img == nil {
					b.Fatalf("render failed: %v", err)
				}
			}
		})
	}
}
