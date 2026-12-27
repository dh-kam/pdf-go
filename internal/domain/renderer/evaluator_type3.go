package renderer

import (
	"fmt"
	"math"
	"strings"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
)

// renderType3Glyph evaluates a Type3 font glyph's content stream to render it.
func (e *Evaluator) renderType3Glyph(font *entity.Type3Font, charCode uint32, x, y float64, fontSize float64) error {
	charProcStream := font.CharProcForCode(charCode)
	if charProcStream == nil {
		return fmt.Errorf("type3 font: no charproc for code %d", charCode)
	}
	if e.type3Depth >= maxType3RecursionDepth {
		return fmt.Errorf("type3 font: max recursion depth (%d) exceeded", maxType3RecursionDepth)
	}
	if e.activeType3Procs == nil {
		e.activeType3Procs = make(map[*entity.Stream]struct{})
	}
	if _, active := e.activeType3Procs[charProcStream]; active {
		return fmt.Errorf("type3 font: cyclic charproc reference for code %d", charCode)
	}
	e.activeType3Procs[charProcStream] = struct{}{}
	e.type3Depth++
	defer func() {
		delete(e.activeType3Procs, charProcStream)
		e.type3Depth--
	}()

	// Use cached parsed operators if available, otherwise parse and cache.
	ops, ok := e.charProcCache[charProcStream]
	if !ok {
		data, err := e.decodeEntityStream(charProcStream)
		if err != nil {
			return fmt.Errorf("type3 font: decode charproc: %w", err)
		}

		ops, err = e.parseOperatorsOnly(data)
		if err != nil {
			return fmt.Errorf("type3 font: parse charproc: %w", err)
		}
		e.ensureCharProcCache()[charProcStream] = ops
	}

	glyphCTM := e.type3GlyphCTM(font, x, y, fontSize)
	usesD1Cache := type3CharProcUsesD1Cache(font, ops, glyphCTM)
	if usesD1Cache {
		if quantizer, ok := e.canvas.(interface {
			QuantizeType3GlyphOrigin(x, y float64) (float64, float64)
		}); ok {
			x, y = quantizer.QuantizeType3GlyphOrigin(x, y)
			glyphCTM = e.type3GlyphCTM(font, x, y, fontSize)
		}
	}

	if usesD1Cache {
		if marker, ok := e.canvas.(interface {
			BeginType3GlyphCache()
			EndType3GlyphCache()
		}); ok {
			marker.BeginType3GlyphCache()
			defer marker.EndType3GlyphCache()
		}
	}
	if marker, ok := e.canvas.(interface {
		BeginType3Glyph()
		EndType3Glyph()
	}); ok {
		marker.BeginType3Glyph()
		defer marker.EndType3Glyph()
	}

	// Save current graphics state
	if err := e.saveState(); err != nil {
		return err
	}
	e.preserveNonEmptyCallerPathOnSavedState()
	defer func() { _ = e.restoreState() }()

	e.graphics.transform = glyphCTM

	if glyphResources := font.Resources(); glyphResources != nil {
		defer e.pushResources(glyphResources)()
	}
	if charProcStream.Dict() != nil {
		if charProcResources := e.resourceDictFromObject(charProcStream.Dict().Get(pdfNameResources)); charProcResources != nil {
			defer e.pushResources(charProcResources)()
		}
	}

	// Poppler-matching temp-bitmap render (SplashOutputDev::type3D1 →
	// drawType3Glyph) for cacheable (d1, cache-fitting) glyphs. Replaying the
	// CharProc in y-down cell space at glyph-relative magnitude eliminates the
	// page-height flip float cancellation at 45° cap edges (doc_027 DejaVuSans
	// Type3: 97px → 0). The temp splash is created when the d1 OPERATOR
	// executes (Poppler creates it in type3D1) — ops BEFORE d1 (e.g. samsung's
	// color set) must apply to the page state, not the glyph cell. Default on;
	// set PDF_TYPE3_TEMPBITMAP=0 to fall back to the direct quantized-pen
	// render.
	if usesD1Cache && e.envType3TempBitmap {
		if tb, ok := e.canvas.(type3TempBitmapCanvas); ok {
			llx, lly, urx, ury := font.GetBoundingBox()
			pending := &type3PendingTemp{
				canvas:   tb,
				glyphCTM: glyphCTM,
				fontBBox: [4]float64{llx, lly, urx, ury},
			}
			e.type3PendingTemp = pending
			defer func() {
				e.type3PendingTemp = nil
				if pending.active {
					tb.FinishType3TempBitmap()
					e.invalidateCanvasSync()
				}
			}()
		}
	}

	e.executeCachedOperators(ops)
	return nil
}

type type3TempBitmapCanvas interface {
	PrepareType3TempBitmap(glyphCTM [6]float64, fontBBox [4]float64) (tempCTM [6]float64, w, h, blitX, blitY int, ok bool)
	FinishType3TempBitmap()
}

type type3PendingTemp struct {
	canvas   type3TempBitmapCanvas
	glyphCTM [6]float64
	fontBBox [4]float64
	active   bool
}

func type3CharProcUsesD1Cache(font *entity.Type3Font, ops []Operator, glyphCTM [6]float64) bool {
	d1BBox, ok := type3CharProcFirstD1BBox(ops)
	if !ok {
		return false
	}
	return type3D1BBoxFitsPopplerCache(font, glyphCTM, d1BBox)
}

func type3CharProcFirstD1BBox(ops []Operator) ([4]float64, bool) {
	for _, op := range ops {
		switch op.Opcode {
		case "d1":
			if len(op.Operands) < 6 {
				return [4]float64{}, false
			}
			llx, err := getNumberOperand(op.Operands[2])
			if err != nil {
				return [4]float64{}, false
			}
			lly, err := getNumberOperand(op.Operands[3])
			if err != nil {
				return [4]float64{}, false
			}
			urx, err := getNumberOperand(op.Operands[4])
			if err != nil {
				return [4]float64{}, false
			}
			ury, err := getNumberOperand(op.Operands[5])
			if err != nil {
				return [4]float64{}, false
			}
			return [4]float64{llx, lly, urx, ury}, true
		case "d0", "q", "Q":
			return [4]float64{}, false
		}
	}
	return [4]float64{}, false
}

func type3D1BBoxFitsPopplerCache(font *entity.Type3Font, glyphCTM [6]float64, d1BBox [4]float64) bool {
	if font == nil {
		return false
	}

	xt, yt := transformPointWithMatrix(glyphCTM, 0, 0)
	llx, lly, urx, ury := font.GetBoundingBox()
	fontBBox := [4]float64{llx, lly, urx, ury}
	validBBox := !(fontBBox[0] == 0 && fontBBox[1] == 0 && fontBBox[2] == 0 && fontBBox[3] == 0)

	var xMin, yMin, xMax, yMax float64
	if validBBox {
		xMin, yMin, xMax, yMax = transformedBBoxBounds(glyphCTM, fontBBox)
	} else {
		// Poppler guesses a cache box for an unspecified Type3 FontBBox.
		xMin = xt - 5
		xMax = xMin + 30
		yMax = yt + 15
		yMin = yMax - 45
	}

	glyphX := math.Floor(xMin-xt) - 2
	glyphY := math.Floor(yMin-yt) - 2
	glyphW := math.Ceil(xMax) - math.Floor(xMin) + 4
	glyphH := math.Ceil(yMax) - math.Floor(yMin) + 4
	if glyphW <= 0 || glyphH <= 0 || glyphW*glyphH > 100000 {
		glyphW = 100
		glyphH = 100
	}

	d1XMin, d1YMin, d1XMax, d1YMax := transformedBBoxBounds(glyphCTM, d1BBox)
	return d1XMin-xt >= glyphX &&
		d1YMin-yt >= glyphY &&
		d1XMax-xt <= glyphX+glyphW &&
		d1YMax-yt <= glyphY+glyphH
}

func transformedBBoxBounds(m [6]float64, bbox [4]float64) (float64, float64, float64, float64) {
	points := [4][2]float64{
		{bbox[0], bbox[1]},
		{bbox[0], bbox[3]},
		{bbox[2], bbox[1]},
		{bbox[2], bbox[3]},
	}
	xMin, yMin := transformPointWithMatrix(m, points[0][0], points[0][1])
	xMax, yMax := xMin, yMin
	for _, pt := range points[1:] {
		x, y := transformPointWithMatrix(m, pt[0], pt[1])
		if x < xMin {
			xMin = x
		} else if x > xMax {
			xMax = x
		}
		if y < yMin {
			yMin = y
		} else if y > yMax {
			yMax = y
		}
	}
	return xMin, yMin, xMax, yMax
}

func (e *Evaluator) type3GlyphCTM(font *entity.Type3Font, x, y float64, fontSize float64) [6]float64 {
	oldCTM := e.graphics.transform
	textMatrix := e.textMatrix
	if textRise := e.graphics.currentState.GetTextRise(); textRise != 0 {
		textMatrix = multiplyMatrix(textMatrix, [6]float64{1, 0, 0, 1, 0, textRise})
	}

	// Match Poppler Gfx::doShowText(): combine text matrix and CTM linear terms,
	// then apply the Type3 FontMatrix and font size. Translation is the already
	// transformed glyph origin, not FontMatrix e/f.
	tmp0 := textMatrix[0]*oldCTM[0] + textMatrix[1]*oldCTM[2]
	tmp1 := textMatrix[0]*oldCTM[1] + textMatrix[1]*oldCTM[3]
	tmp2 := textMatrix[2]*oldCTM[0] + textMatrix[3]*oldCTM[2]
	tmp3 := textMatrix[2]*oldCTM[1] + textMatrix[3]*oldCTM[3]

	fm := font.FontMatrix()
	ctm := [6]float64{
		(fm[0]*tmp0 + fm[1]*tmp2) * fontSize,
		(fm[0]*tmp1 + fm[1]*tmp3) * fontSize,
		(fm[2]*tmp0 + fm[3]*tmp2) * fontSize,
		(fm[2]*tmp1 + fm[3]*tmp3) * fontSize,
		x,
		y,
	}

	hScale := e.graphics.currentState.GetHorizontalScaling() / 100.0
	if hScale == 0 {
		hScale = 1.0
	}
	ctm[0] *= hScale
	ctm[1] *= hScale
	return ctm
}

// executeD0 handles the d0 operator for Type3 fonts.
// d0: wx wy d0 — sets glyph width and ensures the glyph description
// contains only width information (no bounding box cache).
func (e *Evaluator) executeD0(op Operator) error {
	// d0 is a no-op during rendering; the width is already set by the font.
	// It only matters during glyph metrics calculation.
	return nil
}

// executeD1 handles the d1 operator for Type3 fonts.
// d1: wx wy llx lly urx ury d1 — sets glyph width and cache bounding box.
// After d1, the glyph description is assumed to describe only the bbox region.
func (e *Evaluator) executeD1(op Operator) error {
	// Width and bbox are already known from glyph metrics. Rendering-wise this
	// mirrors SplashOutputDev::type3D1: for a cacheable glyph the temp cell
	// splash is created HERE — ops before d1 applied to the page state.
	if pending := e.type3PendingTemp; pending != nil && !pending.active {
		tempCTM, _, _, _, _, tempOK := pending.canvas.PrepareType3TempBitmap(pending.glyphCTM, pending.fontBBox)
		if tempOK {
			pending.active = true
			e.graphics.transform = tempCTM
			// Poppler's temp splash starts from a DEFAULT SplashState
			// (fill/stroke alpha 1 — type3D1's "this should copy other
			// state" is deliberately not done); the page alpha applies ONCE
			// at the drawType3Glyph blit.
			e.graphics.fillAlpha = 1
			e.graphics.strokeAlpha = 1
			e.invalidateCanvasSync()
		}
	}
	return nil
}

// resolveType3FontCandidate creates a Type3Font from a Type3 font dictionary.
func (e *Evaluator) resolveType3FontCandidate(dict *entity.Dict, baseFont string) entity.Font {
	if dict == nil {
		return nil
	}

	// Parse FontMatrix [a b c d e f]
	var fontMatrix [6]float64
	if fmObj := dict.Get(pdfNameFontMatrix); fmObj != nil {
		if fmArr, ok := fmObj.(*entity.Array); ok && fmArr.Len() == 6 {
			for i := 0; i < 6; i++ {
				if num, err := getNumberOperand(fmArr.Get(i)); err == nil {
					fontMatrix[i] = num
				}
			}
		}
	} else {
		// Default font matrix for Type3
		fontMatrix = [6]float64{0.001, 0, 0, 0.001, 0, 0}
	}

	// Parse FontBBox
	var bbox [4]float64
	if bbObj := dict.Get(pdfNameFontBBox); bbObj != nil {
		if bbArr, ok := bbObj.(*entity.Array); ok && bbArr.Len() == 4 {
			for i := 0; i < 4; i++ {
				if num, err := getNumberOperand(bbArr.Get(i)); err == nil {
					bbox[i] = num
				}
			}
		}
	}

	// Parse CharProcs dictionary
	charProcs := make(map[string]*entity.Stream)
	if cpObj := dict.Get(pdfNameCharProcs); cpObj != nil {
		if cpDict, ok := cpObj.(*entity.Dict); ok {
			for _, key := range cpDict.Keys() {
				val := cpDict.Get(key)
				if stream, ok := val.(*entity.Stream); ok {
					charProcs[strings.TrimPrefix(key.Value(), "/")] = stream
				} else if ref, ok := val.(entity.Ref); ok && e.xref != nil {
					if resolved, err := e.xref.Fetch(ref); err == nil {
						if stream, ok := resolved.(*entity.Stream); ok {
							charProcs[strings.TrimPrefix(key.Value(), "/")] = stream
						}
					}
				}
			}
		}
	}

	// Parse Encoding /Differences
	encoding := make(map[uint32]string)
	if encObj := dict.Get(pdfNameEncoding); encObj != nil {
		if encDict, ok := encObj.(*entity.Dict); ok {
			if diffObj := encDict.Get(pdfNameDifferences); diffObj != nil {
				if diffArr, ok := diffObj.(*entity.Array); ok {
					parseEncodingDifferences(diffArr, encoding)
				}
			}
		}
	}

	// Parse Widths array
	var firstChar, lastChar uint32
	if fcObj := dict.Get(pdfNameFirstChar); fcObj != nil {
		if num, err := getNumberOperand(fcObj); err == nil {
			firstChar = uint32(num)
		}
	}
	if lcObj := dict.Get(pdfNameLastChar); lcObj != nil {
		if num, err := getNumberOperand(lcObj); err == nil {
			lastChar = uint32(num)
		}
	}

	widths := make(map[uint32]float64)
	if wObj := dict.Get(pdfNameWidths); wObj != nil {
		if wArr, ok := wObj.(*entity.Array); ok {
			for i := 0; i < wArr.Len() && firstChar+uint32(i) <= lastChar; i++ {
				if num, err := getNumberOperand(wArr.Get(i)); err == nil {
					widths[firstChar+uint32(i)] = num
				}
			}
		}
	}

	name := baseFont
	if name == "" {
		name = "Type3"
	}

	font := entity.NewType3Font(name, fontMatrix, charProcs, encoding, widths, firstChar, lastChar, bbox)
	if resources := e.resourceDictFromObject(dict.Get(pdfNameResources)); resources != nil {
		font.SetResources(resources)
	}
	return font
}

func (e *Evaluator) resourceDictFromObject(obj entity.Object) *entity.Dict {
	resolved := e.resolveResourceEntryObject(obj, 0)
	if streamObj, ok := resolved.(*entity.Stream); ok {
		resolved = streamObj.Dict()
	}
	resources, _ := resolved.(*entity.Dict)
	return resources
}

func mergeType3ResourceDicts(base, override *entity.Dict) *entity.Dict {
	if base == nil {
		return override
	}
	if override == nil {
		return base
	}

	merged := entity.NewDict()
	for _, key := range base.Keys() {
		merged.Set(key, base.GetRaw(key))
	}
	for _, key := range override.Keys() {
		merged.Set(key, mergeType3ResourceEntry(merged.GetRaw(key), override.GetRaw(key)))
	}
	return merged
}

func mergeType3ResourceEntry(base, override entity.Object) entity.Object {
	baseDict, baseOK := base.(*entity.Dict)
	overrideDict, overrideOK := override.(*entity.Dict)
	if !baseOK || !overrideOK {
		return override
	}

	merged := entity.NewDict()
	for _, key := range baseDict.Keys() {
		merged.Set(key, baseDict.GetRaw(key))
	}
	for _, key := range overrideDict.Keys() {
		merged.Set(key, overrideDict.GetRaw(key))
	}
	return merged
}
