package renderer

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
)

func TestDefaultFontFallbackResolver_ResolveMissingCandidate_UsesDefaultFont(t *testing.T) {
	eval := NewEvaluator(nil)
	resolver := defaultFontFallbackResolver{}

	font, err := resolver.ResolveMissingCandidate(eval, entity.NewDict(), "Type1", "ABCDEF+CMR10")
	require.NoError(t, err)
	require.NotNil(t, font)
	assert.Equal(t, "Times New Roman", font.Name())

	font, err = resolver.ResolveMissingCandidate(eval, entity.NewDict(), "Type1", "XYZABC+SFRM1095")
	require.NoError(t, err)
	require.NotNil(t, font)
	assert.Equal(t, "Times New Roman", font.Name())
}

func TestDefaultFontFallbackResolver_ResolveNonRenderableCandidate_UsesDefaultFont(t *testing.T) {
	eval := NewEvaluator(nil)
	resolver := defaultFontFallbackResolver{}
	current := &encodingTestFont{
		widths: map[uint32]float64{65: 500},
		names:  map[uint32]string{65: "A"},
	}

	font, ok := resolver.ResolveNonRenderableCandidate(eval, entity.NewDict(), "Type1", "XYZABC+SFRM1095", current)
	require.True(t, ok)
	require.NotNil(t, font)
	assert.Equal(t, "Times New Roman", font.Name())
}

func TestIsNarrowSystemFontFallback_OnlyAllowsUbuntuFamily(t *testing.T) {
	assert.True(t, isNarrowSystemFontFallback("Ubuntu"))
	assert.True(t, isNarrowSystemFontFallback("Ubuntu-Regular"))
	assert.True(t, isNarrowSystemFontFallback("ABCDEF+Ubuntu-Regular"))

	assert.False(t, isNarrowSystemFontFallback(""))
	assert.False(t, isNarrowSystemFontFallback("Helvetica"))
	assert.False(t, isNarrowSystemFontFallback("XYZABC+CMR10"))
}

func TestBuildPopplerFcPattern_FontDescriptorFamilyOverridesBase14(t *testing.T) {
	eval := NewEvaluator(nil)

	fd := entity.NewDict()
	fd.Set(entity.Name("FontFamily"), entity.NewString("Times New Roman"))
	fd.Set(entity.Name("FontWeight"), entity.NewInteger(700))
	fd.Set(entity.Name("FontStretch"), entity.Name("Normal"))
	fd.Set(entity.Name("Flags"), entity.NewInteger(34))

	fontDict := entity.NewDict()
	fontDict.Set(entity.Name("FontDescriptor"), fd)

	assert.Equal(t,
		"Times New Roman:lang=xx:weight=200:width=100",
		buildPopplerFcPattern(eval, fontDict, "TrueType", "TimesNewRomanPS-BoldMT"),
	)
	assert.Equal(t,
		"ArialNarrow:lang=xx",
		buildPopplerFcPattern(eval, entity.NewDict(), "TrueType", "ArialNarrow"),
	)
	assert.Equal(t,
		"Times New Roman:lang=xx",
		buildPopplerFcPattern(eval, entity.NewDict(), "CIDFontType2", "Times New Roman"),
	)
}

func TestApplyCIDFontWidthsFromDict_PopulatesWidthsByCode(t *testing.T) {
	eval := NewEvaluator(nil)
	base := &glyphRenderTestFont{
		name:    "ExternalTTF",
		charMap: map[uint32]uint32{57: 28},
		upem:    2048,
	}
	cidFont := &cidIdentityFont{
		base:                   base,
		useExternalUnicodeCMap: true,
	}
	dict := entity.NewDict()
	dict.Set(entity.Name("W"), entity.NewArray(
		entity.NewInteger(57),
		entity.NewArray(entity.NewReal(593.262)),
	))
	mapped := eval.applyFontMetricsFromDict(dict, cidFont)
	typed, ok := unwrapCharCodeWidthFont(mapped)
	require.True(t, ok)
	w, found := typed.GetCharCodeWidth(57)
	require.True(t, found)
	assert.InDelta(t, 593.262*2048.0/1000.0, w, 1e-6)
}
