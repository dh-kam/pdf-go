package standard

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// URW AFM files key glyphs by StandardEncoding code, while StandardFont renders
// glyph IDs as Unicode code points. Names must resolve to their Unicode value,
// not to the AFM code (e.g. quotesingle is AFM code 169 = U+00A9, and
// quoteright is AFM code 39 = U+0027 although it is U+2019).
func TestStandardFontGlyphIDByNameUsesUnicodeOutsideASCII(t *testing.T) {
	font, ok := GetFont("Helvetica")
	require.True(t, ok)

	cases := map[string]uint32{
		"quotesingle": 0x27,
		"grave":       0x60,
		"quoteright":  0x2019,
		"quoteleft":   0x2018,
		"A":           'A',
	}
	for name, want := range cases {
		glyph, found := font.GlyphIDByName(name)
		require.True(t, found, name)
		assert.Equal(t, want, glyph, name)
	}
}
