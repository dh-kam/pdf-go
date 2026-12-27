package renderer

import (
	"fmt"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
	"github.com/dh-kam/pdf-go/internal/infrastructure/font/standard"
)

func (e *Evaluator) beginTextObject() {
	identity := [6]float64{1, 0, 0, 1, 0, 0}
	e.syncTextMatricesState(identity, identity)
	e.syncPopplerTextBase(identity, 0, 0)
	if notifier, ok := e.canvas.(interface{ BeginPDFTextObject() }); ok {
		notifier.BeginPDFTextObject()
	}
}

func (e *Evaluator) endTextObject() {
	// Keep current text state as-is for ET. Next BT resets matrices.
	// Re-sync text matrix from current state to avoid stale references.
	e.syncTextMatrixState(e.textMatrix)
	if notifier, ok := e.canvas.(interface{ EndPDFTextObject() }); ok {
		notifier.EndPDFTextObject()
	}
}

func (e *Evaluator) advanceTextMatrix(tx float64) {
	if tx == 0 {
		return
	}
	userCurrentX, userCurrentY := e.textMatrix[4], e.textMatrix[5]
	if e.textUserCurrentValid {
		userCurrentX = e.textUserCurrentX
		userCurrentY = e.textUserCurrentY
	}
	userCurrentX += e.textMatrix[0] * tx
	userCurrentY += e.textMatrix[1] * tx
	tm := [6]float64{1, 0, 0, 1, tx, 0}
	e.syncTextMatrixState(multiplyMatrix(e.textMatrix, tm))
	e.textUserCurrentX = userCurrentX
	e.textUserCurrentY = userCurrentY
	e.textUserCurrentValid = true
}

func (e *Evaluator) moveTextBy(tx, ty float64) {
	e.textLineX += tx
	e.textLineY += ty
	tm := [6]float64{1, 0, 0, 1, e.textLineX, e.textLineY}
	nextLineMatrix := multiplyMatrix(e.textBaseMatrix, tm)
	e.syncTextMatricesState(nextLineMatrix, nextLineMatrix)
	e.textUserCurrentX = e.textBaseMatrix[0]*e.textLineX + e.textBaseMatrix[2]*e.textLineY + e.textBaseMatrix[4]
	e.textUserCurrentY = e.textBaseMatrix[1]*e.textLineX + e.textBaseMatrix[3]*e.textLineY + e.textBaseMatrix[5]
	e.textUserCurrentValid = true
}

func splitTextCodeUnits(text string, font entity.Font) []textCodeUnit {
	if len(text) == 0 {
		return nil
	}

	if font != nil && font.IsCIDFont() {
		out := make([]textCodeUnit, 0, (len(text)+1)/2)
		for i := 0; i < len(text); {
			if i+1 < len(text) {
				out = append(out, textCodeUnit{
					code: uint32(text[i])<<8 | uint32(text[i+1]),
					raw:  text[i : i+2],
				})
				i += 2
				continue
			}
			out = append(out, textCodeUnit{
				code: uint32(text[i]),
				raw:  text[i : i+1],
			})
			i++
		}
		return out
	}

	out := make([]textCodeUnit, 0, len(text))
	for i := range text {
		out = append(out, textCodeUnit{
			code: uint32(text[i]),
			raw:  text[i : i+1],
		})
	}
	return out
}

func (e *Evaluator) splitTextCodeUnitsScratch(text string, font entity.Font) []textCodeUnit {
	if len(text) == 0 {
		return nil
	}
	if e == nil {
		return splitTextCodeUnits(text, font)
	}

	needed := len(text)
	if font != nil && font.IsCIDFont() {
		needed = (len(text) + 1) / 2
	}
	if cap(e.textCodeUnitScratch) < needed {
		e.textCodeUnitScratch = make([]textCodeUnit, 0, needed)
	} else {
		e.textCodeUnitScratch = e.textCodeUnitScratch[:0]
	}
	out := e.textCodeUnitScratch

	if font != nil && font.IsCIDFont() {
		for i := 0; i < len(text); {
			if i+1 < len(text) {
				out = append(out, textCodeUnit{
					code: uint32(text[i])<<8 | uint32(text[i+1]),
					raw:  text[i : i+2],
				})
				i += 2
				continue
			}
			out = append(out, textCodeUnit{
				code: uint32(text[i]),
				raw:  text[i : i+1],
			})
			i++
		}
		e.textCodeUnitScratch = out
		return out
	}

	for i := range text {
		out = append(out, textCodeUnit{
			code: uint32(text[i]),
			raw:  text[i : i+1],
		})
	}
	e.textCodeUnitScratch = out
	return out
}

func (e *Evaluator) glyphAdvance(charCode uint32, font entity.Font, fontSize float64) float64 {
	width := 500.0
	hasWidth := false
	if typed, ok := unwrapCharCodeWidthFont(font); ok {
		if codeWidth, found := typed.GetCharCodeWidth(charCode); found {
			width = codeWidth
			hasWidth = true
		}
	}
	if !hasWidth {
		// For CID fonts, look up width by CID directly (not by CIDToGID-mapped GID).
		// This matches Poppler's behavior where /W array is indexed by CID.
		if font.IsCIDFont() {
			if glyphWidth, widthErr := font.GetGlyphWidth(charCode); widthErr == nil {
				width = glyphWidth
				hasWidth = true
			}
		}
		if !hasWidth {
			glyph, err := font.CharCodeToGlyph(charCode)
			if err == nil {
				if glyphWidth, widthErr := font.GetGlyphWidth(glyph); widthErr == nil {
					width = glyphWidth
				}
			}
		}
	}

	unitsPerEm := float64(font.UnitsPerEm())
	if unitsPerEm <= 0 {
		unitsPerEm = 1000
	}

	advance := (width / unitsPerEm) * fontSize
	advance += e.graphics.currentState.GetCharSpacing()
	if charCode == ' ' {
		advance += e.graphics.currentState.GetWordSpacing()
	}

	hScale := e.graphics.currentState.GetHorizontalScaling() / 100.0
	if hScale == 0 {
		hScale = 1.0
	}

	return advance * hScale
}

// Text operators
func (e *Evaluator) showText(op Operator) error {
	if len(op.Operands) < 1 {
		return fmt.Errorf("tj operator requires 1 operand")
	}

	// Get text string
	if str, ok := op.Operands[0].(*entity.String); ok {
		return e.renderTextString(str.Value())
	}

	return fmt.Errorf("tj operand is not a string")
}

func (e *Evaluator) setTextMatrix(op Operator) error {
	if len(op.Operands) < 6 {
		return fmt.Errorf("tm operator requires 6 operands")
	}

	// Tm: Set text matrix directly
	// operands are [a b c d e f] representing the matrix
	var matrix [6]float64
	for i := 0; i < 6; i++ {
		num, err := getNumberOperand(op.Operands[i])
		if err != nil {
			// Be permissive for malformed content streams and continue rendering.
			return nil
		}
		matrix[i] = num
	}

	// In PDF, Tm replaces the current text matrix and text line matrix.
	e.syncTextMatricesState(matrix, matrix)
	e.syncPopplerTextBase(matrix, 0, 0)

	return nil
}

func (e *Evaluator) setFont(op Operator) error {
	if len(op.Operands) < 2 {
		return fmt.Errorf("tf operator requires 2 operands")
	}

	// Get font name and size
	fontName, ok := op.Operands[0].(entity.Name)
	if !ok {
		// Be permissive for malformed content streams and continue rendering.
		return nil
	}

	fontSize, err := getNumberOperand(op.Operands[1])
	if err != nil {
		// Be permissive for malformed content streams and continue rendering.
		return nil
	}

	// Load font from resources
	if !e.hasResourceFrames() {
		// Be permissive for malformed content streams and continue rendering.
		return nil
	}

	// Get font dictionary from resources
	fontObj := e.getResourceEntry(pdfNameFont, fontName)
	if fontObj == nil {
		// Font not found in resources, try to use a default font
		// For now, just set the font size and continue
		e.graphics.currentState.SetFontSize(fontSize)
		return nil
	}

	// Parse font dictionary
	fontDict, ok := fontObj.(*entity.Dict)
	if !ok {
		if ref, ok := fontObj.(entity.Ref); ok && e.xref != nil {
			resolved, err := e.xref.Fetch(ref)
			if err != nil {
				return fmt.Errorf("failed to resolve font %s: %w", fontName, err)
			}
			var resolvedDict *entity.Dict
			resolvedDict, ok = resolved.(*entity.Dict)
			if !ok {
				return fmt.Errorf("font %s is not a dictionary", fontName)
			}
			fontDict = resolvedDict
		} else {
			return fmt.Errorf("font %s is not a dictionary", fontName)
		}
	}

	return e.applyResolvedFontDict(fontDict, fontSize)
}

func (e *Evaluator) usesDefaultFontResolvers() bool {
	if e == nil {
		return false
	}
	_, okRes := e.fontResolver.(defaultFontCandidateResolver)
	_, okFb := e.fontFallback.(defaultFontFallbackResolver)
	return okRes && okFb
}

// applyResolvedFontDict binds a resolved font dictionary and size into the
// active graphics state (shared by the Tf operator and ExtGState /Font per
// Poppler Gfx::opSetExtGState, Gfx.cc:1149-1166).
func (e *Evaluator) applyResolvedFontDict(fontDict *entity.Dict, fontSize float64) error {
	if fontDict == nil {
		return fmt.Errorf("font dictionary is nil")
	}

	// Get font type
	baseFont := ""
	if obj := fontDict.Get(pdfNameBaseFont); obj != nil {
		if name, ok := obj.(entity.Name); ok {
			baseFont = name.Value()
		}
	}

	// Create or get font instance — use per-evaluator and document-scoped caches
	// to avoid re-resolving the same font dictionary across pages.
	var font entity.Font
	if cached, ok := e.fontCache[fontDict]; ok {
		font = cached
	} else {
		useDocCache := e.docCache != nil && e.usesDefaultFontResolvers()
		if useDocCache {
			if cached, ok := e.docCache.GetFont(fontDict); ok {
				font = cached
				e.ensureFontCache()[fontDict] = font
			}
		}
		if font == nil {
			var resolveErr error
			font, resolveErr = e.getFontFromDict(fontDict, baseFont)
			if resolveErr != nil {
				font, _ = e.getDefaultFont(baseFont)
			}
			if font != nil {
				e.ensureFontCache()[fontDict] = font
				if useDocCache {
					e.docCache.SetFont(fontDict, font)
				}
			}
		}
	}

	// Set font in graphics state
	e.graphics.currentState.SetFont(font)
	e.graphics.currentState.SetFontSize(fontSize)
	e.graphics.font = font
	e.graphics.fontDebugName = baseFont
	e.graphics.fontSize = fontSize

	return nil
}

// getFontFromDict creates a Font instance from a font dictionary
func (e *Evaluator) getFontFromDict(dict *entity.Dict, baseFont string) (entity.Font, error) {
	font, _, _, err := e.getFontFromDictDetailed(dict, baseFont, false)
	return font, err
}

func (e *Evaluator) getFontFromDictDetailed(dict *entity.Dict, baseFont string, deferMetrics bool) (entity.Font, []byte, error, error) {
	if dict == nil {
		return nil, nil, nil, fmt.Errorf("font dictionary is nil")
	}

	// Check font subtype
	subtypeObj := dict.Get(pdfNameSubtype)
	if subtypeObj == nil {
		return nil, nil, nil, fmt.Errorf("font dictionary missing Subtype")
	}

	subtypeStr := ""
	if name, ok := subtypeObj.(entity.Name); ok {
		subtypeStr = name.Value()
	}

	var embeddedFontData []byte
	var embeddedErr error
	if subtypeStr != "Type0" && subtypeStr != "Type3" {
		embeddedFontData, embeddedErr = e.getEmbeddedFontData(dict)
	}
	candidateFont := e.fontResolver.ResolveCandidate(e, dict, subtypeStr, baseFont, embeddedFontData, embeddedErr)

	if candidateFont == nil {
		font, err := e.fontFallback.ResolveMissingCandidate(e, dict, subtypeStr, baseFont)
		if err != nil {
			return nil, embeddedFontData, embeddedErr, err
		}
		candidateFont = font
	}
	if !shouldSkipRenderabilityProbe(subtypeStr, embeddedFontData) && !e.isRenderableFont(candidateFont) {
		if font, ok := e.fontFallback.ResolveNonRenderableCandidate(e, dict, subtypeStr, baseFont, candidateFont); ok {
			candidateFont = font
		}
	}

	candidateFont = e.applyFontEncodingFromDictWithEmbeddedData(dict, candidateFont, embeddedFontData)
	if !deferMetrics {
		candidateFont = e.applyFontMetricsFromDict(dict, candidateFont)
	}
	candidateFont = e.applyEmbeddedType1CGlyphSourceFromDict(dict, candidateFont, embeddedFontData)
	candidateFont = e.applyEmbeddedSimpleFontBBoxFromDict(dict, candidateFont, embeddedFontData)
	return candidateFont, embeddedFontData, embeddedErr, nil
}

// parseEncodingDifferences parses an Encoding /Differences array.
// Format: [code1 name1 name2 code2 name3 ...]
func parseEncodingDifferences(arr *entity.Array, encoding map[uint32]string) {
	currentCode := uint32(0)
	for i := 0; i < arr.Len(); i++ {
		item := arr.Get(i)
		if num, err := getNumberOperand(item); err == nil {
			currentCode = uint32(num)
		} else if name, ok := item.(entity.Name); ok {
			encoding[currentCode] = name.Value()
			currentCode++
		}
	}
}

type renderableCheckFont interface {
	IsRenderable() bool
}

func (e *Evaluator) isRenderableFont(font entity.Font) bool {
	if font == nil {
		return false
	}

	// Type3 fonts are rendered via content stream evaluation, not RenderGlyph.
	// Must unwrap wrappers (encodedFont, widthMappedFont, glyphSourceOverrideFont)
	// because the Type3Font may be buried under several layers.
	if unwrapType3Font(font) != nil {
		return true
	}

	// Standard 14 fonts are backed by embedded Go fonts and always renderable.
	if _, ok := font.(*standard.StandardFont); ok {
		return true
	}

	// Fonts that cache their own renderability probe (e.g. *truetype.Font) avoid
	// repeated outline parsing across resolutions while preserving exact failure
	// semantics for corrupt glyf or OpenType-CFF (OTTO) streams.
	if rc, ok := font.(renderableCheckFont); ok {
		return rc.IsRenderable()
	}

	// CID fonts (e.g., CIDFontType2 with Identity CIDToGIDMap) are subsetted TrueType fonts.
	// Their glyph IDs correspond to document-specific CIDs, not standard ASCII codes.
	// The standard test glyphs below ('A', 'a', '0', etc.) are not guaranteed to be in the
	// subset, so renderability tests would falsely fail. Trust embedded CID fonts as renderable.
	if font.IsCIDFont() {
		return true
	}

	testGlyphs := []uint32{'A', 'a', '0', ' '}
	for _, ch := range testGlyphs {
		glyph, err := font.CharCodeToGlyph(ch)
		if err != nil {
			continue
		}

		path, err := font.RenderGlyph(glyph, 12)
		if err != nil || path == nil {
			continue
		}

		if len(path.Commands) > 0 {
			return true
		}
	}

	// Also test low char codes (1-10) for TrueType subset fonts that use
	// sequential char codes starting from 1 (PDF spec 9.6.6.4).
	for ch := uint32(1); ch <= 10; ch++ {
		glyph, err := font.CharCodeToGlyph(ch)
		if err != nil {
			continue
		}
		path, err := font.RenderGlyph(glyph, 12)
		if err != nil || path == nil {
			continue
		}
		if len(path.Commands) > 0 {
			return true
		}
	}

	return false
}

func shouldSkipRenderabilityProbe(subtypeStr string, embeddedFontData []byte) bool {
	switch subtypeStr {
	case "CIDFontType0", "CIDFontType2":
		return true
	case "Type1":
		// Embedded Type1 subsets can contain only the glyphs used by the PDF.
		// Probing ASCII glyphs would incorrectly replace them with fallback fonts.
		return len(embeddedFontData) > 0
	default:
		return false
	}
}

// Text Style Operators

// setCharSpacing sets the character spacing - 'Tc' operator.
func (e *Evaluator) setCharSpacing(op Operator) error {
	if len(op.Operands) < 1 {
		return fmt.Errorf("tc operator requires 1 operand")
	}

	spacing, err := getNumberOperand(op.Operands[0])
	if err != nil {
		return fmt.Errorf("tc operator: invalid spacing value: %w", err)
	}

	e.graphics.currentState.SetCharSpacing(spacing)
	return nil
}

// setWordSpacing sets the word spacing - 'Tw' operator.
func (e *Evaluator) setWordSpacing(op Operator) error {
	if len(op.Operands) < 1 {
		return fmt.Errorf("tw operator requires 1 operand")
	}

	spacing, err := getNumberOperand(op.Operands[0])
	if err != nil {
		return fmt.Errorf("tw operator: invalid spacing value: %w", err)
	}

	e.graphics.currentState.SetWordSpacing(spacing)
	return nil
}

// setHorizScaling sets the horizontal scaling - 'Tz' operator.
func (e *Evaluator) setHorizScaling(op Operator) error {
	if len(op.Operands) < 1 {
		return fmt.Errorf("tz operator requires 1 operand")
	}

	scaling, err := getNumberOperand(op.Operands[0])
	if err != nil {
		return fmt.Errorf("tz operator: invalid scaling value: %w", err)
	}

	// Horizontal scaling is stored as a percentage (default 100)
	e.graphics.currentState.SetHorizontalScaling(scaling)

	return nil
}

// setTextLeading sets the text leading - 'TL' operator.
func (e *Evaluator) setTextLeading(op Operator) error {
	if len(op.Operands) < 1 {
		return fmt.Errorf("tl operator requires 1 operand")
	}

	leading, err := getNumberOperand(op.Operands[0])
	if err != nil {
		return fmt.Errorf("tl operator: invalid leading value: %w", err)
	}

	e.graphics.currentState.SetTextLeading(leading)
	return nil
}

// setTextRenderMode sets the text rendering mode - 'Tr' operator.
func (e *Evaluator) setTextRenderMode(op Operator) error {
	if len(op.Operands) < 1 {
		return fmt.Errorf("tr operator requires 1 operand")
	}

	if modeVal, ok := op.Operands[0].(*entity.Integer); ok {
		mode := int(modeVal.Value())
		e.graphics.currentState.SetTextRenderMode(mode)
	}

	return nil
}

// setTextRise sets the text rise - 'Ts' operator.
func (e *Evaluator) setTextRise(op Operator) error {
	if len(op.Operands) < 1 {
		return fmt.Errorf("ts operator requires 1 operand")
	}

	rise, err := getNumberOperand(op.Operands[0])
	if err != nil {
		return fmt.Errorf("ts operator: invalid rise value: %w", err)
	}

	e.graphics.currentState.SetTextRise(rise)
	return nil
}

// syncCanvasGlyphTransform sets the canvas glyph transform to the linear part of
// the current text rendering matrix (TRM = CTM × textMatrix). This scales and
// rotates glyph path coordinates from font user space to device (pixel) space.
func (e *Evaluator) syncCanvasGlyphTransform() {
	if e.canvas == nil {
		return
	}
	if setter, ok := e.canvas.(interface{ SetTextRenderMode(mode int) }); ok {
		setter.SetTextRenderMode(e.graphics.currentState.GetTextRenderMode())
	}
	type glyphTransformSetter interface {
		SetGlyphTransform(t [4]float64)
	}
	setter, ok := e.canvas.(glyphTransformSetter)
	if !ok {
		return
	}
	trm := e.textPlacement.CurrentRenderingMatrix(e)
	hScale := e.graphics.currentState.GetHorizontalScaling() / 100.0
	if hScale == 0 {
		hScale = 1.0
	}
	trm[0] *= hScale
	trm[1] *= hScale
	setter.SetGlyphTransform([4]float64{trm[0], trm[1], trm[2], trm[3]})
}
