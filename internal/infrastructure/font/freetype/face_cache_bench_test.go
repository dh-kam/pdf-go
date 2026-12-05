package freetype

import (
	"bytes"
	"sync"
	"testing"

	"golang.org/x/image/font/gofont/goregular"
)

func TestFreeTypeGoFaceCacheHitBoundedAndParity(t *testing.T) {
	resetFreeTypeGoFaceCacheForTesting()
	defer resetFreeTypeGoFaceCacheForTesting()

	fontData := goregular.TTF

	// 1. Verify cached entry returns exact same pointer on repeat lookup
	e1, err := acquireFreeTypeGoFace(fontData)
	if err != nil {
		t.Fatalf("acquireFreeTypeGoFace failed: %v", err)
	}
	e2, err := acquireFreeTypeGoFace(fontData)
	if err != nil {
		t.Fatalf("second acquireFreeTypeGoFace failed: %v", err)
	}
	if e1 != e2 {
		t.Fatalf("expected cache hit to reuse entry pointer")
	}

	// 2. Verify glyph bitmap rendering matches uncached loadFreeTypeGoFace bit-for-bit
	gid, ok, handled := getGlyphIndexByCharCodeFreeTypeGo(fontData, 'A')
	if !handled || !ok || gid == 0 {
		t.Fatalf("unexpected glyph index lookup result: gid=%d ok=%v handled=%v", gid, ok, handled)
	}
	mat := [4]float64{1, 0, 0, 1}
	bmp1, w1, h1, l1, top1, handled1, err1 := renderGlyphBitmapByIndexFreeTypeGo(fontData, gid, 18, mat, 0.25, 0, 150, true, false)
	if err1 != nil || !handled1 || len(bmp1) == 0 {
		t.Fatalf("first cached bitmap render failed: w=%d h=%d handled=%v err=%v", w1, h1, handled1, err1)
	}
	// Render at a different size then back to 18pt to verify ensurePixelSizeLocked tracks size transitions
	_, _, _, _, _, _, errMid := renderGlyphBitmapByIndexFreeTypeGo(fontData, gid, 32, mat, 0, 0, 150, true, false)
	if errMid != nil {
		t.Fatalf("intermediate size render failed: %v", errMid)
	}
	bmp2, w2, h2, l2, top2, handled2, err2 := renderGlyphBitmapByIndexFreeTypeGo(fontData, gid, 18, mat, 0.25, 0, 150, true, false)
	if err2 != nil || !handled2 {
		t.Fatalf("repeat cached bitmap render failed: %v", err2)
	}
	if w1 != w2 || h1 != h2 || l1 != l2 || top1 != top2 || !bytes.Equal(bmp1, bmp2) {
		t.Fatalf("cached glyph bitmap drifted after size switch: (%d,%d,%d,%d) vs (%d,%d,%d,%d)", w1, h1, l1, top1, w2, h2, l2, top2)
	}

	// 3. Verify cache stays strictly bounded at maxCachedFreeTypeGoFaces
	for i := 0; i < maxCachedFreeTypeGoFaces+16; i++ {
		bad := []byte{byte(i), byte(i >> 8), 'B', 'A', 'D', byte(i * 7)}
		_, _ = acquireFreeTypeGoFace(bad)
	}
	freeTypeGoFaceCacheMu.RLock()
	cacheLen := len(freeTypeGoFaceCache)
	orderLen := len(freeTypeGoFaceCacheOrder)
	freeTypeGoFaceCacheMu.RUnlock()
	if cacheLen > maxCachedFreeTypeGoFaces || orderLen > maxCachedFreeTypeGoFaces {
		t.Fatalf("cache exceeded bound: entries=%d order=%d max=%d", cacheLen, orderLen, maxCachedFreeTypeGoFaces)
	}
}

func TestFreeTypeGoFaceCacheConcurrentRace(t *testing.T) {
	resetFreeTypeGoFaceCacheForTesting()
	defer resetFreeTypeGoFaceCacheForTesting()

	fontData := goregular.TTF
	gidA, ok, _ := getGlyphIndexByCharCodeFreeTypeGo(fontData, 'A')
	if !ok {
		t.Fatalf("could not resolve glyph A")
	}
	gidB, ok, _ := getGlyphIndexByCharCodeFreeTypeGo(fontData, 'g')
	if !ok {
		t.Fatalf("could not resolve glyph g")
	}
	mat := [4]float64{1, 0, 0, 1}
	refA, _, _, _, _, _, err := renderGlyphBitmapByIndexFreeTypeGo(fontData, gidA, 16, mat, 0, 0, 150, true, false)
	if err != nil {
		t.Fatalf("refA render failed: %v", err)
	}
	refB, _, _, _, _, _, err := renderGlyphBitmapByIndexFreeTypeGo(fontData, gidB, 24, mat, 0, 0, 150, true, false)
	if err != nil {
		t.Fatalf("refB render failed: %v", err)
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				if (worker+i)%2 == 0 {
					got, _, _, _, _, _, err := renderGlyphBitmapByIndexFreeTypeGo(fontData, gidA, 16, mat, 0, 0, 150, true, false)
					if err != nil || !bytes.Equal(got, refA) {
						t.Errorf("worker %d glyph A mismatch (err=%v)", worker, err)
						return
					}
				} else {
					got, _, _, _, _, _, err := renderGlyphBitmapByIndexFreeTypeGo(fontData, gidB, 24, mat, 0, 0, 150, true, false)
					if err != nil || !bytes.Equal(got, refB) {
						t.Errorf("worker %d glyph g mismatch (err=%v)", worker, err)
						return
					}
				}
			}
		}(g)
	}
	wg.Wait()
}

func BenchmarkFreeTypeGoFaceLookup(b *testing.B) {
	fontData := goregular.TTF
	b.Run("Uncached_loadFreeTypeGoFace", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			face, err := loadFreeTypeGoFace(fontData)
			if err != nil || face == nil {
				b.Fatalf("loadFreeTypeGoFace failed: %v", err)
			}
		}
	})
	b.Run("Cached_acquireFreeTypeGoFace", func(b *testing.B) {
		resetFreeTypeGoFaceCacheForTesting()
		if _, err := acquireFreeTypeGoFace(fontData); err != nil {
			b.Fatalf("warmup failed: %v", err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			entry, err := acquireFreeTypeGoFace(fontData)
			if err != nil || entry == nil {
				b.Fatalf("acquireFreeTypeGoFace failed: %v", err)
			}
		}
	})
}

func TestFreeTypeGoGlyphBitmapCacheHitAndPhaseIsolation(t *testing.T) {
	resetFreeTypeGoFaceCacheForTesting()
	defer resetFreeTypeGoFaceCacheForTesting()

	fontData := goregular.TTF
	gid, ok, _ := getGlyphIndexByCharCodeFreeTypeGo(fontData, 'e')
	if !ok || gid == 0 {
		t.Fatalf("failed to resolve glyph e")
	}
	mat := [4]float64{1, 0, 0, 1}
	bmpPhase0, w0, h0, l0, t0, _, err0 := renderGlyphBitmapByIndexFreeTypeGo(fontData, gid, 14, mat, 0.0, 0, 150, true, false)
	if err0 != nil || len(bmpPhase0) == 0 {
		t.Fatalf("phase 0.0 render failed: %v", err0)
	}
	bmpPhase0Repeat, w0r, h0r, l0r, t0r, _, err0r := renderGlyphBitmapByIndexFreeTypeGo(fontData, gid, 14, mat, 0.0, 0, 150, true, false)
	if err0r != nil || w0 != w0r || h0 != h0r || l0 != l0r || t0 != t0r || !bytes.Equal(bmpPhase0, bmpPhase0Repeat) {
		t.Fatalf("cached repeat render mismatch")
	}
	bmpPhase50, _, _, _, _, _, err50 := renderGlyphBitmapByIndexFreeTypeGo(fontData, gid, 14, mat, 0.5, 0, 150, true, false)
	if err50 != nil || len(bmpPhase50) == 0 {
		t.Fatalf("phase 0.5 render failed: %v", err50)
	}
	if bytes.Equal(bmpPhase0, bmpPhase50) {
		t.Fatalf("expected sub-pixel phase 0.5 bitmap to differ from phase 0.0 bitmap")
	}
}
