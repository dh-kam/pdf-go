package renderer

import (
	"fmt"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
)

type widthMappedFont struct {
	base                        entity.Font
	widths                      map[uint32]float64
	widthsByCode                map[uint32]float64
	defaultWidth                float64
	forceDefaultWidthForMissing bool
}

type encodedFont struct {
	base         entity.Font
	glyphByCode  map[uint32]uint32
	nameByCode   map[uint32]string
	defaultWidth float64
}

type glyphSourceOverrideFont struct {
	base      entity.Font
	overrides map[uint32]glyphSourceOverride
}

type type1CCodeToGIDFont struct {
	base         entity.Font
	sourceByCode map[uint32]glyphSourceOverride
	targetByCode map[uint32]uint32
	nameByCode   map[uint32]string
	cacheBBox    [4]float64
	cacheUnits   uint16
	hasCacheBBox bool
}

type cidToGIDMappedFont struct {
	base     entity.Font
	cidToGID map[uint32]uint32
}

type cidDirectFont struct {
	base entity.Font
}

type fontBBoxOverrideFont struct {
	base entity.Font
	bbox [4]float64
}

type glyphSourceOverride struct {
	font  entity.Font
	glyph uint32
}

type transformedGlyphBitmapRenderer interface {
	RenderGlyphBitmapTransformedPhased(glyph uint32, sizePt, scaleX, scaleY, phaseX, phaseY float64) ([]byte, int, int, int, int, error)
}

type matrixGlyphBitmapRenderer interface {
	RenderGlyphBitmapMatrixPhased(glyph uint32, sizePt float64, matrix [4]float64, phaseX, phaseY float64) ([]byte, int, int, int, int, error)
}

type fontBaseUnwrapper interface {
	BaseFont() entity.Font
}

const type1CCodeGlyphTokenBase = uint32(0xC1000000)

func encodeType1CCodeGlyphToken(code uint32) uint32 {
	return type1CCodeGlyphTokenBase + (code & 0xff)
}

func decodeType1CCodeGlyphToken(glyph uint32) (uint32, bool) {
	if glyph < type1CCodeGlyphTokenBase || glyph >= type1CCodeGlyphTokenBase+256 {
		return 0, false
	}
	return glyph - type1CCodeGlyphTokenBase, true
}

func unwrapBitmapGlyphRenderer(font entity.Font) (entity.BitmapGlyphRenderer, bool) {
	if renderer, ok := font.(entity.BitmapGlyphRenderer); ok {
		return renderer, true
	}
	if unwrapper, ok := font.(fontBaseUnwrapper); ok {
		return unwrapBitmapGlyphRenderer(unwrapper.BaseFont())
	}
	return nil, false
}

func unwrapBitmapGlyphRendererPhased(font entity.Font) (entity.BitmapGlyphRendererPhased, bool) {
	if renderer, ok := font.(entity.BitmapGlyphRendererPhased); ok {
		return renderer, true
	}
	if unwrapper, ok := font.(fontBaseUnwrapper); ok {
		return unwrapBitmapGlyphRendererPhased(unwrapper.BaseFont())
	}
	return nil, false
}

func unwrapTransformedGlyphBitmapRenderer(font entity.Font) (transformedGlyphBitmapRenderer, bool) {
	if renderer, ok := font.(transformedGlyphBitmapRenderer); ok {
		return renderer, true
	}
	if unwrapper, ok := font.(fontBaseUnwrapper); ok {
		return unwrapTransformedGlyphBitmapRenderer(unwrapper.BaseFont())
	}
	return nil, false
}

func unwrapMatrixGlyphBitmapRenderer(font entity.Font) (matrixGlyphBitmapRenderer, bool) {
	if renderer, ok := font.(matrixGlyphBitmapRenderer); ok {
		return renderer, true
	}
	if unwrapper, ok := font.(fontBaseUnwrapper); ok {
		return unwrapMatrixGlyphBitmapRenderer(unwrapper.BaseFont())
	}
	return nil, false
}

// charCodeWidthFont reports a glyph width by PDF character code (the /Widths
// array index), independent of glyph-ID resolution. Implemented by
// widthMappedFont (see GetCharCodeWidth).
type charCodeWidthFont interface {
	GetCharCodeWidth(code uint32) (float64, bool)
}

// unwrapCharCodeWidthFont walks the BaseFont chain to find a font that carries
// the PDF /Widths array indexed by character code. The outermost wrapper at
// render time is often a non-metrics wrapper (e.g. fontBBoxOverrideFont) that
// does not implement GetCharCodeWidth itself, so a direct type assertion would
// miss it and fall back to a glyph-keyed lookup whose key diverged after a
// post-metrics source swap (doc_027 "fi"/apostrophe advance drift).
func unwrapCharCodeWidthFont(font entity.Font) (charCodeWidthFont, bool) {
	if cw, ok := font.(charCodeWidthFont); ok {
		return cw, true
	}
	if unwrapper, ok := font.(fontBaseUnwrapper); ok {
		return unwrapCharCodeWidthFont(unwrapper.BaseFont())
	}
	return nil, false
}

// BaseFont returns the underlying font for unwrapping.
func (f *widthMappedFont) BaseFont() entity.Font { return f.base }

// BaseFont returns the underlying font for unwrapping.
func (f *encodedFont) BaseFont() entity.Font { return f.base }

// BaseFont returns the underlying font for unwrapping.
func (f *glyphSourceOverrideFont) BaseFont() entity.Font { return f.base }

// BaseFont returns the underlying font for unwrapping.
func (f *type1CCodeToGIDFont) BaseFont() entity.Font { return f.base }

// BaseFont returns the underlying font for unwrapping.
func (f *fontBBoxOverrideFont) BaseFont() entity.Font { return f.base }

// BaseFont returns the underlying font for unwrapping.
func (f *cidDirectFont) BaseFont() entity.Font { return f.base }

type glyphIDByNameFont interface {
	GlyphIDByName(name string) (uint32, bool)
}

type encodingNameFont interface {
	EncodingName(code byte) string
}

type freeTypeBoundingBoxFont interface {
	FreeTypeBoundingBox() (float64, float64, float64, float64, uint16, bool)
}

type cidToGIDMapFont interface {
	CIDToGIDMap() (map[uint32]uint32, bool)
}

func (f *encodedFont) CharCodeToGlyph(code uint32) (uint32, error) {
	if f == nil || f.base == nil {
		return 0, fmt.Errorf("font is nil")
	}
	if f.glyphByCode != nil {
		if glyph, ok := f.glyphByCode[code]; ok {
			return glyph, nil
		}
	}
	return f.base.CharCodeToGlyph(code)
}

func (f *encodedFont) GlyphName(glyph uint32) string {
	if f == nil || f.base == nil {
		return ""
	}
	return f.base.GlyphName(glyph)
}

func (f *encodedFont) GetGlyphWidth(glyph uint32) (float64, error) {
	if f == nil || f.base == nil {
		return 0, fmt.Errorf("font is nil")
	}
	return f.base.GetGlyphWidth(glyph)
}

func (f *encodedFont) GetBoundingBox() (float64, float64, float64, float64) {
	return f.base.GetBoundingBox()
}

func (f *encodedFont) RenderGlyph(glyph uint32, size float64) (*entity.GlyphPath, error) {
	return f.base.RenderGlyph(glyph, size)
}

func (f *encodedFont) IsCIDFont() bool {
	return f.base.IsCIDFont()
}

func (f *encodedFont) IsSymbolic() bool {
	return f.base.IsSymbolic()
}

func (f *encodedFont) UnitsPerEm() uint16 {
	return f.base.UnitsPerEm()
}

func (f *encodedFont) Name() string {
	return f.base.Name()
}

func (f *encodedFont) GlyphIDByName(name string) (uint32, bool) {
	if f == nil || f.base == nil {
		return 0, false
	}
	namedFont, ok := f.base.(glyphIDByNameFont)
	if !ok {
		return 0, false
	}
	return namedFont.GlyphIDByName(name)
}

func encodingGlyphNameCandidates(name string) []string {
	if name == "" {
		return nil
	}

	candidates := []string{name}
	if alias := encodingGlyphNameAlias(name); alias != "" && alias != name {
		candidates = append(candidates, alias)
	}

	return candidates
}

func encodingGlyphNameAlias(name string) string {
	switch name {
	case "quotedblleft", "quotedblright":
		return `"`
	case "quotedblbase":
		return ","
	case "quoteleft", "quoteright":
		return "'"
	case "quotesinglbase":
		return ","
	case "endash", "emdash", "hyphen":
		return "-"
	case "minus":
		return "-"
	case "periodcentered":
		return "."
	case "plusminus":
		return "+"
	case "reflexsubset":
		return "<"
	case "fi", "fl":
		return "f"
	case "ff", "ffi":
		return "f"
	}

	return ""
}

func (f *widthMappedFont) CharCodeToGlyph(code uint32) (uint32, error) {
	if f == nil || f.base == nil {
		return 0, fmt.Errorf("font is nil")
	}
	return f.base.CharCodeToGlyph(code)
}

func (f *widthMappedFont) GlyphName(glyph uint32) string {
	if f == nil || f.base == nil {
		return ""
	}
	return f.base.GlyphName(glyph)
}

func (f *widthMappedFont) GetGlyphWidth(glyph uint32) (float64, error) {
	if f == nil || f.base == nil {
		return 0, fmt.Errorf("font is nil")
	}

	if f.widths != nil {
		if width, ok := f.widths[glyph]; ok {
			return width, nil
		}
	}

	if f.defaultWidth > 0 {
		if f.forceDefaultWidthForMissing {
			return f.defaultWidth, nil
		}
		width, err := f.base.GetGlyphWidth(glyph)
		if err == nil {
			return width, nil
		}
		return f.defaultWidth, nil
	}

	width, err := f.base.GetGlyphWidth(glyph)
	if err != nil && len(f.widths) > 0 {
		width = 500
	}
	return width, err
}

func (f *widthMappedFont) GetCharCodeWidth(code uint32) (float64, bool) {
	if f == nil {
		return 0, false
	}
	if f.widthsByCode == nil {
		return 0, false
	}
	width, ok := f.widthsByCode[code]
	return width, ok
}

func (f *widthMappedFont) GetBoundingBox() (float64, float64, float64, float64) {
	return f.base.GetBoundingBox()
}

func (f *widthMappedFont) RenderGlyph(glyph uint32, size float64) (*entity.GlyphPath, error) {
	return f.base.RenderGlyph(glyph, size)
}

func (f *widthMappedFont) GlyphIDByName(name string) (uint32, bool) {
	if f == nil || f.base == nil {
		return 0, false
	}
	namedFont, ok := f.base.(glyphIDByNameFont)
	if !ok {
		return 0, false
	}
	return namedFont.GlyphIDByName(name)
}

func (f *widthMappedFont) IsCIDFont() bool {
	return f.base.IsCIDFont()
}

func (f *widthMappedFont) IsSymbolic() bool {
	return f.base.IsSymbolic()
}

func (f *widthMappedFont) UnitsPerEm() uint16 {
	return f.base.UnitsPerEm()
}

func (f *widthMappedFont) Name() string {
	return f.base.Name()
}

func (f *glyphSourceOverrideFont) CharCodeToGlyph(code uint32) (uint32, error) {
	if f == nil || f.base == nil {
		return 0, fmt.Errorf("font is nil")
	}
	return f.base.CharCodeToGlyph(code)
}

func (f *glyphSourceOverrideFont) GlyphName(glyph uint32) string {
	if f == nil || f.base == nil {
		return ""
	}
	return f.base.GlyphName(glyph)
}

func (f *glyphSourceOverrideFont) GetGlyphWidth(glyph uint32) (float64, error) {
	if f == nil || f.base == nil {
		return 0, fmt.Errorf("font is nil")
	}
	return f.base.GetGlyphWidth(glyph)
}

func (f *glyphSourceOverrideFont) GetBoundingBox() (float64, float64, float64, float64) {
	return f.base.GetBoundingBox()
}

func (f *glyphSourceOverrideFont) RenderGlyph(glyph uint32, size float64) (*entity.GlyphPath, error) {
	if f == nil || f.base == nil {
		return nil, fmt.Errorf("font is nil")
	}
	if override, ok := f.overrides[glyph]; ok && override.font != nil {
		return override.font.RenderGlyph(override.glyph, size)
	}
	return f.base.RenderGlyph(glyph, size)
}

func (f *glyphSourceOverrideFont) RenderGlyphBitmap(glyph uint32, sizePt float64, dpi int) ([]byte, int, int, int, int, error) {
	if f == nil || f.base == nil {
		return nil, 0, 0, 0, 0, fmt.Errorf("font is nil")
	}
	if override, ok := f.overrides[glyph]; ok && override.font != nil {
		if renderer, ok := override.font.(entity.BitmapGlyphRenderer); ok {
			return renderer.RenderGlyphBitmap(override.glyph, sizePt, dpi)
		}
	}
	renderer, ok := f.base.(entity.BitmapGlyphRenderer)
	if !ok {
		return nil, 0, 0, 0, 0, fmt.Errorf("font does not render bitmap glyphs")
	}
	return renderer.RenderGlyphBitmap(glyph, sizePt, dpi)
}

func (f *glyphSourceOverrideFont) RenderGlyphBitmapPhased(glyph uint32, sizePt float64, dpi int, phaseX, phaseY float64) ([]byte, int, int, int, int, error) {
	if f == nil || f.base == nil {
		return nil, 0, 0, 0, 0, fmt.Errorf("font is nil")
	}
	if override, ok := f.overrides[glyph]; ok && override.font != nil {
		if renderer, ok := override.font.(entity.BitmapGlyphRendererPhased); ok {
			return renderer.RenderGlyphBitmapPhased(override.glyph, sizePt, dpi, phaseX, phaseY)
		}
	}
	renderer, ok := f.base.(entity.BitmapGlyphRendererPhased)
	if !ok {
		return nil, 0, 0, 0, 0, fmt.Errorf("font does not render phased bitmap glyphs")
	}
	return renderer.RenderGlyphBitmapPhased(glyph, sizePt, dpi, phaseX, phaseY)
}

func (f *glyphSourceOverrideFont) RenderGlyphBitmapTransformedPhased(glyph uint32, sizePt, scaleX, scaleY, phaseX, phaseY float64) ([]byte, int, int, int, int, error) {
	if f == nil || f.base == nil {
		return nil, 0, 0, 0, 0, fmt.Errorf("font is nil")
	}
	if override, ok := f.overrides[glyph]; ok && override.font != nil {
		if renderer, ok := override.font.(transformedGlyphBitmapRenderer); ok {
			return renderer.RenderGlyphBitmapTransformedPhased(override.glyph, sizePt, scaleX, scaleY, phaseX, phaseY)
		}
	}
	renderer, ok := f.base.(transformedGlyphBitmapRenderer)
	if !ok {
		return nil, 0, 0, 0, 0, fmt.Errorf("font does not render transformed bitmap glyphs")
	}
	return renderer.RenderGlyphBitmapTransformedPhased(glyph, sizePt, scaleX, scaleY, phaseX, phaseY)
}

func (f *glyphSourceOverrideFont) RenderGlyphBitmapMatrixPhased(glyph uint32, sizePt float64, matrix [4]float64, phaseX, phaseY float64) ([]byte, int, int, int, int, error) {
	if f == nil || f.base == nil {
		return nil, 0, 0, 0, 0, fmt.Errorf("font is nil")
	}
	if override, ok := f.overrides[glyph]; ok && override.font != nil {
		if renderer, ok := override.font.(matrixGlyphBitmapRenderer); ok {
			return renderer.RenderGlyphBitmapMatrixPhased(override.glyph, sizePt, matrix, phaseX, phaseY)
		}
	}
	renderer, ok := f.base.(matrixGlyphBitmapRenderer)
	if !ok {
		return nil, 0, 0, 0, 0, fmt.Errorf("font does not render matrix bitmap glyphs")
	}
	return renderer.RenderGlyphBitmapMatrixPhased(glyph, sizePt, matrix, phaseX, phaseY)
}

func (f *glyphSourceOverrideFont) IsCIDFont() bool {
	return f.base.IsCIDFont()
}

func (f *glyphSourceOverrideFont) IsSymbolic() bool {
	return f.base.IsSymbolic()
}

func (f *glyphSourceOverrideFont) UnitsPerEm() uint16 {
	return f.base.UnitsPerEm()
}

func (f *glyphSourceOverrideFont) Name() string {
	return f.base.Name()
}

func (f *type1CCodeToGIDFont) CharCodeToGlyph(code uint32) (uint32, error) {
	if f == nil || f.base == nil {
		return 0, fmt.Errorf("font is nil")
	}
	if _, ok := f.sourceByCode[code]; ok {
		return encodeType1CCodeGlyphToken(code), nil
	}
	return f.base.CharCodeToGlyph(code)
}

func (f *type1CCodeToGIDFont) GlyphName(glyph uint32) string {
	if f == nil || f.base == nil {
		return ""
	}
	if code, ok := decodeType1CCodeGlyphToken(glyph); ok {
		if name := f.nameByCode[code]; name != "" {
			return name
		}
		if target, ok := f.targetByCode[code]; ok {
			return f.base.GlyphName(target)
		}
		return ".notdef"
	}
	return f.base.GlyphName(glyph)
}

func (f *type1CCodeToGIDFont) GetGlyphWidth(glyph uint32) (float64, error) {
	if f == nil || f.base == nil {
		return 0, fmt.Errorf("font is nil")
	}
	if code, ok := decodeType1CCodeGlyphToken(glyph); ok {
		if target, ok := f.targetByCode[code]; ok {
			return f.base.GetGlyphWidth(target)
		}
		return 500, nil
	}
	return f.base.GetGlyphWidth(glyph)
}

func (f *type1CCodeToGIDFont) GetBoundingBox() (float64, float64, float64, float64) {
	return f.base.GetBoundingBox()
}

func (f *type1CCodeToGIDFont) RenderGlyph(glyph uint32, size float64) (*entity.GlyphPath, error) {
	if f == nil || f.base == nil {
		return nil, fmt.Errorf("font is nil")
	}
	if override, ok := f.type1COverrideForGlyph(glyph); ok && override.font != nil {
		return override.font.RenderGlyph(override.glyph, size)
	}
	return f.base.RenderGlyph(glyph, size)
}

func (f *type1CCodeToGIDFont) RenderGlyphBitmap(glyph uint32, sizePt float64, dpi int) ([]byte, int, int, int, int, error) {
	if f == nil || f.base == nil {
		return nil, 0, 0, 0, 0, fmt.Errorf("font is nil")
	}
	if override, ok := f.type1COverrideForGlyph(glyph); ok && override.font != nil {
		if renderer, ok := override.font.(entity.BitmapGlyphRenderer); ok {
			return renderer.RenderGlyphBitmap(override.glyph, sizePt, dpi)
		}
	}
	if renderer, ok := unwrapBitmapGlyphRenderer(f.base); ok {
		return renderer.RenderGlyphBitmap(glyph, sizePt, dpi)
	}
	return nil, 0, 0, 0, 0, fmt.Errorf("font does not render bitmap glyphs")
}

func (f *type1CCodeToGIDFont) RenderGlyphBitmapPhased(glyph uint32, sizePt float64, dpi int, phaseX, phaseY float64) ([]byte, int, int, int, int, error) {
	if f == nil || f.base == nil {
		return nil, 0, 0, 0, 0, fmt.Errorf("font is nil")
	}
	if override, ok := f.type1COverrideForGlyph(glyph); ok && override.font != nil {
		if renderer, ok := override.font.(entity.BitmapGlyphRendererPhased); ok {
			return renderer.RenderGlyphBitmapPhased(override.glyph, sizePt, dpi, phaseX, phaseY)
		}
	}
	if renderer, ok := unwrapBitmapGlyphRendererPhased(f.base); ok {
		return renderer.RenderGlyphBitmapPhased(glyph, sizePt, dpi, phaseX, phaseY)
	}
	return nil, 0, 0, 0, 0, fmt.Errorf("font does not render phased bitmap glyphs")
}

func (f *type1CCodeToGIDFont) RenderGlyphBitmapTransformedPhased(glyph uint32, sizePt, scaleX, scaleY, phaseX, phaseY float64) ([]byte, int, int, int, int, error) {
	if f == nil || f.base == nil {
		return nil, 0, 0, 0, 0, fmt.Errorf("font is nil")
	}
	if override, ok := f.type1COverrideForGlyph(glyph); ok && override.font != nil {
		if renderer, ok := override.font.(transformedGlyphBitmapRenderer); ok {
			return renderer.RenderGlyphBitmapTransformedPhased(override.glyph, sizePt, scaleX, scaleY, phaseX, phaseY)
		}
	}
	if renderer, ok := unwrapTransformedGlyphBitmapRenderer(f.base); ok {
		return renderer.RenderGlyphBitmapTransformedPhased(glyph, sizePt, scaleX, scaleY, phaseX, phaseY)
	}
	return nil, 0, 0, 0, 0, fmt.Errorf("font does not render transformed bitmap glyphs")
}

func (f *type1CCodeToGIDFont) RenderGlyphBitmapMatrixPhased(glyph uint32, sizePt float64, matrix [4]float64, phaseX, phaseY float64) ([]byte, int, int, int, int, error) {
	if f == nil || f.base == nil {
		return nil, 0, 0, 0, 0, fmt.Errorf("font is nil")
	}
	if override, ok := f.type1COverrideForGlyph(glyph); ok && override.font != nil {
		if renderer, ok := override.font.(matrixGlyphBitmapRenderer); ok {
			return renderer.RenderGlyphBitmapMatrixPhased(override.glyph, sizePt, matrix, phaseX, phaseY)
		}
	}
	if renderer, ok := unwrapMatrixGlyphBitmapRenderer(f.base); ok {
		return renderer.RenderGlyphBitmapMatrixPhased(glyph, sizePt, matrix, phaseX, phaseY)
	}
	return nil, 0, 0, 0, 0, fmt.Errorf("font does not render matrix bitmap glyphs")
}

func (f *type1CCodeToGIDFont) GlyphIDByName(name string) (uint32, bool) {
	if f == nil || f.base == nil {
		return 0, false
	}
	namedFont, ok := f.base.(glyphIDByNameFont)
	if !ok {
		return 0, false
	}
	return namedFont.GlyphIDByName(name)
}

func (f *type1CCodeToGIDFont) IsCIDFont() bool {
	return f.base.IsCIDFont()
}

func (f *type1CCodeToGIDFont) IsSymbolic() bool {
	return f.base.IsSymbolic()
}

func (f *type1CCodeToGIDFont) UnitsPerEm() uint16 {
	return f.base.UnitsPerEm()
}

func (f *type1CCodeToGIDFont) Name() string {
	return f.base.Name()
}

func (f *type1CCodeToGIDFont) PopplerGlyphCacheBBox() (float64, float64, float64, float64, uint16, bool) {
	if f == nil || !f.hasCacheBBox || f.cacheUnits == 0 {
		return 0, 0, 0, 0, 0, false
	}
	return f.cacheBBox[0], f.cacheBBox[1], f.cacheBBox[2], f.cacheBBox[3], f.cacheUnits, true
}

func (f *type1CCodeToGIDFont) type1COverrideForGlyph(glyph uint32) (glyphSourceOverride, bool) {
	code, ok := decodeType1CCodeGlyphToken(glyph)
	if !ok {
		return glyphSourceOverride{}, false
	}
	override, ok := f.sourceByCode[code]
	return override, ok
}

// BaseFont returns the underlying font for unwrapping.
func (f *cidToGIDMappedFont) BaseFont() entity.Font { return f.base }

func (f *cidToGIDMappedFont) CharCodeToGlyph(code uint32) (uint32, error) {
	if f == nil || f.base == nil {
		return 0, fmt.Errorf("font is nil")
	}
	if f.cidToGID != nil {
		if glyph, ok := f.cidToGID[code]; ok {
			return glyph, nil
		}
	}
	return 0, nil
}

func (f *cidToGIDMappedFont) GlyphName(glyph uint32) string {
	if f == nil || f.base == nil {
		return ""
	}
	return f.base.GlyphName(glyph)
}

func (f *cidToGIDMappedFont) GetGlyphWidth(glyph uint32) (float64, error) {
	if f == nil || f.base == nil {
		return 0, fmt.Errorf("font is nil")
	}
	return f.base.GetGlyphWidth(glyph)
}

func (f *cidToGIDMappedFont) GetBoundingBox() (float64, float64, float64, float64) {
	if f == nil || f.base == nil {
		return 0, 0, 0, 0
	}
	return f.base.GetBoundingBox()
}

func (f *cidToGIDMappedFont) RenderGlyph(glyph uint32, size float64) (*entity.GlyphPath, error) {
	if f == nil || f.base == nil {
		return nil, fmt.Errorf("font is nil")
	}
	return f.base.RenderGlyph(glyph, size)
}

func (f *cidToGIDMappedFont) IsCIDFont() bool {
	return true
}

func (f *cidToGIDMappedFont) IsSymbolic() bool {
	if f == nil || f.base == nil {
		return false
	}
	return f.base.IsSymbolic()
}

func (f *cidToGIDMappedFont) UnitsPerEm() uint16 {
	if f == nil || f.base == nil {
		return 0
	}
	return f.base.UnitsPerEm()
}

func (f *cidToGIDMappedFont) Name() string {
	if f == nil || f.base == nil {
		return ""
	}
	return f.base.Name()
}

func (f *cidDirectFont) CharCodeToGlyph(code uint32) (uint32, error) {
	if f == nil || f.base == nil {
		return 0, fmt.Errorf("font is nil")
	}
	return code, nil
}

func (f *cidDirectFont) GlyphName(glyph uint32) string {
	if f == nil || f.base == nil {
		return ""
	}
	return f.base.GlyphName(glyph)
}

func (f *cidDirectFont) GetGlyphWidth(glyph uint32) (float64, error) {
	if f == nil || f.base == nil {
		return 0, fmt.Errorf("font is nil")
	}
	return f.base.GetGlyphWidth(glyph)
}

func (f *cidDirectFont) GetBoundingBox() (float64, float64, float64, float64) {
	if f == nil || f.base == nil {
		return 0, 0, 0, 0
	}
	return f.base.GetBoundingBox()
}

func (f *cidDirectFont) RenderGlyph(glyph uint32, size float64) (*entity.GlyphPath, error) {
	if f == nil || f.base == nil {
		return nil, fmt.Errorf("font is nil")
	}
	return f.base.RenderGlyph(glyph, size)
}

func (f *cidDirectFont) IsCIDFont() bool {
	return true
}

func (f *cidDirectFont) IsSymbolic() bool {
	if f == nil || f.base == nil {
		return false
	}
	return f.base.IsSymbolic()
}

func (f *cidDirectFont) UnitsPerEm() uint16 {
	if f == nil || f.base == nil {
		return 0
	}
	return f.base.UnitsPerEm()
}

func (f *cidDirectFont) Name() string {
	if f == nil || f.base == nil {
		return ""
	}
	return f.base.Name()
}

func (f *fontBBoxOverrideFont) CharCodeToGlyph(code uint32) (uint32, error) {
	if f == nil || f.base == nil {
		return 0, fmt.Errorf("font is nil")
	}
	return f.base.CharCodeToGlyph(code)
}

func (f *fontBBoxOverrideFont) GlyphName(glyph uint32) string {
	if f == nil || f.base == nil {
		return ""
	}
	return f.base.GlyphName(glyph)
}

func (f *fontBBoxOverrideFont) GetGlyphWidth(glyph uint32) (float64, error) {
	if f == nil || f.base == nil {
		return 0, fmt.Errorf("font is nil")
	}
	return f.base.GetGlyphWidth(glyph)
}

func (f *fontBBoxOverrideFont) GetBoundingBox() (float64, float64, float64, float64) {
	if f == nil || f.base == nil {
		return 0, 0, 0, 0
	}
	return f.bbox[0], f.bbox[1], f.bbox[2], f.bbox[3]
}

func (f *fontBBoxOverrideFont) RenderGlyph(glyph uint32, size float64) (*entity.GlyphPath, error) {
	if f == nil || f.base == nil {
		return nil, fmt.Errorf("font is nil")
	}
	return f.base.RenderGlyph(glyph, size)
}

func (f *fontBBoxOverrideFont) IsCIDFont() bool {
	return f.base.IsCIDFont()
}

func (f *fontBBoxOverrideFont) IsSymbolic() bool {
	return f.base.IsSymbolic()
}

func (f *fontBBoxOverrideFont) UnitsPerEm() uint16 {
	return f.base.UnitsPerEm()
}

func (f *fontBBoxOverrideFont) Name() string {
	return f.base.Name()
}

// cidIdentityFont wraps a TrueType font for use as a CIDFontType2 descendant.
// IsCIDFont returns true (so text is processed as 2-byte CIDs), and
// CharCodeToGlyph returns the CID directly as the GID (Identity mapping).
// Per PDF spec, CIDFontType2 with Identity CIDToGIDMap maps CID directly to GID.
type cidIdentityFont struct {
	base                   entity.Font
	toUnicode              map[uint32]rune // optional CID->Unicode from ToUnicode CMap.
	preferToUnicodeCMap    bool
	useExternalUnicodeCMap bool // Poppler GfxCIDFont::getCodeToGIDMap (GfxFont.cc:2070-2177)
}

func (f *cidIdentityFont) CharCodeToGlyph(code uint32) (uint32, error) {
	if f != nil && f.base != nil && (f.preferToUnicodeCMap || f.useExternalUnicodeCMap) {
		if len(f.toUnicode) > 0 {
			if r, ok := f.toUnicode[code]; ok {
				if glyph, err := f.base.CharCodeToGlyph(uint32(r)); err == nil {
					return glyph, nil
				}
			}
			if f.useExternalUnicodeCMap {
				return 0, nil
			}
		} else if f.useExternalUnicodeCMap {
			// Non-embedded CIDFontType2 without ToUnicode: Poppler's
			// GfxCIDFont::getCodeToGIDMap uses the identity CharCodeToUnicode
			// mapping (CID == Unicode) and looks up the external TrueType
			// font's Unicode cmap.
			if glyph, err := f.base.CharCodeToGlyph(code); err == nil {
				return glyph, nil
			}
			return 0, nil
		}
	}
	// For Identity CIDToGIDMap, CID == GID directly.
	return code, nil
}

func (f *cidIdentityFont) GlyphName(glyph uint32) string { return f.base.GlyphName(glyph) }
func (f *cidIdentityFont) GetGlyphWidth(glyph uint32) (float64, error) {
	return f.base.GetGlyphWidth(glyph)
}
func (f *cidIdentityFont) GetBoundingBox() (float64, float64, float64, float64) {
	return f.base.GetBoundingBox()
}
func (f *cidIdentityFont) RenderGlyph(glyph uint32, size float64) (*entity.GlyphPath, error) {
	return f.base.RenderGlyph(glyph, size)
}
func (f *cidIdentityFont) IsCIDFont() bool       { return true }
func (f *cidIdentityFont) IsSymbolic() bool      { return f.base.IsSymbolic() }
func (f *cidIdentityFont) UnitsPerEm() uint16    { return f.base.UnitsPerEm() }
func (f *cidIdentityFont) Name() string          { return f.base.Name() }
func (f *cidIdentityFont) BaseFont() entity.Font { return f.base }

type cidCodeRange struct {
	lo       uint32
	hi       uint32
	cidStart uint32
}

type type0EncodingCMap struct {
	chars       map[uint32]uint32
	ranges      []cidCodeRange
	prefixMaxHi []uint32
}

func (m *type0EncodingCMap) mapCodeToCID(code uint32) (uint32, bool) {
	if m == nil {
		return 0, false
	}
	if m.chars != nil {
		if cid, ok := m.chars[code]; ok {
			return cid, true
		}
	}
	// Binary search for the rightmost range with lo <= code.
	lo, hi := 0, len(m.ranges)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if m.ranges[mid].lo <= code {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	for idx := lo - 1; idx >= 0; idx-- {
		if idx < len(m.prefixMaxHi) && m.prefixMaxHi[idx] < code {
			break
		}
		r := m.ranges[idx]
		if code <= r.hi {
			return r.cidStart + (code - r.lo), true
		}
	}
	return 0, false
}

// cidCMapEncodedFont wraps a Type0 descendant CID font with a custom /Encoding
// CMap stream so raw character codes are mapped to CIDs before CIDToGIDMap and
// /W metric lookups (ISO 32000-1 §9.7.6, Poppler GfxCIDFont).
type cidCMapEncodedFont struct {
	base entity.Font
	cmap *type0EncodingCMap
}

func (f *cidCMapEncodedFont) BaseFont() entity.Font { return f.base }

func (f *cidCMapEncodedFont) CharCodeToGlyph(code uint32) (uint32, error) {
	if f == nil || f.base == nil {
		return 0, fmt.Errorf("font is nil")
	}
	cid, ok := f.cmap.mapCodeToCID(code)
	if !ok {
		return f.base.CharCodeToGlyph(0)
	}
	return f.base.CharCodeToGlyph(cid)
}

func unwrapWidthMappedFont(font entity.Font) (*widthMappedFont, bool) {
	if font == nil {
		return nil, false
	}
	if wm, ok := font.(*widthMappedFont); ok {
		return wm, true
	}
	if unwrapper, ok := font.(interface{ BaseFont() entity.Font }); ok {
		return unwrapWidthMappedFont(unwrapper.BaseFont())
	}
	return nil, false
}

func (f *cidCMapEncodedFont) GetCharCodeWidth(code uint32) (float64, bool) {
	if f == nil || f.base == nil {
		return 0, false
	}
	cid, ok := f.cmap.mapCodeToCID(code)
	if !ok {
		cid = 0
	}
	if typed, ok := unwrapCharCodeWidthFont(f.base); ok {
		if w, found := typed.GetCharCodeWidth(cid); found {
			return w, true
		}
	}
	if wm, ok := unwrapWidthMappedFont(f.base); ok && wm.forceDefaultWidthForMissing && wm.defaultWidth > 0 {
		return wm.defaultWidth, true
	}
	if gid, err := f.base.CharCodeToGlyph(cid); err == nil {
		if w, err := f.base.GetGlyphWidth(gid); err == nil {
			return w, true
		}
	}
	return 0, false
}

func (f *cidCMapEncodedFont) GlyphName(glyph uint32) string {
	if f == nil || f.base == nil {
		return ""
	}
	return f.base.GlyphName(glyph)
}

func (f *cidCMapEncodedFont) GetGlyphWidth(glyph uint32) (float64, error) {
	if f == nil || f.base == nil {
		return 0, fmt.Errorf("font is nil")
	}
	return f.base.GetGlyphWidth(glyph)
}

func (f *cidCMapEncodedFont) GetBoundingBox() (float64, float64, float64, float64) {
	if f == nil || f.base == nil {
		return 0, 0, 0, 0
	}
	return f.base.GetBoundingBox()
}

func (f *cidCMapEncodedFont) RenderGlyph(glyph uint32, size float64) (*entity.GlyphPath, error) {
	if f == nil || f.base == nil {
		return nil, fmt.Errorf("font is nil")
	}
	return f.base.RenderGlyph(glyph, size)
}

func (f *cidCMapEncodedFont) IsCIDFont() bool { return true }
func (f *cidCMapEncodedFont) IsSymbolic() bool {
	if f == nil || f.base == nil {
		return false
	}
	return f.base.IsSymbolic()
}
func (f *cidCMapEncodedFont) UnitsPerEm() uint16 {
	if f == nil || f.base == nil {
		return 0
	}
	return f.base.UnitsPerEm()
}
func (f *cidCMapEncodedFont) Name() string {
	if f == nil || f.base == nil {
		return ""
	}
	return f.base.Name()
}
