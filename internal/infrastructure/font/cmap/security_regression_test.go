package cmap

import (
	"encoding/binary"
	"strings"
	"testing"
)

func TestCMapGuardsUint32WraparoundAndRangeOOM(t *testing.T) {
	// 1. Text CMap single-range wraparound bomb: <00000000> <FFFFFFFF> 0
	maliciousText := "/CIDRange <00000000> <FFFFFFFF> 0 def"
	p := NewParser(strings.NewReader(maliciousText))
	if _, err := p.Parse(); err == nil {
		t.Fatalf("expected error for 4B-entry text CMap range")
	}

	// 2. Text CMap array-range bomb
	maliciousArray := "/CIDRange [<00000000> <00100000> 0] def"
	p2 := NewParser(strings.NewReader(maliciousArray))
	if _, err := p2.Parse(); err == nil {
		t.Fatalf("expected error for oversized array CMap range")
	}

	// 3. Binary Format 12 wraparound bomb (start=0, end=0xFFFFFFFF)
	f12 := make([]byte, 12+12)
	binary.BigEndian.PutUint32(f12[0:4], 0)  // reserved
	binary.BigEndian.PutUint32(f12[4:8], 24) // length
	binary.BigEndian.PutUint32(f12[8:12], 0) // language
	// Note: parseFormat12 expects pos at reserved after format uint16; build header accordingly:
	f12 = make([]byte, 12+12)
	// parseFormat12 reads: skip 4 (2 reserved + 2? no, 4 reserved), length(4), language(4), numGroups(4) -> 16 bytes header + 12 bytes group
	f12 = make([]byte, 16+12)
	binary.BigEndian.PutUint32(f12[4:8], 28)           // length
	binary.BigEndian.PutUint32(f12[8:12], 0)           // language
	binary.BigEndian.PutUint32(f12[12:16], 1)          // numGroups
	binary.BigEndian.PutUint32(f12[16:20], 0)          // startCharCode
	binary.BigEndian.PutUint32(f12[20:24], 0xFFFFFFFF) // endCharCode
	binary.BigEndian.PutUint32(f12[24:28], 1)          // startGlyphID

	bp := NewBinaryParser(f12)
	cmapObj := &BaseCMap{cidMapping: make(map[uint32]uint32)}
	if err := bp.parseFormat12(cmapObj, 3, 10); err == nil {
		t.Fatalf("expected error for Format 12 uint32 wraparound range")
	}

	// 4. Valid small CIDRange non-regression
	validText := "/CIDRange <0020> <0025> 100 def"
	pValid := NewParser(strings.NewReader(validText))
	cm, err := pValid.Parse()
	if err != nil {
		t.Fatalf("valid CMap parse failed: %v", err)
	}
	if cid, ok := cm.LookupCID(0x22); !ok || cid != 102 {
		t.Fatalf("valid CMap LookupCID(0x22) = (%d, %v), want (102, true)", cid, ok)
	}
}
