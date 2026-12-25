package freetype

import (
	"bytes"
	"testing"

	"golang.org/x/image/font/gofont/goregular"
)

func TestLooksLikeSFNT(t *testing.T) {
	if !looksLikeSFNT(goregular.TTF) {
		t.Fatalf("expected goregular.TTF to match SFNT header")
	}
	if looksLikeSFNT([]byte("%!PS-AdobeFont-1.0: CMR10")) {
		t.Fatalf("expected Type1 PFA header not to match SFNT")
	}
	if looksLikeSFNT([]byte{0x80, 0x01, 0x10, 0x00, 0x00, 0x00}) {
		t.Fatalf("expected Type1 PFB header not to match SFNT")
	}
	if looksLikeSFNT([]byte("abc")) {
		t.Fatalf("expected short slice not to match SFNT")
	}
}

func TestFaceHandleMatchesDirectAPI(t *testing.T) {
	h := OpenFace(goregular.TTF)
	if h == nil {
		t.Fatal("OpenFace returned nil for goregular.TTF")
	}

	wantIdx, wantOK := GetGlyphIndexByCharCode(goregular.TTF, 'A')
	gotIdx, gotOK := h.GlyphIndexByCharCode('A')
	if gotIdx != wantIdx || gotOK != wantOK {
		t.Fatalf("GlyphIndexByCharCode('A'): got (%d,%v), want (%d,%v)", gotIdx, gotOK, wantIdx, wantOK)
	}

	wantBuf, wantW, wantH, wantLeft, wantTop, wantErr := RenderGlyphBitmapByIndexTransformedPhased(goregular.TTF, wantIdx, 12, 2.0, 2.0, 0.25, 0)
	gotBuf, gotW, gotH, gotLeft, gotTop, gotErr := h.RenderGlyphBitmapByIndexTransformedPhased(gotIdx, 12, 2.0, 2.0, 0.25, 0)
	if (gotErr != nil) != (wantErr != nil) {
		t.Fatalf("RenderGlyphBitmapByIndexTransformedPhased err: got %v, want %v", gotErr, wantErr)
	}
	if gotW != wantW || gotH != wantH || gotLeft != wantLeft || gotTop != wantTop || !bytes.Equal(gotBuf, wantBuf) {
		t.Fatalf("FaceHandle bitmap mismatch: got (%dx%d,%d,%d) want (%dx%d,%d,%d)",
			gotW, gotH, gotLeft, gotTop, wantW, wantH, wantLeft, wantTop)
	}
}
