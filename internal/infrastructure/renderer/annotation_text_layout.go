package renderer

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
	"github.com/dh-kam/pdf-go/internal/infrastructure/font/standard"
)

const (
	annotationTextFieldPassword = 1 << 13
	annotationTextFieldComb     = 1 << 24

	// annotationFallbackGlyphWidth is the advance (in em) used when a field's
	// font exposes no usable width information.
	annotationFallbackGlyphWidth = 0.5
)

// annotationWidgetQuadding returns the field's /Q (inherited), falling back to
// the AcroForm /Q like Poppler's FormFieldText quadding lookup (Annot.cc:5246-5252).
func annotationWidgetQuadding(page *entity.Page, dict *entity.Dict) int {
	if q := annotationInheritedObject(page, dict, entity.Name("Q")); q != nil {
		return annotationInteger(q)
	}
	if acro := annotationAcroFormDict(page); acro != nil {
		return annotationInteger(resolveAnnotationObject(page, acro.GetRaw(entity.Name("Q"))))
	}
	return 0
}

// annotationDATextFont returns the font resource name and size from a DA string.
func annotationDATextFont(da string) (name string, size float64, tfPos int) {
	tokens := strings.Fields(da)
	tfPos = -1
	for i := 2; i < len(tokens); i++ {
		if tokens[i] == "Tf" {
			tfPos = i - 2
		}
	}
	if tfPos < 0 {
		return "", 0, -1
	}
	size, _ = strconv.ParseFloat(tokens[tfPos+1], 64)
	return strings.TrimPrefix(tokens[tfPos], "/"), size, tfPos
}

// annotationDAWithFontSize rewrites the last Tf size operand of a DA string (matching annotationDATextFont).
func annotationDAWithFontSize(da string, size float64) string {
	tokens := strings.Fields(da)
	lastTf := -1
	for i := 2; i < len(tokens); i++ {
		if tokens[i] == "Tf" {
			lastTf = i
		}
	}
	if lastTf >= 2 {
		tokens[lastTf-1] = fmt.Sprintf("%.2f", size)
	}
	return strings.Join(tokens, " ")
}

// annotationGlyphWidthFunc builds a per-rune advance function (in em) for the
// DA font, mirroring GfxFont::getNextChar's dx for simple fonts: /Widths first,
// then the descriptor /MissingWidth, then the Base-14 metrics.
func annotationGlyphWidthFunc(page *entity.Page, resources *entity.Dict, fontName string) func(rune) float64 {
	fallback := func(rune) float64 { return annotationFallbackGlyphWidth }
	if resources == nil || fontName == "" {
		return fallback
	}
	fonts, _ := resolveAnnotationObject(page, resources.GetRaw(entity.Name("Font"))).(*entity.Dict)
	if fonts == nil {
		return fallback
	}
	fontDict, _ := resolveAnnotationObject(page, fonts.GetRaw(entity.Name(fontName))).(*entity.Dict)
	if fontDict == nil {
		return fallback
	}

	if widths, ok := annotationNumberArray(resolveAnnotationObject(page, fontDict.GetRaw(entity.Name("Widths")))); ok && len(widths) > 0 {
		firstChar := annotationInteger(resolveAnnotationObject(page, fontDict.GetRaw(entity.Name("FirstChar"))))
		missing := 0.0
		if desc, _ := resolveAnnotationObject(page, fontDict.GetRaw(entity.Name("FontDescriptor"))).(*entity.Dict); desc != nil {
			if mw, ok := annotationNumber(resolveAnnotationObject(page, desc.GetRaw(entity.Name("MissingWidth")))); ok {
				missing = mw
			}
		}
		return func(r rune) float64 {
			idx := int(r) - firstChar
			if r < 0 || r > 255 || idx < 0 || idx >= len(widths) {
				return missing / 1000
			}
			return widths[idx] / 1000
		}
	}

	baseFont := strings.TrimPrefix(annotationName(resolveAnnotationObject(page, fontDict.GetRaw(entity.Name("BaseFont")))), "/")
	if std, ok := standard.GetFont(baseFont); ok && std != nil {
		if upem := float64(std.UnitsPerEm()); upem > 0 {
			return func(r rune) float64 {
				w, err := std.GetGlyphWidth(uint32(r))
				if err != nil || w <= 0 {
					return annotationFallbackGlyphWidth
				}
				return w / upem
			}
		}
	}
	return fallback
}

// annotationSingleLineTextLayout holds the Poppler AnnotAppearanceBuilder::drawText
// single-line layout results (Annot.cc:4738-4858).
type annotationSingleLineTextLayout struct {
	da       string
	fontSize float64
	commands string
}

// annotationLayoutSingleLineText lays out single-line (optionally comb) text.
func annotationLayoutSingleLineText(
	da string, widthOf func(rune) float64, runes []rune,
	fontSize, dx, dy, borderWidth float64, quadding, nCombs int,
) (annotationSingleLineTextLayout, bool) {
	if len(runes) == 0 {
		return annotationSingleLineTextLayout{}, false
	}
	totalWidth := 0.0
	for _, r := range runes {
		totalWidth += widthOf(r)
	}

	var cmds strings.Builder
	if nCombs > 0 {
		w := (dx - 2*borderWidth) / float64(nCombs)
		if fontSize == 0 {
			fontSize = math.Floor(math.Min(dy-2*borderWidth, w))
			da = annotationDAWithFontSize(da, fontSize)
		}
		if fontSize <= 0 {
			return annotationSingleLineTextLayout{}, false
		}
		charCount := len(runes)
		if charCount > nCombs {
			charCount = nCombs
		}
		var x float64
		switch quadding {
		case 1:
			x = borderWidth + float64(nCombs-charCount)/2.0*w
		case 2:
			x = borderWidth + float64(nCombs-charCount)*w
		default:
			x = borderWidth
		}
		y := 0.5*dy - 0.4*fontSize
		cmds.WriteString(annotationDAWithTextMatrix(da, x, y))
		cmds.WriteByte('\n')
		xPrev := w
		for i := 0; i < charCount; i++ {
			combX := 0.5 * (w - widthOf(runes[i])*fontSize)
			fmt.Fprintf(&cmds, "%.2f 0 Td\n", combX-xPrev+w)
			cmds.WriteString(annotationPDFLiteralString(string(runes[i])))
			cmds.WriteString(" Tj\n")
			xPrev = combX
		}
		return annotationSingleLineTextLayout{da: da, fontSize: fontSize, commands: cmds.String()}, true
	}

	if fontSize == 0 {
		fontSize = dy - 2*borderWidth
		if totalWidth > 0 {
			if fs2 := (dx - 4 - 2*borderWidth) / totalWidth; fs2 < fontSize {
				fontSize = fs2
			}
		}
		fontSize = math.Floor(fontSize)
		da = annotationDAWithFontSize(da, fontSize)
	}
	if fontSize <= 0 {
		return annotationSingleLineTextLayout{}, false
	}
	usedWidth := totalWidth * fontSize
	var x float64
	switch quadding {
	case 1:
		x = (dx - usedWidth) / 2
	case 2:
		x = dx - borderWidth - 2 - usedWidth
	default:
		x = borderWidth + 2
	}
	y := 0.5*dy - 0.4*fontSize
	cmds.WriteString(annotationDAWithTextMatrix(da, x, y))
	cmds.WriteByte('\n')
	cmds.WriteString(annotationPDFLiteralString(string(runes)))
	cmds.WriteString(" Tj\n")
	return annotationSingleLineTextLayout{da: da, fontSize: fontSize, commands: cmds.String()}, true
}
