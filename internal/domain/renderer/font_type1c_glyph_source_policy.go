package renderer

import (
	"github.com/dh-kam/pdf-go/internal/domain/entity"
)

func (e *Evaluator) applyEmbeddedType1CGlyphSourceFromDict(dict *entity.Dict, font entity.Font, fontData []byte) entity.Font {
	if dict == nil || font == nil || len(fontData) == 0 || !looksLikeCFFEmbeddedFont(fontData) {
		return font
	}

	cffFont, err := embeddedCFFFontFromBytes(fontData)
	if err != nil {
		return font
	}

	encodingMap := e.resolveSimpleFontEncoding(dict.Get(pdfNameEncoding))
	if len(encodingMap) == 0 {
		encodingMap = e.resolveEmbeddedType1EncodingWithData(dict, fontData)
	}
	if len(encodingMap) == 0 {
		return font
	}

	sourceByCode := make(map[uint32]glyphSourceOverride, len(encodingMap))
	targetByCode := make(map[uint32]uint32, len(encodingMap))
	nameByCode := make(map[uint32]string, len(encodingMap))
	for code, name := range encodingMap {
		targetGlyph, err := font.CharCodeToGlyph(uint32(code))
		if err != nil {
			continue
		}
		candidate := name
		sourceGlyph, ok := cffFont.GlyphIDByName(candidate)
		if !ok {
			candidate = encodingGlyphNameAlias(name)
			if candidate == "" || candidate == name {
				continue
			}
			sourceGlyph, ok = cffFont.GlyphIDByName(candidate)
		}
		if ok {
			code := uint32(code)
			sourceByCode[uint32(code)] = glyphSourceOverride{
				font:  cffFont,
				glyph: sourceGlyph,
			}
			targetByCode[code] = targetGlyph
			nameByCode[code] = candidate
		}
	}
	if len(sourceByCode) == 0 {
		return font
	}

	var cacheBBox [4]float64
	var cacheUnits uint16
	hasCacheBBox := false
	if bboxFont, ok := any(cffFont).(freeTypeBoundingBoxFont); ok {
		xMin, yMin, xMax, yMax, units, found := bboxFont.FreeTypeBoundingBox()
		if found && units > 0 && xMax > xMin && yMax > yMin {
			cacheBBox = [4]float64{xMin, yMin, xMax, yMax}
			cacheUnits = units
			hasCacheBBox = true
		}
	}

	return &type1CCodeToGIDFont{
		base:         font,
		sourceByCode: sourceByCode,
		targetByCode: targetByCode,
		nameByCode:   nameByCode,
		cacheBBox:    cacheBBox,
		cacheUnits:   cacheUnits,
		hasCacheBBox: hasCacheBBox,
	}
}
