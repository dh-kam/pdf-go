package renderer

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fixedGlyphWidth(width float64) func(rune) float64 {
	return func(rune) float64 { return width }
}

// Mirrors Poppler AnnotAppearanceBuilder::drawText single-line layout
// (Annot.cc:4738-4858) for a Courier-like 0.6 em advance; y = 0.5*dy - 0.4*fontSize.
func TestAnnotationLayoutSingleLineTextQuadding(t *testing.T) {
	da := "/CourierNew 16 Tf 0 g"
	cases := map[int]string{
		0: "2.50 ", // borderWidth(0.5)+2
		1: "2.85 ", // (dx - usedWidth)/2 with dx=15.307, usedWidth=9.6
		2: "3.21 ", // dx - borderWidth - 2 - usedWidth
	}
	for quadding, wantX := range cases {
		layout, ok := annotationLayoutSingleLineText(da, fixedGlyphWidth(0.6), []rune("8"), 16, 15.307, 18.992, 0.5, quadding, 0)
		require.True(t, ok)
		assert.Contains(t, layout.commands, wantX+"3.10 Tm", "quadding %d", quadding)
		assert.Contains(t, layout.commands, "(8) Tj")
	}
}

func TestAnnotationLayoutCombCentersEachCharacterInItsCell(t *testing.T) {
	layout, ok := annotationLayoutSingleLineText("/F 16 Tf 0 g", fixedGlyphWidth(0.6), []rune("8888"), 16, 57.26, 18.992, 0.5, 0, 4)
	require.True(t, ok)

	// cell width w=(57.26-2*0.5)/4=14.065, char advance 9.6 => each glyph is
	// offset 0.5*(14.065-9.6)=2.23 into its cell, then advances one cell.
	assert.Equal(t, 4, strings.Count(layout.commands, "(8) Tj"))
	assert.Contains(t, layout.commands, "2.23 0 Td")
	assert.Contains(t, layout.commands, "14.06 0 Td")
}

func TestAnnotationLayoutAutoFontSize(t *testing.T) {
	layout, ok := annotationLayoutSingleLineText("/F 0 Tf 0 g", fixedGlyphWidth(0.5), []rune("ab"), 0, 100, 20, 1, 0, 0)
	require.True(t, ok)
	assert.Equal(t, 18.0, layout.fontSize)
	assert.Contains(t, layout.da, "18.00 Tf")
}

func TestAnnotationLayoutRejectsEmptyOrZeroSize(t *testing.T) {
	_, ok := annotationLayoutSingleLineText("/F 12 Tf", fixedGlyphWidth(0.5), nil, 12, 100, 20, 1, 0, 0)
	assert.False(t, ok)
	_, ok = annotationLayoutSingleLineText("/F 0 Tf", fixedGlyphWidth(0.5), []rune("x"), 0, 4, 4, 2, 0, 0)
	assert.False(t, ok)
}
