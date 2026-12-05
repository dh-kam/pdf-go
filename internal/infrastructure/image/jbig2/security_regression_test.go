package jbig2

import (
	"encoding/binary"
	"testing"
)

func TestJBIG2RejectsOversizedDimensionsAndSymbolCounts(t *testing.T) {
	// 1. Oversized region info (width=100000, height=100000)
	regData := make([]byte, regionInfoLength)
	binary.BigEndian.PutUint32(regData[0:4], 100000)
	binary.BigEndian.PutUint32(regData[4:8], 100000)
	if _, _, err := parseRegionInfo(regData); err == nil {
		t.Fatalf("expected parseRegionInfo to reject 100000x100000 region")
	}

	// 2. Oversized halftone gridW*gridH (gridW=65536, gridH=65536 -> 16GB uint32 slice)
	htData := make([]byte, regionInfoLength+1+20)
	binary.BigEndian.PutUint32(htData[0:4], 10)
	binary.BigEndian.PutUint32(htData[4:8], 10)
	binary.BigEndian.PutUint32(htData[regionInfoLength+1:regionInfoLength+5], 65536)
	binary.BigEndian.PutUint32(htData[regionInfoLength+5:regionInfoLength+9], 65536)
	if _, err := parseHalftoneRegionSegment(htData); err == nil {
		t.Fatalf("expected parseHalftoneRegionSegment to reject 65536x65536 grid")
	}

	// 3. Oversized symbol dictionary counts (numNewSyms=0x7FFFFFFF)
	symData := make([]byte, 2+8)
	binary.BigEndian.PutUint16(symData[0:2], 0x0001) // huff=1 (no AT pixels)
	binary.BigEndian.PutUint32(symData[2:6], 0x7FFFFFFF)
	binary.BigEndian.PutUint32(symData[6:10], 0x7FFFFFFF)
	if _, err := parseSymbolDictionarySegment(symData); err == nil {
		t.Fatalf("expected parseSymbolDictionarySegment to reject 0x7FFFFFFF symbol count")
	}

	// 4. Placeholder image with malicious header dimensions must not OOM
	dec := NewDecoder()
	img := dec.createPlaceholderImage(&JBIG2Header{Width: 1000000, Height: 1000000})
	if img.Bounds().Dx() > maxJBIG2Dimension || img.Bounds().Dy() > maxJBIG2Dimension {
		t.Fatalf("placeholder image exceeded safe bounds: %v", img.Bounds())
	}

	// 5. Valid small region info non-regression
	validReg := make([]byte, regionInfoLength)
	binary.BigEndian.PutUint32(validReg[0:4], 64)
	binary.BigEndian.PutUint32(validReg[4:8], 32)
	info, _, err := parseRegionInfo(validReg)
	if err != nil || info.width != 64 || info.height != 32 {
		t.Fatalf("valid parseRegionInfo = (%+v, %v), want 64x32", info, err)
	}
}
