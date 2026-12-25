package freetype

import (
	"encoding/binary"
	"testing"
)

func TestUseFreeTypeGoFillRuleMatchesPopplerForAllFreeTypeOutlines(t *testing.T) {
	if !useFreeTypeGoFillRule(nil) {
		t.Fatal("FreeType-Go adapter must use Poppler/FreeType non-zero coverage quantization")
	}
}

func buildTestSFNTForHmtx(numGlyphs, numHMetrics uint16, hmtxPayload []byte, hmtxDeclaredLen uint32) []byte {
	const numTables = 3
	dirSize := 12 + numTables*16
	hheaOff := dirSize
	hhea := make([]byte, 36)
	binary.BigEndian.PutUint16(hhea[34:36], numHMetrics)

	maxpOff := hheaOff + len(hhea)
	maxp := make([]byte, 6)
	binary.BigEndian.PutUint32(maxp[0:4], 0x00010000)
	binary.BigEndian.PutUint16(maxp[4:6], numGlyphs)

	hmtxOff := (maxpOff + len(maxp) + 3) &^ 3
	buf := make([]byte, hmtxOff+len(hmtxPayload))
	binary.BigEndian.PutUint32(buf[0:4], 0x00010000)
	binary.BigEndian.PutUint16(buf[4:6], numTables)

	writeDir := func(idx int, tag string, off, length uint32) {
		base := 12 + idx*16
		copy(buf[base:base+4], tag)
		binary.BigEndian.PutUint32(buf[base+8:base+12], off)
		binary.BigEndian.PutUint32(buf[base+12:base+16], length)
	}
	writeDir(0, "hhea", uint32(hheaOff), uint32(len(hhea)))
	writeDir(1, "hmtx", uint32(hmtxOff), hmtxDeclaredLen)
	writeDir(2, "maxp", uint32(maxpOff), uint32(len(maxp)))

	copy(buf[hheaOff:], hhea)
	copy(buf[maxpOff:], maxp)
	copy(buf[hmtxOff:], hmtxPayload)
	return buf
}

func TestNormalizeTruncatedSFNTHmtx_CompleteFastPathZeroAlloc(t *testing.T) {
	// 2 longHorMetrics (8 bytes) + 1 trailing LSB (2 bytes) = 10 bytes.
	hmtx := make([]byte, 10)
	binary.BigEndian.PutUint16(hmtx[0:2], 500)
	binary.BigEndian.PutUint16(hmtx[2:4], 10)
	binary.BigEndian.PutUint16(hmtx[4:6], 600)
	binary.BigEndian.PutUint16(hmtx[6:8], 20)
	binary.BigEndian.PutUint16(hmtx[8:10], 30)

	orig := buildTestSFNTForHmtx(3, 2, hmtx, uint32(len(hmtx)))
	got := normalizeTruncatedSFNTHmtx(orig)
	if &got[0] != &orig[0] || len(got) != len(orig) {
		t.Fatalf("complete hmtx should return original slice without allocating")
	}
}

func TestNormalizeTruncatedSFNTHmtx_PadsMissingTrailingLSBs(t *testing.T) {
	// 2 longHorMetrics (8 bytes), numGlyphs=5 -> needs 8 + 3*2 = 14 bytes, truncated to 10 bytes (1 LSB present).
	hmtx := make([]byte, 10)
	neg30 := int16(-30)
	neg5 := int16(-5)
	binary.BigEndian.PutUint16(hmtx[0:2], 515)
	binary.BigEndian.PutUint16(hmtx[2:4], uint16(neg30))
	binary.BigEndian.PutUint16(hmtx[4:6], 600)
	binary.BigEndian.PutUint16(hmtx[6:8], 15)
	binary.BigEndian.PutUint16(hmtx[8:10], uint16(neg5))

	orig := buildTestSFNTForHmtx(5, 2, hmtx, 10)
	got := normalizeTruncatedSFNTHmtx(orig)

	hmtxDir := 12 + 1*16
	newOff := int(binary.BigEndian.Uint32(got[hmtxDir+8 : hmtxDir+12]))
	newLen := int(binary.BigEndian.Uint32(got[hmtxDir+12 : hmtxDir+16]))
	if newLen != 14 {
		t.Fatalf("normalized hmtx len = %d, want 14", newLen)
	}
	if newOff+newLen != len(got) {
		t.Fatalf("normalized hmtx range [%d:%d] != len %d", newOff, newOff+newLen, len(got))
	}
	padded := got[newOff : newOff+newLen]
	if aw := binary.BigEndian.Uint16(padded[0:2]); aw != 515 {
		t.Fatalf("metric[0].advance = %d, want 515", aw)
	}
	if lsb := int16(binary.BigEndian.Uint16(padded[2:4])); lsb != -30 {
		t.Fatalf("metric[0].lsb = %d, want -30", lsb)
	}
	if lsb2 := int16(binary.BigEndian.Uint16(padded[8:10])); lsb2 != -5 {
		t.Fatalf("trailing lsb[0] = %d, want -5", lsb2)
	}
	if lsb3 := int16(binary.BigEndian.Uint16(padded[10:12])); lsb3 != 0 {
		t.Fatalf("padded missing lsb[1] = %d, want 0", lsb3)
	}
	if lsb4 := int16(binary.BigEndian.Uint16(padded[12:14])); lsb4 != 0 {
		t.Fatalf("padded missing lsb[2] = %d, want 0", lsb4)
	}
}

func TestNormalizeTruncatedSFNTHmtx_TruncatedInsideLongMetricsClampsHhea(t *testing.T) {
	// hhea declares 4 longHorMetrics for 6 glyphs, but hmtx only has 6 bytes (1 complete metric + 2 leftover bytes).
	hmtx := make([]byte, 6)
	binary.BigEndian.PutUint16(hmtx[0:2], 700)
	binary.BigEndian.PutUint16(hmtx[2:4], 12)
	binary.BigEndian.PutUint16(hmtx[4:6], 999) // partial next advanceWidth: must NOT leak into LSBs!

	orig := buildTestSFNTForHmtx(6, 4, hmtx, 6)
	got := normalizeTruncatedSFNTHmtx(orig)

	hheaOff := int(binary.BigEndian.Uint32(got[12+8 : 12+12]))
	if clamped := binary.BigEndian.Uint16(got[hheaOff+34 : hheaOff+36]); clamped != 1 {
		t.Fatalf("hhea.numberOfHMetrics = %d, want 1", clamped)
	}
	hmtxDir := 12 + 1*16
	newOff := int(binary.BigEndian.Uint32(got[hmtxDir+8 : hmtxDir+12]))
	newLen := int(binary.BigEndian.Uint32(got[hmtxDir+12 : hmtxDir+16]))
	// 1*4 + (6-1)*2 = 14 bytes
	if newLen != 14 {
		t.Fatalf("normalized hmtx len = %d, want 14", newLen)
	}
	padded := got[newOff : newOff+newLen]
	if lsb := int16(binary.BigEndian.Uint16(padded[4:6])); lsb != 0 {
		t.Fatalf("first padded trailing LSB = %d, want 0 (must not copy partial metric bytes)", lsb)
	}
}
