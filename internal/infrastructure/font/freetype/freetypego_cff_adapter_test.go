package freetype

import (
	"testing"

	ftcff "github.com/dh-kam/freetype-go/cff"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRawCFFFreeTypeGoFaceResolveGlyphIndex_MapsExternalCIDToLocalGID(t *testing.T) {
	face := &rawCFFFreeTypeGoFace{
		cidToGID: map[uint32]uint32{
			3296: 22,
		},
	}

	assert.Equal(t, 22, face.resolveGlyphIndex(3296))
	assert.Equal(t, 12, face.resolveGlyphIndex(12))
	assert.Equal(t, -1, face.resolveGlyphIndex(-1))
}

func TestRawCFFGlyphFontMatrix_ConcatenatesTopDictAndFDArrayMatrices(t *testing.T) {
	// Per Adobe TN #5176 §14.2 & Poppler FoFiType1C::getFontMatrix:
	// TopDict [0.001 0 0 0.001 0 0] * FDArray [1 0 0 1 0 0] == default [0.001 0 0 0.001 0 0]
	// (must NOT drop TopDict and fall back to FDArray unitsPerEm=1).
	fontDefaultCombined := &ftcff.CFF{
		TopDict: map[int][]float64{
			rawCFFOpFontMatrix: {0.001, 0, 0, 0.001, 0, 0},
		},
		FDSelect: &ftcff.FDSelect{Format: 0, GlyphFD: []uint16{0}},
		FontDicts: []ftcff.FontDict{
			{Dict: map[int][]float64{rawCFFOpFontMatrix: {1, 0, 0, 1, 0, 0}}},
		},
	}
	_, hasCustom := rawCFFGlyphFontMatrix(fontDefaultCombined, 0)
	assert.False(t, hasCustom)

	// Non-trivial concatenation: TopDict [0.001 0 0 0.001 0 0] * FDArray [2 0 0 2 0 0]
	// => [0.002 0 0 0.002 0 0] => unitsPerEm = 500.
	fontScaledCombined := &ftcff.CFF{
		TopDict: map[int][]float64{
			rawCFFOpFontMatrix: {0.001, 0, 0, 0.001, 0, 0},
		},
		FDSelect: &ftcff.FDSelect{Format: 0, GlyphFD: []uint16{0}},
		FontDicts: []ftcff.FontDict{
			{Dict: map[int][]float64{rawCFFOpFontMatrix: {2, 0, 0, 2, 0, 0}}},
		},
	}
	mat, hasCustom := rawCFFGlyphFontMatrix(fontScaledCombined, 0)
	require.True(t, hasCustom)
	assert.Equal(t, 500, mat.unitsPerEm)
}
