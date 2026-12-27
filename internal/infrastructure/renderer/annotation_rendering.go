package renderer

import (
	"context"
	"encoding/hex"
	"fmt"
	"image/color"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"

	domaincanvas "github.com/dh-kam/pdf-go/internal/domain/canvas"
	"github.com/dh-kam/pdf-go/internal/domain/entity"
	domainrenderer "github.com/dh-kam/pdf-go/internal/domain/renderer"
)

const (
	annotationFlagHidden = 1 << 1
	annotationFlagNoView = 1 << 5

	annotationTextFieldMultiline = 1 << 12
	annotationChoiceFieldCombo   = 1 << 17
)

type annotationQuad struct {
	x1 float64
	y1 float64
	x2 float64
	y2 float64
	x3 float64
	y3 float64
	x4 float64
	y4 float64
}

type annotationPoint struct {
	x float64
	y float64
}

func (r *ConcurrentRenderer) renderPageAnnotations(ctx context.Context, page *entity.Page, c domaincanvas.Canvas, initial [6]float64, pageYOriginPx float64) error {
	annotations, err := page.Annotations()
	if err != nil {
		return fmt.Errorf("get page annotations: %w", err)
	}
	for _, annot := range annotations {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		if annot == nil {
			continue
		}
		dict := annot.Dict()
		if dict == nil || !annotationIsVisible(annot) {
			continue
		}
		annotType := annot.Type().Value()
		if annotType == "Widget" {
			if err := renderWidgetAnnotation(page, c, initial, annot); err != nil {
				return err
			}
			continue
		}
		if appearance, rect, ok := annotationExistingAppearance(page, dict); ok {
			// Poppler draws usable /AP/N appearances for all visible annotation
			// subtypes via Gfx::drawAnnot; generated fallbacks are only for missing
			// or unusable appearances.
			if err := renderAnnotationAppearanceStream(page, c, initial, rect, appearance); err != nil {
				return err
			}
			if annotType == "Link" {
				if err := renderLinkAnnotation(page, c, initial, annot); err != nil {
					return err
				}
			}
			continue
		}
		switch annotType {
		case "Link":
			if err := renderLinkAnnotation(page, c, initial, annot); err != nil {
				return err
			}
			continue
		case "Text":
			if err := renderTextAnnotation(page, c, initial, annot); err != nil {
				return err
			}
		case "FileAttachment":
			if err := renderFileAttachmentAnnotation(page, c, initial, annot); err != nil {
				return err
			}
		case "Highlight", "Underline", "StrikeOut", "Squiggly":
			if err := renderTextMarkupAnnotation(page, c, initial, annotType, annot); err != nil {
				return err
			}
		case "Polygon", "PolyLine":
			if err := renderPolygonAnnotation(page, c, initial, annotType == "PolyLine", annot); err != nil {
				return err
			}
		case "Ink":
			if err := renderInkAnnotation(page, c, initial, annot); err != nil {
				return err
			}
		}
	}
	return nil
}

func annotationIsVisible(annot *entity.Annotation) bool {
	if annot == nil || annot.Dict() == nil {
		return false
	}
	flags := annotationInteger(annot.Dict().Get(entity.Name("F")))
	return flags&annotationFlagHidden == 0 && flags&annotationFlagNoView == 0
}

// renderTextAnnotation mirrors Poppler AnnotText::draw (Annot.cc:2718-2795).
func renderTextAnnotation(page *entity.Page, c domaincanvas.Canvas, initial [6]float64, annot *entity.Annotation) error {
	dict := annot.Dict()
	icon := annotationName(dict.Get(entity.Name("Name")))
	iconStream := annotationTextIconAppearance(icon)
	if iconStream == "" {
		return nil
	}
	rect, ok := annotationRect(dict)
	if !ok {
		return nil
	}
	var b strings.Builder
	b.WriteString("q\n")
	if cVals, hasColor := annotationNumberArray(dict.Get(entity.Name("C"))); hasColor {
		annotationAppendDrawColor(&b, cVals, true)
	} else {
		b.WriteString("1 1 1 rg\n")
	}
	b.WriteString(iconStream)
	b.WriteString("Q\n")

	fixedRect := [4]float64{rect[0], rect[3] - 24, rect[0] + 24, rect[3]}
	bbox := [4]float64{0, 0, 24, 24}
	appearance := annotationBuildWrappedForm(b.String(), bbox, annotationOpacity(dict), "")
	return renderAnnotationAppearanceStream(page, c, initial, fixedRect, appearance)
}

func annotationTextNoteAppearanceStream(fill color.RGBA) *entity.Stream {
	var b strings.Builder
	b.WriteString("q\n")
	annotationAppendFillColor(&b, fill)
	b.WriteString(annotationTextNoteAppearance)
	b.WriteString("Q\n")
	return annotationCreateForm(b.String(), [4]float64{0, 0, 24, 24}, false, nil)
}

// renderFileAttachmentAnnotation mirrors Poppler AnnotFileAttachment::draw (Annot.cc:6930-6976).
func renderFileAttachmentAnnotation(page *entity.Page, c domaincanvas.Canvas, initial [6]float64, annot *entity.Annotation) error {
	dict := annot.Dict()
	icon := annotationName(dict.Get(entity.Name("Name")))
	iconStream := annotationFileAttachmentIconAppearance(icon)
	if iconStream == "" {
		return nil
	}
	rect, ok := annotationRect(dict)
	if !ok {
		return nil
	}
	var b strings.Builder
	b.WriteString("q\n")
	if cVals, hasColor := annotationNumberArray(dict.Get(entity.Name("C"))); hasColor {
		annotationAppendDrawColor(&b, cVals, true)
	} else {
		b.WriteString("1 1 1 rg\n")
	}
	b.WriteString(iconStream)
	b.WriteString("Q\n")

	bbox := [4]float64{0, 0, 24, 24}
	appearance := annotationBuildWrappedForm(b.String(), bbox, annotationOpacity(dict), "")
	return renderAnnotationAppearanceStream(page, c, initial, rect, appearance)
}

// renderTextMarkupAnnotation mirrors Poppler AnnotTextMarkup::draw (Annot.cc:4032-4190).
func renderTextMarkupAnnotation(page *entity.Page, c domaincanvas.Canvas, initial [6]float64, subtype string, annot *entity.Annotation) error {
	dict := annot.Dict()
	rect, ok := annotationRect(dict)
	if !ok {
		return nil
	}
	quads := annotationQuadPoints(dict.Get(entity.Name("QuadPoints")))
	if len(quads) == 0 {
		return nil
	}

	appearBBox := newAnnotationAppearanceBBox(rect)
	for _, quad := range quads {
		appearBBox.extendTo(quad.x1-rect[0], quad.y1-rect[1])
		appearBBox.extendTo(quad.x2-rect[0], quad.y2-rect[1])
		appearBBox.extendTo(quad.x3-rect[0], quad.y3-rect[1])
		appearBBox.extendTo(quad.x4-rect[0], quad.y4-rect[1])
	}

	cVals, hasColor := annotationNumberArray(dict.Get(entity.Name("C")))
	blendMode := "Multiply"
	var b strings.Builder
	b.WriteString("q\n")

	switch subtype {
	case "Underline":
		if hasColor {
			annotationAppendDrawColor(&b, cVals, false)
		}
		b.WriteString("[] 0 d 1 w\n")
		appearBBox.setBorderWidth(1.0)
		for _, quad := range quads {
			fmt.Fprintf(&b, "%.2f %.2f m\n", quad.x3, quad.y3)
			fmt.Fprintf(&b, "%.2f %.2f l\n", quad.x4, quad.y4)
			b.WriteString("S\n")
		}
	case "StrikeOut":
		if hasColor {
			annotationAppendDrawColor(&b, cVals, false)
		}
		blendMode = ""
		b.WriteString("[] 0 d 1 w\n")
		for _, quad := range quads {
			fmt.Fprintf(&b, "%.2f %.2f m\n", (quad.x1+quad.x3)/2.0, (quad.y1+quad.y3)/2.0)
			fmt.Fprintf(&b, "%.2f %.2f l\n", (quad.x2+quad.x4)/2.0, (quad.y2+quad.y4)/2.0)
			b.WriteString("S\n")
		}
	case "Squiggly":
		if hasColor {
			annotationAppendDrawColor(&b, cVals, false)
		}
		b.WriteString("[] 0 d 1 w\n")
		for _, quad := range quads {
			x1 := quad.x1
			y3 := quad.y3
			if math.IsNaN(x1) || math.IsInf(x1, 0) || math.IsNaN(quad.x2) || math.IsInf(quad.x2, 0) ||
				math.IsNaN(y3) || math.IsInf(y3, 0) || math.IsNaN(quad.y1) || math.IsInf(quad.y1, 0) {
				continue
			}
			h6 := (quad.y1 - y3) / 6.0
			fmt.Fprintf(&b, "%.2f %.2f m\n", x1, y3+h6)
			down := false
			const maxSquigglySteps = 10000
			for step := 0; step < maxSquigglySteps; step++ {
				down = !down
				nextX := x1 + 2
				if nextX == x1 {
					break
				}
				x1 = nextX
				y := y3 + h6
				if down {
					y = y3
				}
				fmt.Fprintf(&b, "%.2f %.2f l\n", x1, y)
				if x1 >= quad.x2 {
					break
				}
			}
			b.WriteString("S\n")
		}
	default: // Highlight
		if hasColor {
			annotationAppendDrawColor(&b, cVals, true)
		}
		biggestBorder := 0.0
		for _, quad := range quads {
			h4 := math.Abs(quad.y1-quad.y3) / 4.0
			if h4 > biggestBorder {
				biggestBorder = h4
			}
			annotationAppendHighlightPath(&b, quad)
		}
		appearBBox.setBorderWidth(biggestBorder)
	}
	b.WriteString("Q\n")

	pageBBox := appearBBox.pageRect()
	appearance := annotationBuildWrappedForm(b.String(), pageBBox, annotationOpacity(dict), blendMode)
	return renderAnnotationAppearanceStream(page, c, initial, pageBBox, appearance)
}

// renderPolygonAnnotation mirrors Poppler AnnotPolygon::draw & generatePolyLineAppearance (Annot.cc:6374-6521).
func renderPolygonAnnotation(page *entity.Page, c domaincanvas.Canvas, initial [6]float64, isPolyLine bool, annot *entity.Annotation) error {
	dict := annot.Dict()
	rect, ok := annotationRect(dict)
	if !ok {
		return nil
	}
	verts, ok := annotationNumberArray(dict.Get(entity.Name("Vertices")))
	if !ok || len(verts) < 2 {
		return nil
	}
	numVerts := len(verts) / 2
	vx := func(i int) float64 { return verts[2*i] }
	vy := func(i int) float64 { return verts[2*i+1] }

	appearBBox := newAnnotationAppearanceBBox(rect)
	border := annotationParseBorder(dict, 1.0)

	var b strings.Builder
	b.WriteString("q\n")
	if cVals, hasColor := annotationNumberArray(dict.Get(entity.Name("C"))); hasColor {
		annotationAppendDrawColor(&b, cVals, false)
	}
	annotationAppendLineStyleForBorder(&b, border)
	appearBBox.setBorderWidth(math.Max(1.0, border.width))

	icVals, hasIC := annotationNumberArray(dict.Get(entity.Name("IC")))
	hasFill := hasIC && len(icVals) > 0
	if hasFill {
		annotationAppendDrawColor(&b, icVals, true)
	}

	if isPolyLine {
		startStyle, endStyle := annotationLineEndingStyles(dict)
		if numVerts >= 2 {
			x1, y1 := vx(0), vy(0)
			x2, y2 := vx(1), vy(1)
			x3, y3 := vx(numVerts-2), vy(numVerts-2)
			x4, y4 := vx(numVerts-1), vy(numVerts-1)

			len1 := math.Hypot(x2-x1, y2-y1)
			len2 := math.Hypot(x4-x3, y4-y3)
			angle1 := math.Atan2(y2-y1, x2-x1)
			angle2 := math.Atan2(y4-y3, x4-x3)

			s1, c1 := math.Sin(angle1), math.Cos(angle1)
			matr1 := [6]float64{c1, s1, -s1, c1, x1 - rect[0], y1 - rect[1]}
			s2, c2 := math.Sin(angle2), math.Cos(angle2)
			matr2 := [6]float64{c2, s2, -s2, c2, x3 - rect[0], y3 - rect[1]}

			endSize1 := math.Min(6.0*border.width, len1/2.0)
			endSize2 := math.Min(6.0*border.width, len2/2.0)

			tx, ty := transformAnnotationPoint(matr1, annotationLineEndingXShorten(startStyle, endSize1), 0)
			fmt.Fprintf(&b, "%.2f %.2f m\n", tx, ty)
			appearBBox.extendTo(tx, ty)

			for i := 1; i < numVerts-1; i++ {
				px, py := vx(i)-rect[0], vy(i)-rect[1]
				fmt.Fprintf(&b, "%.2f %.2f l\n", px, py)
				appearBBox.extendTo(px, py)
			}

			tx, ty = transformAnnotationPoint(matr2, len2-annotationLineEndingXShorten(endStyle, endSize2), 0)
			fmt.Fprintf(&b, "%.2f %.2f l S\n", tx, ty)
			appearBBox.extendTo(tx, ty)

			if startStyle != "" && startStyle != "None" {
				extendX := -annotationLineEndingXExtendBBox(startStyle, endSize1)
				annotationDrawLineEnding(&b, startStyle, 0, 0, -endSize1, hasFill, matr1)
				tx, ty = transformAnnotationPoint(matr1, extendX, endSize1/2.0)
				appearBBox.extendTo(tx, ty)
				tx, ty = transformAnnotationPoint(matr1, extendX, -endSize1/2.0)
				appearBBox.extendTo(tx, ty)
			}
			if endStyle != "" && endStyle != "None" {
				extendX := annotationLineEndingXExtendBBox(endStyle, endSize2)
				annotationDrawLineEnding(&b, endStyle, len2, 0, endSize2, hasFill, matr2)
				tx, ty = transformAnnotationPoint(matr2, len2+extendX, endSize2/2.0)
				appearBBox.extendTo(tx, ty)
				tx, ty = transformAnnotationPoint(matr2, len2+extendX, -endSize2/2.0)
				appearBBox.extendTo(tx, ty)
			}
		}
	} else {
		px0, py0 := vx(0)-rect[0], vy(0)-rect[1]
		fmt.Fprintf(&b, "%.2f %.2f m\n", px0, py0)
		appearBBox.extendTo(px0, py0)
		for i := 1; i < numVerts; i++ {
			px, py := vx(i)-rect[0], vy(i)-rect[1]
			fmt.Fprintf(&b, "%.2f %.2f l\n", px, py)
			appearBBox.extendTo(px, py)
		}
		if hasFill {
			if border.width > 0 {
				b.WriteString("b\n")
			} else {
				b.WriteString("f\n")
			}
		} else if border.width > 0 {
			b.WriteString("s\n")
		}
	}
	b.WriteString("Q\n")

	appearance := annotationBuildWrappedForm(b.String(), appearBBox.bboxRect(), annotationOpacity(dict), "")
	return renderAnnotationAppearanceStream(page, c, initial, appearBBox.pageRect(), appearance)
}

func annotationLineEndingStyles(dict *entity.Dict) (string, string) {
	arr, ok := dict.Get(entity.Name("LE")).(*entity.Array)
	if !ok || arr.Len() < 2 {
		return "None", "None"
	}
	s := annotationName(arr.Get(0))
	e := annotationName(arr.Get(1))
	if s == "" {
		s = "None"
	}
	if e == "" {
		e = "None"
	}
	return s, e
}

// renderInkAnnotation mirrors Poppler AnnotInk::generateInkAppearance & draw (Annot.cc:6692-6777).
func renderInkAnnotation(page *entity.Page, c domaincanvas.Canvas, initial [6]float64, annot *entity.Annotation) error {
	dict := annot.Dict()
	rect, ok := annotationRect(dict)
	if !ok {
		return nil
	}
	paths := annotationInkList(dict.Get(entity.Name("InkList")))
	if len(paths) == 0 {
		return nil
	}

	appearBBox := newAnnotationAppearanceBBox(rect)
	border := annotationParseBorder(dict, 1.0)

	var b strings.Builder
	b.WriteString("q\n")
	if cVals, hasColor := annotationNumberArray(dict.Get(entity.Name("C"))); hasColor {
		annotationAppendDrawColor(&b, cVals, false)
	}
	annotationAppendLineStyleForBorder(&b, border)
	appearBBox.setBorderWidth(math.Max(1.0, border.width))

	for _, path := range paths {
		if len(path) == 0 {
			continue
		}
		px0, py0 := path[0].x-rect[0], path[0].y-rect[1]
		fmt.Fprintf(&b, "%.2f %.2f m\n", px0, py0)
		appearBBox.extendTo(px0, py0)
		for _, pt := range path[1:] {
			px, py := pt.x-rect[0], pt.y-rect[1]
			fmt.Fprintf(&b, "%.2f %.2f l\n", px, py)
			appearBBox.extendTo(px, py)
		}
		b.WriteString("S\n")
	}
	b.WriteString("Q\n")

	appearance := annotationBuildWrappedForm(b.String(), appearBBox.bboxRect(), annotationOpacity(dict), "")
	return renderAnnotationAppearanceStream(page, c, initial, appearBBox.pageRect(), appearance)
}

// renderLinkAnnotation draws the visible border of a Link annotation when
// /Border[2] (border width) is non-zero. Color is /C (RGB) defaulting to black.
func renderLinkAnnotation(page *entity.Page, c domaincanvas.Canvas, initial [6]float64, annot *entity.Annotation) error {
	dict := annot.Dict()
	rect, ok := annotationRect(dict)
	if !ok {
		return nil
	}
	// Poppler resolves Link border style through AnnotBorderBS when /BS is
	// present, otherwise /Border, otherwise a default width of 1.
	width := annotationBorderWidth(dict)
	if width <= 0 {
		return nil
	}
	// /C color array (RGB or gray); default black.
	borderColor := color.RGBA{R: 0, G: 0, B: 0, A: 255}
	if col, ok := annotationColorFromArray(dict.Get(entity.Name("C"))); ok {
		borderColor = col
	}
	if rect[2]-rect[0] <= 0 || rect[3]-rect[1] <= 0 {
		return nil
	}
	// Poppler draws the link border directly from /Rect's exact float64 endpoints
	// (Gfx::drawAnnot: moveTo(xMin,yMin), lineTo(xMax,yMin), lineTo(xMax,yMax),
	// lineTo(xMin,yMax), closePath, stroke) without width/2 inset and without
	// formatting coordinates through a text content stream round-trip.
	evaluator := domainrenderer.NewEvaluator(page.Document().XRef())
	evaluator.SetOperatorRecording(false)
	evaluator.SetTextExtraction(false)
	evaluator.SetCanvas(c)
	evaluator.SetInitialTransform(initial)
	evaluator.ExecuteOperators([]domainrenderer.Operator{
		{Opcode: "q"},
		{Opcode: "RG", Operands: []entity.Object{
			entity.NewReal(float64(borderColor.R) / 255.0),
			entity.NewReal(float64(borderColor.G) / 255.0),
			entity.NewReal(float64(borderColor.B) / 255.0),
		}},
		{Opcode: "w", Operands: []entity.Object{entity.NewReal(width)}},
		{Opcode: "m", Operands: []entity.Object{entity.NewReal(rect[0]), entity.NewReal(rect[1])}},
		{Opcode: "l", Operands: []entity.Object{entity.NewReal(rect[2]), entity.NewReal(rect[1])}},
		{Opcode: "l", Operands: []entity.Object{entity.NewReal(rect[2]), entity.NewReal(rect[3])}},
		{Opcode: "l", Operands: []entity.Object{entity.NewReal(rect[0]), entity.NewReal(rect[3])}},
		{Opcode: "h"},
		{Opcode: "S"},
		{Opcode: "Q"},
	})
	return nil
}

// renderWidgetAnnotation mirrors Poppler AnnotWidget::draw & generateFieldAppearance
// (Annot.cc:5075-5630). It uses the existing /AP/N appearance unless missing or
// AcroForm/NeedAppearances is true (excluding Signature fields).
func renderWidgetAnnotation(page *entity.Page, c domaincanvas.Canvas, initial [6]float64, annot *entity.Annotation) error {
	dict := annot.Dict()
	rect, ok := annotationRect(dict)
	if !ok {
		return nil
	}
	fieldType := annotationName(annotationInheritedObject(page, dict, entity.Name("FT")))
	appearance, hasAppearance := annotationNormalAppearanceStream(page, dict)
	useGeneratedAppearance := !hasAppearance || (fieldType != "Sig" && annotationDocumentNeedAppearances(page))
	if hasAppearance && !useGeneratedAppearance {
		return renderAnnotationAppearanceStream(page, c, initial, rect, appearance)
	}
	dx := rect[2] - rect[0]
	dy := rect[3] - rect[1]
	if dx <= 0 || dy <= 0 {
		return nil
	}

	var b strings.Builder
	// 1. Background fill (/MK /BG) — Annot.cc:5453-5460.
	mk, _ := resolveAnnotationObject(page, dict.GetRaw(entity.Name("MK"))).(*entity.Dict)
	var bgVals, bcVals []float64
	var hasBG, hasBC bool
	if mk != nil {
		if v, ok := annotationNumberArray(resolveAnnotationObject(page, mk.GetRaw(entity.Name("BG")))); ok && len(v) > 0 {
			bgVals, hasBG = v, true
		}
		if v, ok := annotationNumberArray(resolveAnnotationObject(page, mk.GetRaw(entity.Name("BC")))); ok && len(v) > 0 {
			bcVals, hasBC = v, true
		}
		if hasBG {
			annotationAppendDrawColor(&b, bgVals, true)
			fmt.Fprintf(&b, "0 0 %.2f %.2f re f\n", dx, dy)
		}
	}

	// 2. Field border (/MK /BC or /BG + /BS or /Border) — Annot.cc:5075-5171, 5462-5465.
	border := annotationParseBorder(dict, 0)
	if mk != nil && border.width > 0 && (hasBC || hasBG) {
		borderColor := bcVals
		if !hasBC {
			borderColor = bgVals
		}
		annotationAppendWidgetBorder(&b, border, borderColor, dx, dy)
	}

	// 3. Field content (Tx text or Ch list/combo box) — Annot.cc:5173-5414.
	var resources *entity.Dict
	da := annotationWidgetDA(page, dict)
	switch fieldType {
	case "Tx":
		if text, ok := annotationWidgetTextValue(page, dict); ok {
			if annotationAppendWidgetText(&b, page, dict, da, dx, dy, border.width, text) {
				resources = annotationWidgetResources(page, dict, appearance)
			}
		}
	case "Ch":
		if annotationAppendWidgetChoice(&b, page, dict, da, dx, dy, border.width) {
			resources = annotationWidgetResources(page, dict, appearance)
		}
	}

	if b.Len() == 0 {
		return nil
	}
	form := annotationCreateForm(b.String(), [4]float64{0, 0, dx, dy}, false, resources)
	return renderAnnotationAppearanceStream(page, c, initial, rect, form)
}

func annotationAppendWidgetBorder(b *strings.Builder, border annotationBorderSpec, borderColor []float64, dx, dy float64) {
	w := border.width
	switch border.style {
	case annotBorderDashed:
		b.WriteByte('[')
		for _, d := range border.dash {
			fmt.Fprintf(b, " %.2f", d)
		}
		b.WriteString("] 0 d\n")
		fmt.Fprintf(b, "%.2f w\n", w)
		annotationAppendDrawColor(b, borderColor, false)
		fmt.Fprintf(b, "%.2f %.2f %.2f %.2f re s\n", 0.5*w, 0.5*w, dx-w, dy-w)
	case annotBorderUnderlined:
		fmt.Fprintf(b, "%.2f w\n", w)
		annotationAppendDrawColor(b, borderColor, false)
		fmt.Fprintf(b, "0 0 m %.2f 0 l s\n", dx)
	default:
		fmt.Fprintf(b, "%.2f w\n", w)
		annotationAppendDrawColor(b, borderColor, false)
		fmt.Fprintf(b, "%.2f %.2f %.2f %.2f re s\n", 0.5*w, 0.5*w, dx-w, dy-w)
	}
	// Clip to the inside of the border (Annot.cc:5169).
	if dx-2*w > 0 && dy-2*w > 0 {
		fmt.Fprintf(b, "%.2f %.2f %.2f %.2f re W n\n", w, w, dx-2*w, dy-2*w)
	}
}

func annotationWidgetDA(page *entity.Page, dict *entity.Dict) string {
	if daObj, ok := annotationInheritedObject(page, dict, entity.Name("DA")).(*entity.String); ok && daObj != nil {
		if da := strings.TrimSpace(daObj.Value()); da != "" {
			return da
		}
	}
	if acroDict := annotationAcroFormDict(page); acroDict != nil {
		if daObj, ok := resolveAnnotationObject(page, acroDict.GetRaw(entity.Name("DA"))).(*entity.String); ok && daObj != nil {
			return strings.TrimSpace(daObj.Value())
		}
	}
	return ""
}

func annotationWidgetResources(page *entity.Page, dict *entity.Dict, appearance *entity.Stream) *entity.Dict {
	fieldDR := annotationResourceDict(page, annotationInheritedObject(page, dict, entity.Name("DR")))
	var acroDR *entity.Dict
	if acroDict := annotationAcroFormDict(page); acroDict != nil {
		acroDR = annotationResourceDict(page, acroDict.GetRaw(entity.Name("DR")))
	}
	if fieldDR != nil && acroDR != nil {
		return annotationMergeResourceDicts(page, fieldDR, acroDR)
	}
	if fieldDR != nil {
		return fieldDR
	}
	if acroDR != nil {
		return acroDR
	}
	if appearance != nil && appearance.Dict() != nil {
		return annotationResourceDict(page, appearance.Dict().GetRaw(entity.Name("Resources")))
	}
	return nil
}

// annotationMergeResourceDicts mirrors Poppler's recursiveMergeDicts for field DR + AcroForm DR (Annot.cc:5417-5490).
func annotationMergeResourceDicts(page *entity.Page, primary, secondary *entity.Dict) *entity.Dict {
	merged := entity.NewDict()
	for _, key := range primary.Keys() {
		merged.Set(key, primary.GetRaw(key))
	}
	for _, key := range secondary.Keys() {
		secVal := secondary.GetRaw(key)
		if !merged.Has(key) {
			merged.Set(key, secVal)
			continue
		}
		primDict, ok1 := resolveAnnotationObject(page, merged.GetRaw(key)).(*entity.Dict)
		secDict, ok2 := resolveAnnotationObject(page, secVal).(*entity.Dict)
		if ok1 && ok2 && primDict != nil && secDict != nil {
			sub := entity.NewDict()
			for _, sk := range primDict.Keys() {
				sub.Set(sk, primDict.GetRaw(sk))
			}
			for _, sk := range secDict.Keys() {
				if !sub.Has(sk) {
					sub.Set(sk, secDict.GetRaw(sk))
				}
			}
			merged.Set(key, sub)
		}
	}
	return merged
}

func annotationAcroFormDict(page *entity.Page) *entity.Dict {
	if page == nil || page.Document() == nil || page.Document().Catalog() == nil {
		return nil
	}
	acroForm := resolveAnnotationObject(page, page.Document().Catalog().GetRaw(entity.Name("AcroForm")))
	acroDict, _ := acroForm.(*entity.Dict)
	return acroDict
}

func annotationAppendWidgetText(
	b *strings.Builder,
	page *entity.Page,
	dict *entity.Dict,
	da string,
	dx, dy, borderWidth float64,
	text string,
) bool {
	if da == "" {
		return false
	}
	fontName, fontSize, tfPos := annotationDATextFont(da)
	if tfPos < 0 {
		return false
	}
	flags := annotationInteger(annotationInheritedObject(page, dict, entity.Name("Ff")))
	multiline := flags&annotationTextFieldMultiline != 0
	if flags&annotationTextFieldPassword != 0 {
		text = strings.Repeat("*", len([]rune(text)))
	}

	if multiline {
		// Multi-line layout (Annot.cc:4706-4735). Auto font size is not
		// supported for multi-line fields yet.
		if fontSize <= 0 {
			return false
		}
		b.WriteString("q\n")
		b.WriteString("BT\n")
		b.WriteString(annotationDAWithTextMatrix(da, 0, dy-3))
		b.WriteByte('\n')
		fmt.Fprintf(b, "%.2f %.2f Td\n", borderWidth+2, -fontSize)
		b.WriteString(annotationPDFLiteralString(text))
		b.WriteString(" Tj\n")
		b.WriteString("ET\n")
		b.WriteString("Q\n")
		return true
	}

	nCombs := 0
	if flags&annotationTextFieldComb != 0 {
		if maxLen := annotationInteger(annotationInheritedObject(page, dict, entity.Name("MaxLen"))); maxLen > 0 {
			nCombs = maxLen
		}
	}
	widthOf := annotationGlyphWidthFunc(page, annotationWidgetResources(page, dict, nil), fontName)
	layout, ok := annotationLayoutSingleLineText(
		da, widthOf, []rune(text), fontSize, dx, dy, borderWidth,
		annotationWidgetQuadding(page, dict), nCombs,
	)
	if !ok {
		return false
	}

	b.WriteString("q\n")
	b.WriteString("BT\n")
	b.WriteString(layout.commands)
	b.WriteString("ET\n")
	b.WriteString("Q\n")
	return true
}

type annotationChoiceItem struct {
	export  string
	display string
}

// annotationAppendWidgetChoice mirrors Poppler AnnotAppearanceBuilder::drawFormFieldChoice & drawListBox (Annot.cc:4975-5073, 5388-5414).
func annotationAppendWidgetChoice(
	b *strings.Builder,
	page *entity.Page,
	dict *entity.Dict,
	da string,
	dx, dy, borderWidth float64,
) bool {
	if da == "" {
		return false
	}
	fontSize := annotationDefaultAppearanceFontSize(da)
	if fontSize <= 0 {
		return false
	}
	flags := annotationInteger(annotationInheritedObject(page, dict, entity.Name("Ff")))
	isCombo := flags&annotationChoiceFieldCombo != 0
	if isCombo {
		if valObj, ok := annotationInheritedObject(page, dict, entity.Name("V")).(*entity.String); ok && valObj != nil {
			if text, ok := annotationTextString(valObj); ok && text != "" {
				return annotationAppendWidgetText(b, page, dict, da, dx, dy, borderWidth, text)
			}
		}
		return false
	}

	// ListBox: draw all visible /Opt choices starting from /TI (Annot.cc:5002-5070).
	optArr, ok := annotationInheritedObject(page, dict, entity.Name("Opt")).(*entity.Array)
	if !ok || optArr == nil || optArr.Len() == 0 {
		return false
	}
	items := make([]annotationChoiceItem, 0, optArr.Len())
	for i := 0; i < optArr.Len(); i++ {
		elem := resolveAnnotationObject(page, optArr.Get(i))
		switch v := elem.(type) {
		case *entity.String:
			if text, ok := annotationTextString(v); ok {
				items = append(items, annotationChoiceItem{export: text, display: text})
			}
		case *entity.Array:
			if v.Len() >= 2 {
				expStr, _ := resolveAnnotationObject(page, v.Get(0)).(*entity.String)
				dispStr, _ := resolveAnnotationObject(page, v.Get(1)).(*entity.String)
				exp, _ := annotationTextString(expStr)
				disp, _ := annotationTextString(dispStr)
				items = append(items, annotationChoiceItem{export: exp, display: disp})
			} else if v.Len() == 1 {
				s, _ := resolveAnnotationObject(page, v.Get(0)).(*entity.String)
				text, _ := annotationTextString(s)
				items = append(items, annotationChoiceItem{export: text, display: text})
			}
		}
	}
	if len(items) == 0 {
		return false
	}

	selectedIdx := annotationChoiceSelectedIndices(page, dict, items)
	topIndex := annotationInteger(annotationInheritedObject(page, dict, entity.Name("TI")))
	if topIndex < 0 {
		topIndex = 0
	}

	y := dy - 1.1*fontSize
	for i := topIndex; i < len(items); i++ {
		b.WriteString("q\n")
		if selectedIdx[i] {
			b.WriteString("0 g f\n")
			fmt.Fprintf(b, "%.2f %.2f %.2f %.2f re f\n", borderWidth, y-0.2*fontSize, dx-2*borderWidth, 1.1*fontSize)
		}
		b.WriteString("BT\n")
		x := annotationWidgetTextX(dict, dx, fontSize, borderWidth, items[i].display)
		b.WriteString(annotationDAWithTextMatrix(da, x, y))
		b.WriteByte('\n')
		if selectedIdx[i] {
			b.WriteString("1 g\n")
		}
		b.WriteString(annotationPDFLiteralString(items[i].display))
		b.WriteString(" Tj\n")
		b.WriteString("ET\n")
		b.WriteString("Q\n")
		y -= 1.1 * fontSize
	}
	return true
}

func annotationChoiceSelectedIndices(page *entity.Page, dict *entity.Dict, items []annotationChoiceItem) map[int]bool {
	selected := make(map[int]bool)
	if idxArr, ok := annotationInheritedObject(page, dict, entity.Name("I")).(*entity.Array); ok && idxArr != nil {
		for i := 0; i < idxArr.Len(); i++ {
			idx := annotationInteger(resolveAnnotationObject(page, idxArr.Get(i)))
			if idx >= 0 && idx < len(items) {
				selected[idx] = true
			}
		}
	}
	if len(selected) > 0 {
		return selected
	}
	matchVal := func(val string) {
		if val == "" {
			return
		}
		for i, item := range items {
			if item.export == val || item.display == val {
				selected[i] = true
			}
		}
	}
	switch v := annotationInheritedObject(page, dict, entity.Name("V")).(type) {
	case *entity.String:
		if s, ok := annotationTextString(v); ok {
			matchVal(s)
		}
	case *entity.Array:
		for i := 0; i < v.Len(); i++ {
			if elem, ok := resolveAnnotationObject(page, v.Get(i)).(*entity.String); ok {
				if s, ok := annotationTextString(elem); ok {
					matchVal(s)
				}
			}
		}
	}
	return selected
}

func annotationWidgetTextValue(page *entity.Page, dict *entity.Dict) (string, bool) {
	if annotationName(annotationInheritedObject(page, dict, entity.Name("FT"))) != "Tx" {
		return "", false
	}
	value, ok := annotationInheritedObject(page, dict, entity.Name("V")).(*entity.String)
	if !ok || value == nil {
		return "", false
	}
	text, ok := annotationTextString(value)
	if !ok || text == "" {
		return "", false
	}
	return text, true
}

func annotationInheritedObject(page *entity.Page, dict *entity.Dict, key entity.Name) entity.Object {
	const maxParentChainDepth = 64
	visited := make(map[*entity.Dict]struct{}, 4)
	for current, depth := dict, 0; current != nil && depth < maxParentChainDepth; depth++ {
		if _, seen := visited[current]; seen {
			break
		}
		visited[current] = struct{}{}
		if obj := current.GetRaw(key); obj != nil {
			return resolveAnnotationObject(page, obj)
		}
		parent := resolveAnnotationObject(page, current.GetRaw(entity.Name("Parent")))
		parentDict, _ := parent.(*entity.Dict)
		current = parentDict
	}
	return nil
}

func annotationWidgetUsesGeneratedAppearance(page *entity.Page, hasAppearance bool) bool {
	return !hasAppearance || annotationDocumentNeedAppearances(page)
}

func annotationExistingAppearance(page *entity.Page, dict *entity.Dict) (*entity.Stream, [4]float64, bool) {
	var zero [4]float64
	rect, ok := annotationRect(dict)
	if !ok {
		return nil, zero, false
	}
	appearance, ok := annotationNormalAppearanceStream(page, dict)
	if !ok {
		return nil, zero, false
	}
	return appearance, rect, true
}

func annotationDocumentNeedAppearances(page *entity.Page) bool {
	acroDict := annotationAcroFormDict(page)
	if acroDict == nil {
		return false
	}
	need, _ := resolveAnnotationObject(page, acroDict.GetRaw(entity.Name("NeedAppearances"))).(*entity.Boolean)
	return need != nil && need.Value()
}

func annotationWidgetTextX(dict *entity.Dict, dx, fontSize, borderWidth float64, text string) float64 {
	quadding := annotationInteger(dict.Get(entity.Name("Q")))
	switch quadding {
	case 1:
		// Centering needs the laid-out text width to be exact. Keep a rough
		// fallback for generated appearances that otherwise would not render.
		return math.Max(0, (dx-float64(len(text))*fontSize*0.5)/2)
	case 2:
		return math.Max(borderWidth, dx-borderWidth-2-float64(len(text))*fontSize*0.5)
	default:
		return borderWidth + 2
	}
}

func annotationDAWithTextMatrix(da string, x, y float64) string {
	tokens := strings.Fields(da)
	for i, token := range tokens {
		if token == "Tm" && i >= 6 {
			tokens[i-2] = fmt.Sprintf("%.2f", x)
			tokens[i-1] = fmt.Sprintf("%.2f", y)
			return strings.Join(tokens, " ")
		}
	}
	return fmt.Sprintf("%s 1 0 0 1 %.2f %.2f Tm", da, x, y)
}

func annotationDefaultAppearanceFontSize(da string) float64 {
	tokens := strings.Fields(da)
	for i, token := range tokens {
		if token != "Tf" || i < 2 {
			continue
		}
		size, err := strconv.ParseFloat(tokens[i-1], 64)
		if err == nil {
			return size
		}
	}
	return 0
}

func annotationResourceDict(page *entity.Page, obj entity.Object) *entity.Dict {
	resolved := resolveAnnotationObject(page, obj)
	if streamObj, ok := resolved.(*entity.Stream); ok {
		resolved = streamObj.Dict()
	}
	resources, _ := resolved.(*entity.Dict)
	return resources
}

func annotationTextString(value *entity.String) (string, bool) {
	if value == nil {
		return "", false
	}
	data := []byte(value.Value())
	if value.IsHex() {
		hexText := strings.TrimSpace(value.Value())
		if len(hexText)%2 == 1 {
			hexText += "0"
		}
		decoded, err := hex.DecodeString(hexText)
		if err == nil {
			data = decoded
		} else {
			// The parser currently stores hex strings as decoded bytes while
			// preserving IsHex=true; keep those bytes instead of dropping /V.
			data = []byte(value.Value())
		}
	}
	if len(data) >= 2 {
		switch {
		case data[0] == 0xfe && data[1] == 0xff:
			return decodeUTF16(data[2:], false), true
		case data[0] == 0xff && data[1] == 0xfe:
			return decodeUTF16(data[2:], true), true
		}
	}
	return string(data), true
}

func decodeUTF16(data []byte, littleEndian bool) string {
	if len(data)%2 == 1 {
		data = data[:len(data)-1]
	}
	words := make([]uint16, 0, len(data)/2)
	for i := 0; i+1 < len(data); i += 2 {
		if littleEndian {
			words = append(words, uint16(data[i])|uint16(data[i+1])<<8)
		} else {
			words = append(words, uint16(data[i])<<8|uint16(data[i+1]))
		}
	}
	return string(utf16.Decode(words))
}

func annotationPDFLiteralString(text string) string {
	var b strings.Builder
	b.WriteByte('(')
	for _, r := range text {
		switch r {
		case '\\', '(', ')':
			b.WriteByte('\\')
			b.WriteRune(r)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 || r > 0x7e {
				b.WriteByte('?')
				continue
			}
			b.WriteRune(r)
		}
	}
	b.WriteByte(')')
	return b.String()
}

func annotationNormalAppearanceStream(page *entity.Page, dict *entity.Dict) (*entity.Stream, bool) {
	if dict == nil {
		return nil, false
	}
	apObj := resolveAnnotationObject(page, dict.GetRaw(entity.Name("AP")))
	apDict, ok := apObj.(*entity.Dict)
	if !ok || apDict == nil {
		return nil, false
	}
	normalObj := resolveAnnotationObject(page, apDict.GetRaw(entity.Name("N")))
	if stream, ok := normalObj.(*entity.Stream); ok {
		return stream, true
	}
	normalDict, ok := normalObj.(*entity.Dict)
	if !ok || normalDict == nil {
		return nil, false
	}
	for _, state := range annotationAppearanceStateNames(dict) {
		if state == "" {
			continue
		}
		if stream, ok := resolveAnnotationObject(page, normalDict.Get(entity.Name(state))).(*entity.Stream); ok {
			return stream, true
		}
	}
	return nil, false
}

func annotationAppearanceStateNames(dict *entity.Dict) []string {
	states := make([]string, 0, 3)
	if state := annotationName(dict.Get(entity.Name("AS"))); state != "" {
		states = append(states, state)
	}
	if state := annotationName(dict.Get(entity.Name("V"))); state != "" {
		states = append(states, state)
	}
	states = append(states, "Off")
	return states
}

func resolveAnnotationObject(page *entity.Page, obj entity.Object) entity.Object {
	if ref, ok := obj.(entity.Ref); ok && page != nil && page.Document() != nil && page.Document().XRef() != nil {
		if resolved, err := page.Document().XRef().Fetch(ref); err == nil {
			return resolved
		}
	}
	return obj
}

func renderAnnotationAppearanceStream(page *entity.Page, c domaincanvas.Canvas, initial [6]float64, rect [4]float64, appearance *entity.Stream) error {
	if appearance == nil || appearance.Dict() == nil {
		return nil
	}
	matrix, ok := annotationAppearanceMatrixForRect(appearance, rect)
	if !ok {
		return nil
	}
	clonedObj := appearance.Clone()
	cloned, ok := clonedObj.(*entity.Stream)
	if !ok {
		return nil
	}
	clonedDict := cloned.Dict()
	if clonedDict == nil {
		clonedDict = entity.NewDict()
	}
	clonedDict.Set(entity.Name("Matrix"), annotationMatrixArray(matrix))
	cloned.SetDict(clonedDict)

	evaluator := domainrenderer.NewEvaluator(page.Document().XRef())
	evaluator.SetOperatorRecording(false)
	evaluator.SetTextExtraction(false)
	if docCache, _ := page.Document().GetOrInitRenderCache(func() any {
		return domainrenderer.NewDocumentRenderCache()
	}).(*domainrenderer.DocumentRenderCache); docCache != nil {
		evaluator.SetDocumentCache(docCache)
	}
	evaluator.SetCanvas(c)
	evaluator.SetInitialTransform(initial)
	if err := evaluator.EvaluateFormXObject(cloned, entity.Name("AnnotAP")); err != nil {
		return fmt.Errorf("render annotation appearance stream: %w", err)
	}
	return nil
}

func annotationAppearanceMatrixForRect(appearance *entity.Stream, rect [4]float64) ([6]float64, bool) {
	var zero [6]float64
	dict := appearance.Dict()
	bboxValues, ok := annotationNumberArray(dict.Get(entity.Name("BBox")))
	if !ok || len(bboxValues) != 4 {
		return zero, false
	}
	matrix := [6]float64{1, 0, 0, 1, 0, 0}
	if matrixValues, ok := annotationNumberArray(dict.Get(entity.Name("Matrix"))); ok && len(matrixValues) >= 6 {
		copy(matrix[:], matrixValues[:6])
	}

	formXMin, formYMin, formXMax, formYMax := transformedBBox(bboxValues, matrix)
	sx := 1.0
	if formXMin != formXMax {
		sx = (rect[2] - rect[0]) / (formXMax - formXMin)
	}
	sy := 1.0
	if formYMin != formYMax {
		sy = (rect[3] - rect[1]) / (formYMax - formYMin)
	}
	tx := -formXMin*sx + rect[0]
	ty := -formYMin*sy + rect[1]

	matrix[0] *= sx
	matrix[1] *= sy
	matrix[2] *= sx
	matrix[3] *= sy
	matrix[4] = matrix[4]*sx + tx
	matrix[5] = matrix[5]*sy + ty
	return matrix, true
}

func transformedBBox(bbox []float64, matrix [6]float64) (float64, float64, float64, float64) {
	x0, y0 := transformAnnotationPoint(matrix, bbox[0], bbox[1])
	xMin, yMin, xMax, yMax := x0, y0, x0, y0
	for _, pt := range [][2]float64{
		{bbox[0], bbox[3]},
		{bbox[2], bbox[1]},
		{bbox[2], bbox[3]},
	} {
		x, y := transformAnnotationPoint(matrix, pt[0], pt[1])
		xMin = math.Min(xMin, x)
		yMin = math.Min(yMin, y)
		xMax = math.Max(xMax, x)
		yMax = math.Max(yMax, y)
	}
	return xMin, yMin, xMax, yMax
}

func transformAnnotationPoint(matrix [6]float64, x, y float64) (float64, float64) {
	return x*matrix[0] + y*matrix[2] + matrix[4], x*matrix[1] + y*matrix[3] + matrix[5]
}

func annotationMatrixArray(matrix [6]float64) *entity.Array {
	return entity.NewArray(
		entity.NewReal(matrix[0]),
		entity.NewReal(matrix[1]),
		entity.NewReal(matrix[2]),
		entity.NewReal(matrix[3]),
		entity.NewReal(matrix[4]),
		entity.NewReal(matrix[5]),
	)
}

// annotationColorFromArray reads a PDF color array (1, 3, or 4 components in
// 0..1) and returns an RGBA. Returns false if the value is not a color array.
func annotationColorFromArray(obj entity.Object) (color.RGBA, bool) {
	arr, ok := obj.(*entity.Array)
	if !ok || arr.Len() == 0 {
		return color.RGBA{}, false
	}
	clamp := func(v float64) uint8 {
		if v < 0 {
			v = 0
		}
		if v > 1 {
			v = 1
		}
		return uint8(v*255 + 0.5)
	}
	get := func(i int) (float64, bool) {
		switch v := arr.Get(i).(type) {
		case *entity.Real:
			return v.Value(), true
		case *entity.Integer:
			return float64(v.Value()), true
		}
		return 0, false
	}
	switch arr.Len() {
	case 1:
		v, ok := get(0)
		if !ok {
			return color.RGBA{}, false
		}
		g := clamp(v)
		return color.RGBA{R: g, G: g, B: g, A: 255}, true
	case 3:
		r, ok1 := get(0)
		g, ok2 := get(1)
		b, ok3 := get(2)
		if !ok1 || !ok2 || !ok3 {
			return color.RGBA{}, false
		}
		return color.RGBA{R: clamp(r), G: clamp(g), B: clamp(b), A: 255}, true
	case 4:
		c, ok1 := get(0)
		m, ok2 := get(1)
		y, ok3 := get(2)
		k, ok4 := get(3)
		if !ok1 || !ok2 || !ok3 || !ok4 {
			return color.RGBA{}, false
		}
		// Naive CMYK→RGB (matches widget border convention which is rarely CMYK).
		return color.RGBA{
			R: clamp((1 - c) * (1 - k)),
			G: clamp((1 - m) * (1 - k)),
			B: clamp((1 - y) * (1 - k)),
			A: 255,
		}, true
	}
	return color.RGBA{}, false
}

func annotationAppendHighlightPath(b *strings.Builder, quad annotationQuad) {
	h4 := math.Abs(quad.y1-quad.y3) / 4
	fmt.Fprintf(b, "%.2f %.2f m\n", quad.x3, quad.y3)
	fmt.Fprintf(b, "%.2f %.2f %.2f %.2f %.2f %.2f c\n", quad.x3-h4, quad.y3+h4, quad.x1-h4, quad.y1-h4, quad.x1, quad.y1)
	fmt.Fprintf(b, "%.2f %.2f l\n", quad.x2, quad.y2)
	fmt.Fprintf(b, "%.2f %.2f %.2f %.2f %.2f %.2f c\n", quad.x2+h4, quad.y2-h4, quad.x4+h4, quad.y4+h4, quad.x4, quad.y4)
	b.WriteString("f\n")
}

func annotationAppendFillColor(b *strings.Builder, c color.RGBA) {
	fmt.Fprintf(b, "%.5f %.5f %.5f rg\n", float64(c.R)/255, float64(c.G)/255, float64(c.B)/255)
}

func annotationRect(dict *entity.Dict) ([4]float64, bool) {
	var rect [4]float64
	values, ok := annotationNumberArray(dict.Get(entity.Name("Rect")))
	if !ok || len(values) != 4 {
		return rect, false
	}
	copy(rect[:], values)
	if rect[0] > rect[2] {
		rect[0], rect[2] = rect[2], rect[0]
	}
	if rect[1] > rect[3] {
		rect[1], rect[3] = rect[3], rect[1]
	}
	return rect, true
}

func annotationQuadPoints(obj entity.Object) []annotationQuad {
	values, ok := annotationNumberArray(obj)
	if !ok || len(values) < 8 {
		return nil
	}
	quads := make([]annotationQuad, 0, len(values)/8)
	for i := 0; i+7 < len(values); i += 8 {
		quads = append(quads, annotationQuad{
			x1: values[i],
			y1: values[i+1],
			x2: values[i+2],
			y2: values[i+3],
			x3: values[i+4],
			y3: values[i+5],
			x4: values[i+6],
			y4: values[i+7],
		})
	}
	return quads
}

func annotationInkList(obj entity.Object) [][]annotationPoint {
	arr, ok := obj.(*entity.Array)
	if !ok {
		return nil
	}
	paths := make([][]annotationPoint, 0, arr.Len())
	for i := 0; i < arr.Len(); i++ {
		values, ok := annotationNumberArray(arr.Get(i))
		if !ok || len(values) < 2 {
			continue
		}
		path := make([]annotationPoint, 0, len(values)/2)
		for j := 0; j+1 < len(values); j += 2 {
			path = append(path, annotationPoint{x: values[j], y: values[j+1]})
		}
		paths = append(paths, path)
	}
	return paths
}

func annotationBorderWidth(dict *entity.Dict) float64 {
	if bs, ok := dict.Get(entity.Name("BS")).(*entity.Dict); ok {
		if width, ok := annotationNumber(bs.Get(entity.Name("W"))); ok && width >= 0 {
			return width
		}
	}
	values, ok := annotationNumberArray(dict.Get(entity.Name("Border")))
	if ok && len(values) >= 3 && values[2] >= 0 {
		return values[2]
	}
	return 1
}

func annotationNumberArray(obj entity.Object) ([]float64, bool) {
	arr, ok := obj.(*entity.Array)
	if !ok {
		return nil, false
	}
	values := make([]float64, 0, arr.Len())
	for i := 0; i < arr.Len(); i++ {
		value, ok := annotationNumber(arr.Get(i))
		if !ok {
			return nil, false
		}
		values = append(values, value)
	}
	return values, true
}

func annotationNumber(obj entity.Object) (float64, bool) {
	switch v := obj.(type) {
	case *entity.Integer:
		return float64(v.Value()), true
	case *entity.Real:
		return v.Value(), true
	default:
		return 0, false
	}
}

func annotationInteger(obj entity.Object) int {
	switch v := obj.(type) {
	case *entity.Integer:
		return int(v.Value())
	case *entity.Real:
		return int(v.Value())
	default:
		return 0
	}
}

func annotationName(obj entity.Object) string {
	if name, ok := obj.(entity.Name); ok {
		return name.Value()
	}
	return ""
}
