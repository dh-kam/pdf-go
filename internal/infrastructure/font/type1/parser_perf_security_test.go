package type1

import (
	"bytes"
	"fmt"
	"testing"
)

func buildSyntheticType1Subrs(count int, declareZero bool) []byte {
	var buf bytes.Buffer
	// Leading newline exercises findToken whitespace-offset handling.
	if declareZero {
		buf.WriteString("\n/Private 8 dict dup begin\n/lenIV -1 def\n/Subrs 0 array\n")
	} else {
		fmt.Fprintf(&buf, "\n/Private 8 dict dup begin\n/lenIV -1 def\n/Subrs %d array\n", count)
	}
	// Minimal unencrypted charstring: 0 500 hsbw endchar
	cs := []byte{139, 248, 136, 13, 14}
	for i := 0; i < count; i++ {
		fmt.Fprintf(&buf, "dup %d %d RD ", i, len(cs))
		buf.Write(cs)
		buf.WriteString(" NP\n")
	}
	buf.WriteString("ND\n/CharStrings 1 dict dup begin\n/.notdef 5 RD ")
	buf.Write(cs)
	buf.WriteString(" ND\nend\n")
	return buf.Bytes()
}

func TestParseType1SubrsPreallocatesAndStopsAtCharStrings(t *testing.T) {
	data := buildSyntheticType1Subrs(512, false)
	subrs, err := parseType1Subrs(data, -1)
	if err != nil {
		t.Fatalf("parseType1Subrs failed: %v", err)
	}
	if len(subrs) != 512 {
		t.Fatalf("expected 512 subrs, got %d", len(subrs))
	}
	for i := 0; i < 512; i++ {
		if len(subrs[i]) == 0 {
			t.Fatalf("subr %d is unexpectedly empty", i)
		}
	}
}

func TestParseType1SubrsAdversarialOOMGuards(t *testing.T) {
	cases := []struct {
		name string
		data string
	}{
		{
			name: "huge_declared_count",
			data: "\n/Subrs 999999999 array\ndup 0 2 RD \x0e\x0e NP\nND\n/CharStrings",
		},
		{
			name: "huge_subr_index",
			data: "\n/Subrs 1 array\ndup 999999999 2 RD \x0e\x0e NP\ndup 0 2 RD \x0e\x0e NP\nND\n/CharStrings",
		},
		{
			name: "negative_declared_count",
			data: "\n/Subrs -50 array\ndup 0 2 RD \x0e\x0e NP\nND\n/CharStrings",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			subrs, err := parseType1Subrs([]byte(tc.data), -1)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(subrs) > maxType1Subrs {
				t.Fatalf("subrs length %d exceeded cap %d", len(subrs), maxType1Subrs)
			}
		})
	}
}

func TestCharStringCountCommandsParityWithDecode(t *testing.T) {
	samples := [][]byte{
		{139, 248, 136, 13, 14},                            // hsbw + endchar
		{139, 149, 21, 149, 139, 5, 139, 6, 149, 7, 9, 14}, // rmoveto, rlineto, hlineto, vlineto, closepath, endchar
		{139, 149, 159, 169, 179, 189, 8, 14},              // rrcurveto + endchar
		{12},                                               // truncated escape -> error (0)
		{247},                                              // truncated int -> error (0)
	}
	for i, raw := range samples {
		cmds, err := NewCharStringDecoderWithSubrs(raw, nil).Decode()
		want := 0
		if err == nil {
			want = len(cmds)
		}
		got := type1CharStringCommandCount(raw)
		if got != want {
			t.Fatalf("sample %d: type1CharStringCommandCount=%d, want %d", i, got, want)
		}
	}
}

func BenchmarkParseType1Subrs512(b *testing.B) {
	b.Run("DeclaredCount", func(b *testing.B) {
		data := buildSyntheticType1Subrs(512, false)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			subrs, err := parseType1Subrs(data, -1)
			if err != nil || len(subrs) != 512 {
				b.Fatalf("unexpected result: len=%d err=%v", len(subrs), err)
			}
		}
	})
	b.Run("ZeroDeclaredGeometricGrowth", func(b *testing.B) {
		data := buildSyntheticType1Subrs(512, true)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			subrs, err := parseType1Subrs(data, -1)
			if err != nil || len(subrs) != 512 {
				b.Fatalf("unexpected result: len=%d err=%v", len(subrs), err)
			}
		}
	})
}
