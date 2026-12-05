package truetype

// GlyphNameToUnicode maps an Adobe glyph name to its Unicode scalar value using
// the same Poppler-compatible Adobe Glyph List tables used for TrueType glyph
// lookup. It is exported for font packages that need name-to-Unicode mapping
// without depending on TrueType internals.
func GlyphNameToUnicode(name string) (rune, bool) {
	return glyphNameToUnicode(name)
}
