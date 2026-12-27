package renderer

import "github.com/dh-kam/pdf-go/internal/domain/entity"

func (e *Evaluator) applyFontMetricsFromDict(dict *entity.Dict, font entity.Font) entity.Font {
	if font == nil || dict == nil {
		return font
	}

	if mapped := e.applySimpleFontWidthsFromDict(dict, font); mapped != nil {
		return mapped
	}
	if mapped := e.applyCIDFontWidthsFromDict(dict, font); mapped != nil {
		return mapped
	}
	return font
}

func (e *Evaluator) applySimpleFontWidthsFromDict(dict *entity.Dict, font entity.Font) entity.Font {
	widthsObj := dict.Get(pdfNameWidths)
	widthsArray, ok := widthsObj.(*entity.Array)
	if !ok || widthsArray.Len() == 0 {
		return nil
	}

	firstChar, hasFirst := objectInt(dict.Get(pdfNameFirstChar))
	lastChar, hasLast := objectInt(dict.Get(pdfNameLastChar))
	if !hasFirst || !hasLast {
		return nil
	}

	if firstChar > lastChar {
		return nil
	}

	// PDF Widths are in 1/1000 text-space units (per PDF spec section 9.6.3).
	// glyphAdvance divides by font.UnitsPerEm(), so we scale widths from 1/1000 em
	// to font units: width_fu = width_pdf * upem / 1000.
	// For upem=1000 (Type1) this is a no-op; for upem=2048 (TrueType) it doubles the value.
	upem := float64(1000)
	if u := font.UnitsPerEm(); u > 0 {
		upem = float64(u)
	}
	widthScale := upem / 1000.0

	hint := widthsArray.Len()
	if span := lastChar - firstChar + 1; span < hint {
		hint = span
	}
	codeWidths := make(map[uint32]float64, hint)
	widthsByCode := make(map[uint32]float64, hint)
	for i := 0; i < widthsArray.Len(); i++ {
		width, ok := objectFloat(widthsArray.Get(i))
		if !ok {
			continue
		}

		charCode := firstChar + i
		if charCode > lastChar {
			break
		}

		glyphID, err := font.CharCodeToGlyph(uint32(charCode))
		if err != nil {
			continue
		}
		scaledWidth := width * widthScale
		codeWidths[glyphID] = scaledWidth
		widthsByCode[uint32(charCode)] = scaledWidth
	}

	if len(codeWidths) == 0 {
		return font
	}

	defaultWidth := 500.0
	if dwObj, ok := dict.Get(pdfNameDW).(*entity.Integer); ok {
		defaultWidth = float64(dwObj.Value())
	} else if dwObj, ok := dict.Get(pdfNameDW).(*entity.Real); ok {
		defaultWidth = dwObj.Value()
	}

	return &widthMappedFont{
		base:         font,
		widths:       codeWidths,
		widthsByCode: widthsByCode,
		defaultWidth: defaultWidth,
	}
}

func (e *Evaluator) applyCIDFontWidthsFromDict(dict *entity.Dict, font entity.Font) entity.Font {
	widthsObj := dict.Get(pdfNameW)
	widthsArray, ok := widthsObj.(*entity.Array)

	// CIDFont /W widths are PDF text-space widths in 1/1000 em. The rest of
	// the renderer expects GetGlyphWidth to return font units, so keep the
	// same scaling contract as simple /Widths.
	upem := float64(1000)
	if u := font.UnitsPerEm(); u > 0 {
		upem = float64(u)
	}
	widthScale := upem / 1000.0
	defaultWidth := 1000.0 * widthScale
	hasDefaultWidth := false
	if dwObj, ok := dict.Get(pdfNameDW).(*entity.Integer); ok {
		defaultWidth = float64(dwObj.Value()) * widthScale
		hasDefaultWidth = true
	} else if dwObj, ok := dict.Get(pdfNameDW).(*entity.Real); ok {
		defaultWidth = dwObj.Value() * widthScale
		hasDefaultWidth = true
	}
	if !ok || widthsArray.Len() == 0 {
		if hasDefaultWidth {
			return &widthMappedFont{
				base:                        font,
				defaultWidth:                defaultWidth,
				forceDefaultWidthForMissing: true,
			}
		}
		return nil
	}

	codeWidths := make(map[uint32]float64, widthsArray.Len())
	widthsByCode := make(map[uint32]float64, widthsArray.Len())
	for i := 0; i < widthsArray.Len(); {
		firstCID, ok := objectInt(widthsArray.Get(i))
		if !ok {
			i++
			continue
		}
		i++
		if i >= widthsArray.Len() {
			break
		}

		if perCID, ok := widthsArray.Get(i).(*entity.Array); ok {
			i++
			for offset := 0; offset < perCID.Len(); offset++ {
				width, ok := objectFloat(perCID.Get(offset))
				if !ok {
					continue
				}
				cid := firstCID + offset
				scaledWidth := width * widthScale
				if cid >= 0 {
					widthsByCode[uint32(cid)] = scaledWidth
				}
				e.addCIDWidth(codeWidths, font, cid, scaledWidth)
			}
			continue
		}

		lastCID, ok := objectInt(widthsArray.Get(i))
		if !ok {
			i++
			continue
		}
		i++
		if i >= widthsArray.Len() {
			break
		}
		width, ok := objectFloat(widthsArray.Get(i))
		i++
		if !ok || lastCID < firstCID {
			continue
		}
		scaledWidth := width * widthScale
		for cid := firstCID; cid <= lastCID; cid++ {
			if cid >= 0 {
				widthsByCode[uint32(cid)] = scaledWidth
			}
			e.addCIDWidth(codeWidths, font, cid, scaledWidth)
		}
	}

	if len(codeWidths) == 0 && len(widthsByCode) == 0 {
		if !hasDefaultWidth {
			return nil
		}
	}
	return &widthMappedFont{
		base:                        font,
		widths:                      codeWidths,
		widthsByCode:                widthsByCode,
		defaultWidth:                defaultWidth,
		forceDefaultWidthForMissing: true,
	}
}

func (e *Evaluator) addCIDWidth(widths map[uint32]float64, font entity.Font, cid int, width float64) {
	if cid < 0 {
		return
	}
	glyphID, err := font.CharCodeToGlyph(uint32(cid))
	if err != nil {
		return
	}
	widths[glyphID] = width
}
