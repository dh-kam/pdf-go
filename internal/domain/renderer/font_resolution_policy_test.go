package renderer

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
	"github.com/dh-kam/pdf-go/internal/infrastructure/font/standard"
)

func TestResolveFirstDescendantFontDict_ResolvesDirectAndRef(t *testing.T) {
	childDict := entity.NewDict()
	childDict.Set(entity.Name("Subtype"), entity.Name("CIDFontType2"))

	t.Run("direct", func(t *testing.T) {
		eval := NewEvaluator(nil)
		parent := entity.NewDict()
		parent.Set(entity.Name("DescendantFonts"), entity.NewArray(childDict))

		resolved, ok := eval.resolveFirstDescendantFontDict(parent)
		require.True(t, ok)
		assert.Same(t, childDict, resolved)
	})

	t.Run("ref", func(t *testing.T) {
		ref := entity.NewRef(10, 0)
		eval := NewEvaluator(&testMapXRef{
			objects: map[entity.Ref]entity.Object{
				ref: childDict,
			},
		})
		parent := entity.NewDict()
		parent.Set(entity.Name("DescendantFonts"), entity.NewArray(ref))

		resolved, ok := eval.resolveFirstDescendantFontDict(parent)
		require.True(t, ok)
		assert.Same(t, childDict, resolved)
	})
}

func TestResolveType0FontCandidate_DelegatesToResolverForDescendantSubtype(t *testing.T) {
	font, ok := standard.GetFont("Helvetica")
	require.True(t, ok)

	descendant := entity.NewDict()
	descendant.Set(entity.Name("Subtype"), entity.Name("CIDFontType2"))

	parent := entity.NewDict()
	parent.Set(entity.Name("DescendantFonts"), entity.NewArray(descendant))

	eval := NewEvaluator(nil)
	resolver := &stubFontCandidateResolver{font: font}
	eval.fontResolver = resolver

	resolved := eval.resolveType0FontCandidate(parent, "ParentType0")
	require.NotNil(t, resolved)
	require.True(t, resolver.called)
	assert.Equal(t, "CIDFontType2", resolver.subtype)
	assert.Equal(t, "ParentType0", resolver.base)
}

func TestWrapCIDFontType0CWithCIDToGIDMap_DefaultKeepsRawCIDGlyphIDs(t *testing.T) {
	eval := NewEvaluator(nil)
	font := &cidToGIDMapTestFont{
		glyphRenderTestFont: &glyphRenderTestFont{
			name:    "RawCIDType0C",
			charMap: map[uint32]uint32{3296: 3296},
		},
		cidToGID: map[uint32]uint32{3296: 22},
	}

	wrapped := eval.wrapCIDFontType0CWithCIDToGIDMap(font)

	require.IsType(t, &cidDirectFont{}, wrapped)
	assert.True(t, wrapped.IsCIDFont())
	glyph, err := wrapped.CharCodeToGlyph(3296)
	require.NoError(t, err)
	assert.Equal(t, uint32(3296), glyph)
}

func TestDefaultFontCandidateResolver_Type3ReturnsFont(t *testing.T) {
	eval := NewEvaluator(nil)
	resolved := defaultFontCandidateResolver{}.ResolveCandidate(eval, entity.NewDict(), "Type3", "Type3Font", nil, assert.AnError)
	assert.NotNil(t, resolved)
}

type cidToGIDMapTestFont struct {
	*glyphRenderTestFont
	cidToGID map[uint32]uint32
}

func (f *cidToGIDMapTestFont) CIDToGIDMap() (map[uint32]uint32, bool) {
	return f.cidToGID, len(f.cidToGID) > 0
}

func TestSharedEmbeddedFontCache_ReusesAcrossEvaluatorsConcurrently(t *testing.T) {
	minimalType1 := []byte(`%!PS-AdobeFont-1.0: SharedTestFont 001.001
/FontName /SharedTestFont def
/FontInfo 2 dict dup begin
  /ItalicAngle 0 def
  /isFixedPitch false def
end readonly def
/FontBBox [0 -200 1000 800] readonly def
`)
	e1 := NewEvaluator(nil)
	e2 := NewEvaluator(nil)

	f1 := e1.embeddedType1FontFromBytes(minimalType1)
	require.NotNil(t, f1)
	f2 := e2.embeddedType1FontFromBytes(minimalType1)
	require.NotNil(t, f2)
	assert.Same(t, f1, f2, "separate Evaluators must reuse shared embedded Type1 font")

	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			ev := NewEvaluator(nil)
			f := ev.embeddedType1FontFromBytes(minimalType1)
			require.NotNil(t, f)
			for code := uint32(32); code < 140; code++ {
				gid, err := f.CharCodeToGlyph(code)
				require.NoError(t, err)
				_, err = f.GetGlyphWidth(gid)
				require.NoError(t, err)
				_ = f.GlyphName(gid)
			}
		}(worker)
	}
	wg.Wait()
}

func TestResolveType0FontCandidate_CustomEncodingCMap(t *testing.T) {
	// Simulate an ePapyrus/Hancom WinCharSetFFFF-H2 Type0 font whose /Encoding
	// is an embedded CMap stream mapping character codes to CIDs before
	// descendant /CIDToGIDMap and /W width lookups.
	cmapBytes := []byte(`%!PS-Adobe-3.0 Resource-CMap
/CIDInit /ProcSet findresource begin
12 dict begin
begincmap
1 begincodespacerange
<0000> <ffff>
endcodespacerange
1 begincidchar
<0020> 42
endcidchar
2 begincidrange
<0000> <7eff> 100
<7f00> <ffff> 0
endcidrange
endcmap
end
end
`)
	encodingStream := entity.NewStream(entity.NewDict(), cmapBytes)

	// Descendant CIDToGIDMap stream: 2-byte big-endian GIDs indexed by CID.
	// CID 0 -> GID 5, CID 1 -> GID 77, CID 42 -> GID 333, CID 101 -> GID 999.
	cidToGIDRaw := make([]byte, 204)
	cidToGIDRaw[0*2], cidToGIDRaw[0*2+1] = 0, 5
	cidToGIDRaw[1*2], cidToGIDRaw[1*2+1] = 0, 77
	cidToGIDRaw[42*2], cidToGIDRaw[42*2+1] = 0x01, 0x4D   // 333
	cidToGIDRaw[101*2], cidToGIDRaw[101*2+1] = 0x03, 0xE7 // 999
	cidToGIDStream := entity.NewStream(entity.NewDict(), cidToGIDRaw)

	descendant := entity.NewDict()
	descendant.Set(entity.Name("Subtype"), entity.Name("CIDFontType2"))
	descendant.Set(entity.Name("CIDToGIDMap"), cidToGIDStream)
	descendant.Set(entity.Name("DW"), entity.NewInteger(1000))
	// /W [ 0 [ 500 620 ] 42 [ 333 ] ]
	descendant.Set(entity.Name("W"), entity.NewArray(
		entity.NewInteger(0),
		entity.NewArray(entity.NewInteger(500), entity.NewInteger(620)),
		entity.NewInteger(42),
		entity.NewArray(entity.NewInteger(333)),
	))

	parent := entity.NewDict()
	parent.Set(entity.Name("Subtype"), entity.Name("Type0"))
	parent.Set(entity.Name("Encoding"), encodingStream)
	parent.Set(entity.Name("DescendantFonts"), entity.NewArray(descendant))

	baseFont := &glyphRenderTestFont{
		name: "CustomCMapBase",
		charMap: map[uint32]uint32{
			0: 0, 5: 5, 77: 77, 333: 333, 999: 999,
		},
	}

	eval := NewEvaluator(nil)
	eval.fontResolver = &stubFontCandidateResolver{font: baseFont}

	resolved := eval.resolveType0FontCandidate(parent, "CustomType0")
	require.NotNil(t, resolved)
	assert.True(t, resolved.IsCIDFont())

	// <7f01> maps via <7f00>..<ffff> -> CID 1 -> GID 77, width 620.
	gid, err := resolved.CharCodeToGlyph(0x7f01)
	require.NoError(t, err)
	assert.Equal(t, uint32(77), gid)

	// <0020> maps via begincidchar (overrides range) -> CID 42 -> GID 333, width 333.
	gid, err = resolved.CharCodeToGlyph(0x0020)
	require.NoError(t, err)
	assert.Equal(t, uint32(333), gid)

	// <0001> maps via <0000>..<7eff> -> CID 101 -> GID 999, default DW 1000.
	gid, err = resolved.CharCodeToGlyph(0x0001)
	require.NoError(t, err)
	assert.Equal(t, uint32(999), gid)

	typed, ok := unwrapCharCodeWidthFont(resolved)
	require.True(t, ok)

	w, found := typed.GetCharCodeWidth(0x7f01)
	require.True(t, found)
	assert.Equal(t, 620.0, w)

	w, found = typed.GetCharCodeWidth(0x0020)
	require.True(t, found)
	assert.Equal(t, 333.0, w)

	w, found = typed.GetCharCodeWidth(0x0001)
	require.True(t, found)
	assert.Equal(t, 1000.0, w)
}

func TestType0EncodingCMapNestedRangesAndUnmappedFallback(t *testing.T) {
	cmap := parseCIDEncodingCMapData([]byte(`
begincmap
3 begincidrange
<0000> <ffff> 1000
<0010> <0020> 200
<0030> <0040> 300
endcidrange
endcmap
`))
	require.NotNil(t, cmap)

	// Code 0x0050 falls after both inner subranges but inside the enclosing [0x0000, 0xffff].
	cid, ok := cmap.mapCodeToCID(0x0050)
	require.True(t, ok)
	assert.Equal(t, uint32(1000+0x0050), cid)

	// Code inside an inner range matches the inner range.
	cid, ok = cmap.mapCodeToCID(0x0035)
	require.True(t, ok)
	assert.Equal(t, uint32(305), cid)

	// Unmapped code falls back to CID 0.
	small := parseCIDEncodingCMapData([]byte(`
begincmap
1 begincidrange
<7f00> <7f0f> 10
endcidrange
endcmap
`))
	require.NotNil(t, small)
	_, ok = small.mapCodeToCID(0x0001)
	assert.False(t, ok)
}
