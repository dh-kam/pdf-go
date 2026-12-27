package parser

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
)

func TestContentStreamArenaNestedArraysAndDictIsolation(t *testing.T) {
	stream := []byte(`[[1.5 (alpha)] [2.5 (beta)]] << /Arr [3.5 (gamma)] /Val 4.5 >> [(delta) -12.5 (eps)]`)
	lex := NewLexerBytesNoNumberValue(stream)
	p := AcquireContentStreamParser(lex, nil, true)
	defer p.Release()

	// 1. Nested array: outer uses arena slab, inner falls back cleanly without aliasing.
	obj1, err := p.ParseObject()
	if err != nil {
		t.Fatalf("parse nested array: %v", err)
	}
	outer, ok := obj1.(*entity.Array)
	if !ok || outer.Len() != 2 {
		t.Fatalf("outer = %T len=%d, want *entity.Array len=2", obj1, outer.Len())
	}
	in0 := outer.Get(0).(*entity.Array)
	in1 := outer.Get(1).(*entity.Array)
	if in0.Get(0).(*entity.Real).Value() != 1.5 || in0.Get(1).(*entity.String).Value() != "alpha" {
		t.Fatalf("in0 mismatch: %v", in0)
	}
	if in1.Get(0).(*entity.Real).Value() != 2.5 || in1.Get(1).(*entity.String).Value() != "beta" {
		t.Fatalf("in1 mismatch: %v", in1)
	}

	// 2. Dict: must NOT allocate its contents from the ephemeral arena so they survive reset.
	obj2, err := p.ParseObject()
	if err != nil {
		t.Fatalf("parse dict: %v", err)
	}
	dict := obj2.(*entity.Dict)

	// Reset ephemeral operands and parse a third array that overwrites arena slots.
	p.ResetEphemeralOperands()
	obj3, err := p.ParseObject()
	if err != nil {
		t.Fatalf("parse third array: %v", err)
	}
	arr3 := obj3.(*entity.Array)
	if arr3.Len() != 3 || arr3.Get(0).(*entity.String).Value() != "delta" ||
		arr3.Get(1).(*entity.Real).Value() != -12.5 || arr3.Get(2).(*entity.String).Value() != "eps" {
		t.Fatalf("arr3 mismatch: %v", arr3)
	}

	// Verify dict contents remained completely intact after arena reset & overwrite.
	dArr := dict.Get(entity.Name("/Arr")).(*entity.Array)
	if dArr.Len() != 2 || dArr.Get(0).(*entity.Real).Value() != 3.5 || dArr.Get(1).(*entity.String).Value() != "gamma" {
		t.Fatalf("dict /Arr corrupted after arena reset: %v", dArr)
	}
	if dict.Get(entity.Name("/Val")).(*entity.Real).Value() != 4.5 {
		t.Fatalf("dict /Val corrupted after arena reset")
	}
}

func TestContentStreamArenaLargeArraySpill(t *testing.T) {
	var buf bytes.Buffer
	buf.WriteByte('[')
	const count = ephemeralArrayItemCap + 40
	for i := 0; i < count; i++ {
		if i%2 == 0 {
			fmt.Fprintf(&buf, "(s%d) ", i)
		} else {
			fmt.Fprintf(&buf, "%d.25 ", i)
		}
	}
	buf.WriteByte(']')

	lex := NewLexerBytesNoNumberValue(buf.Bytes())
	p := AcquireContentStreamParser(lex, nil, true)
	defer p.Release()

	obj, err := p.ParseObject()
	if err != nil {
		t.Fatalf("parse large array: %v", err)
	}
	arr := obj.(*entity.Array)
	if arr.Len() != count {
		t.Fatalf("len = %d, want %d", arr.Len(), count)
	}
	for i := 0; i < count; i++ {
		if i%2 == 0 {
			want := fmt.Sprintf("s%d", i)
			if got := arr.Get(i).(*entity.String).Value(); got != want {
				t.Fatalf("item %d = %q, want %q", i, got, want)
			}
		} else {
			want := float64(i) + 0.25
			if got := arr.Get(i).(*entity.Real).Value(); got != want {
				t.Fatalf("item %d = %v, want %v", i, got, want)
			}
		}
	}
}
