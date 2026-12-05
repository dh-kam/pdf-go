package entity

import "testing"

func TestDictKeyFlagsSlashInsensitiveParityAndZeroAlloc(t *testing.T) {
	slashDict := NewDict()
	slashDict.Set(Name("/Type"), Name("/ExtGState"))
	slashDict.Set(Name("/CA"), NewReal(0.5))
	slashDict.Set(Name("/ca"), NewReal(0.5))
	slashDict.Set(Name("/BM"), Name("/Normal"))
	slashDict.Set(Name("/AIS"), NewBoolean(false))

	if got := slashDict.Get(Name("/CA")); got == nil {
		t.Fatal("expected /CA hit")
	}
	if got := slashDict.Get(Name("CA")); got == nil {
		t.Fatal("expected slash-insensitive CA hit")
	}
	if got := slashDict.Get(Name("/SMask")); got != nil {
		t.Fatalf("expected /SMask miss, got %v", got)
	}

	bareDict := NewDict()
	bareDict.Set(Name("Width"), NewInteger(640))
	bareDict.Set(Name("Height"), NewInteger(480))
	bareDict.Set(Name("Filter"), Name("FlateDecode"))
	bareDict.Set(Name("ColorSpace"), Name("DeviceRGB"))
	bareDict.Set(Name("BitsPerComponent"), NewInteger(8))

	if got := bareDict.Get(Name("Width")); got == nil {
		t.Fatal("expected Width hit")
	}
	if got := bareDict.Get(Name("/Width")); got == nil {
		t.Fatal("expected slash-insensitive /Width hit")
	}
	if got := bareDict.Get(Name("SMask")); got != nil {
		t.Fatalf("expected SMask miss, got %v", got)
	}

	allocs := testing.AllocsPerRun(100, func() {
		_ = bareDict.Get(Name("SMask"))
		_ = slashDict.Get(Name("/SMask"))
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs on dict miss fast path, got %v", allocs)
	}
}

func BenchmarkDictHotOperatorLookupMiss(b *testing.B) {
	d := NewDict()
	d.Set(Name("Type"), Name("ExtGState"))
	d.Set(Name("CA"), NewReal(1.0))
	d.Set(Name("ca"), NewReal(1.0))
	d.Set(Name("BM"), Name("Normal"))
	d.Set(Name("AIS"), NewBoolean(false))

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if d.Get(Name("SMask")) != nil {
			b.Fatal("unexpected hit")
		}
	}
}
