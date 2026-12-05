//go:build !pdfgo_slim

//nolint:revive,errcheck // Java legacy parity aliases intentionally keep original exported naming and best-effort side effects.
package pdf

import (
	"strings"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
)

// FindCaretPos is an exported API.
func (d *Document) FindCaretPos(args ...interface{}) []float64 {
	pageIndex := d.legacyPageIndexFromArgs(args...)
	if pageIndex < 0 {
		return nil
	}

	caret := 0
	for i := range args {
		if value, ok := legacyIntFromAny(args[i]); ok && value >= 0 {
			// The first numeric argument is typically the page selector.
			// Skip values that resolve to the current page index so callers can
			// pass `FindCaretPos(page, caret)` without the page number being
			// treated as the caret position.
			if resolved, resolvedOK := d.resolveLegacyPageIndex(value); resolvedOK && resolved == pageIndex {
				continue
			}
			caret = value
			break
		}
	}

	layer, err := d.extractTextLayer(pageIndex)
	if err != nil {
		return nil
	}
	spans := buildTextSearchItemSpans(layer.GetItems())
	if len(spans) == 0 {
		return nil
	}

	target := spans[0]
	if caret <= 0 {
		return []float64{target.xMin, target.yMin, target.xMin, target.yMax}
	}

	for i := range spans {
		span := spans[i]
		if caret >= span.start && caret <= span.end {
			return []float64{span.xMin, span.yMin, span.xMin, span.yMax}
		}
		if caret > span.end {
			target = span
		}
	}

	return []float64{target.xMax, target.yMin, target.xMax, target.yMax}
}

// GetHighlightInLine returns the requested value.
func (d *Document) GetHighlightInLine(pageNumber int) []interface{} {
	pageIndex := pageNumber
	if resolved, ok := d.resolveLegacyPageIndex(pageNumber); ok {
		pageIndex = resolved
	}
	if pageIndex < 0 {
		return nil
	}

	lines, err := d.TextLines(pageIndex)
	if err != nil || len(lines) == 0 {
		return nil
	}

	out := make([]interface{}, 0, len(lines))
	for index := range lines {
		line := lines[index]
		if len(line.Items) == 0 {
			continue
		}
		xMin := line.Items[0].X
		yMin := line.Items[0].Y
		xMax := line.Items[0].X + line.Items[0].Width
		yMax := line.Items[0].Y + line.Items[0].Height
		for itemIndex := 1; itemIndex < len(line.Items); itemIndex++ {
			item := line.Items[itemIndex]
			itemXMax := item.X + item.Width
			itemYMax := item.Y + item.Height
			if item.X < xMin {
				xMin = item.X
			}
			if item.Y < yMin {
				yMin = item.Y
			}
			if itemXMax > xMax {
				xMax = itemXMax
			}
			if itemYMax > yMax {
				yMax = itemYMax
			}
		}
		out = append(out, map[string]interface{}{
			"line_index": index,
			"text":       line.Text,
			"bounds":     [4]float64{xMin, yMin, xMax, yMax},
			"page":       pageIndex + 1,
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// GetHighlightInRange returns the requested value.
func (d *Document) GetHighlightInRange(args ...interface{}) []interface{} {
	if len(args) == 0 {
		return nil
	}

	for _, value := range args {
		if points, ok := legacyFloatSliceFromAny(value); ok && len(points) >= 4 {
			quads := d.ToQuadrangleSelectionsList(points)
			if len(quads) == 0 {
				continue
			}
			out := make([]interface{}, 0, len(quads))
			for i := range quads {
				out = append(out, map[string]interface{}{
					"index":  i,
					"bounds": quads[i],
				})
			}
			return out
		}
	}

	pageIndex := d.legacyPageIndexFromArgs(args...)
	if pageIndex < 0 {
		return nil
	}

	highlightFromQuery := func(query string) []interface{} {
		matches, err := d.SearchTextInPage(pageIndex, query, TextSearchOptions{})
		if err != nil || len(matches) == 0 {
			return nil
		}
		out := make([]interface{}, 0, len(matches))
		for i := range matches {
			match := matches[i]
			out = append(out, map[string]interface{}{
				"index":     i,
				"text":      match.Text,
				"bounds":    match.Bounds,
				"pg_points": append([]float64(nil), match.PgPoints...),
				"page":      match.PageIndex + 1,
			})
		}
		return out
	}

	for i := range args {
		query, ok := args[i].(string)
		if !ok || strings.TrimSpace(query) == "" {
			continue
		}
		out := highlightFromQuery(strings.TrimSpace(query))
		if len(out) > 0 {
			return out
		}
	}

	start, end, ok := legacyRangeFromArgs(args...)
	if !ok {
		return nil
	}
	if end < start {
		start, end = end, start
	}
	if start == end {
		end++
	}

	layer, err := d.extractTextLayer(pageIndex)
	if err != nil {
		return nil
	}
	pageText := []rune(layer.Text())
	if len(pageText) == 0 || start >= len(pageText) {
		return nil
	}
	if start < 0 {
		start = 0
	}
	if end > len(pageText) {
		end = len(pageText)
	}
	if start >= end {
		return nil
	}

	spans := buildTextSearchItemSpans(layer.GetItems())
	bounds, pgPoints, hasGeometry := computeSearchMatchGeometry(start, end, spans)
	if !hasGeometry {
		return nil
	}

	return []interface{}{
		map[string]interface{}{
			"text":      string(pageText[start:end]),
			"bounds":    bounds,
			"pg_points": pgPoints,
			"page":      pageIndex + 1,
		},
	}
}

// GetImageBlockList returns the requested value.
func (d *Document) GetImageBlockList(pageNumber int) [][]float64 {
	pageIndex := pageNumber
	if resolved, ok := d.resolveLegacyPageIndex(pageNumber); ok {
		pageIndex = resolved
	}
	if pageIndex < 0 || d == nil || d.doc == nil {
		return nil
	}

	page, err := d.doc.GetPage(pageIndex)
	if err != nil || page == nil {
		return nil
	}

	resources, err := page.Resources()
	if err != nil || resources == nil {
		return nil
	}

	xObjectObj := resources.Get(entity.Name("XObject"))
	if xObjectObj == nil {
		return nil
	}
	xObjectDict, err := d.asDict(xObjectObj)
	if err != nil || xObjectDict == nil {
		return nil
	}

	pageBox := page.MediaBox()
	out := make([][]float64, 0)
	for _, key := range xObjectDict.Keys() {
		value := xObjectDict.Get(key)
		stream, streamErr := d.asStream(value)
		if streamErr != nil || stream == nil || stream.Dict() == nil {
			continue
		}
		subtype := strings.TrimPrefix(extractEntityNameOrString(stream.Dict().Get(entity.Name("Subtype"))), "/")
		if !strings.EqualFold(subtype, "Image") {
			continue
		}
		out = append(out, []float64{pageBox[0], pageBox[1], pageBox[2], pageBox[3]})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// GetLegacyThumbnailedBitmap returns the requested value.
func (d *Document) GetLegacyThumbnailedBitmap(args ...interface{}) interface{} {
	return d.renderLegacyBitmap(true, args...)
}

// GetMarkedText returns the requested value.
func (d *Document) GetMarkedText(value interface{}) []string {
	switch v := value.(type) {
	case nil:
		return nil
	case string:
		return legacySplitMarkedText(v)
	case []string:
		out := make([]string, 0, len(v))
		for i := range v {
			chunk := strings.TrimSpace(v[i])
			if chunk != "" {
				out = append(out, chunk)
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	case map[string]interface{}:
		pageIndex := d.legacyPageIndexFromAny(v["page"])
		if pageIndex < 0 {
			if pageValue, ok := legacyMapValueCI(v, "page_index", "page_no", "pageno"); ok {
				pageIndex = d.legacyPageIndexFromAny(pageValue)
			}
		}

		if queryValue, ok := legacyMapValueCI(v, "query", "text", "keyword"); ok {
			if query, queryOK := legacyStringFromAny(queryValue); queryOK && strings.TrimSpace(query) != "" && pageIndex >= 0 {
				matches, err := d.SearchTextInPage(pageIndex, strings.TrimSpace(query), TextSearchOptions{})
				if err == nil && len(matches) > 0 {
					out := make([]string, 0, len(matches))
					for i := range matches {
						if strings.TrimSpace(matches[i].Text) != "" {
							out = append(out, matches[i].Text)
						}
					}
					if len(out) > 0 {
						return out
					}
				}
			}
		}

		start, startOK := legacyMapValueCI(v, "start", "start_index")
		end, endOK := legacyMapValueCI(v, "end", "end_index")
		if startOK && endOK && pageIndex >= 0 {
			startInt, startIntOK := legacyIntFromAny(start)
			endInt, endIntOK := legacyIntFromAny(end)
			if startIntOK && endIntOK {
				if endInt < startInt {
					startInt, endInt = endInt, startInt
				}
				if text, err := d.TextRange(pageIndex, startInt, endInt); err == nil {
					return legacySplitMarkedText(text)
				}
			}
		}
	}

	return nil
}

// ToQuadrangleSelectionsList is an exported API.
func (d *Document) ToQuadrangleSelectionsList(args ...interface{}) [][]float64 {
	if len(args) == 0 {
		return nil
	}

	var points []float64
	for i := range args {
		if parsed, ok := legacyFloatSliceFromAny(args[i]); ok && len(parsed) >= 4 {
			points = parsed
			break
		}
	}
	if len(points) < 4 {
		return nil
	}

	quads := make([][]float64, 0)
	if len(points)%8 == 0 {
		for i := 0; i+7 < len(points); i += 8 {
			x1, y1 := points[i], points[i+1]
			x2, y2 := points[i+2], points[i+3]
			x3, y3 := points[i+4], points[i+5]
			x4, y4 := points[i+6], points[i+7]
			xMin := minFloat64(x1, x2, x3, x4)
			yMin := minFloat64(y1, y2, y3, y4)
			xMax := maxFloat64(x1, x2, x3, x4)
			yMax := maxFloat64(y1, y2, y3, y4)
			quads = append(quads, []float64{xMin, yMin, xMax, yMax})
		}
	}
	if len(quads) > 0 {
		return quads
	}

	if len(points)%4 != 0 {
		return nil
	}
	for i := 0; i+3 < len(points); i += 4 {
		x1, y1 := points[i], points[i+1]
		x2, y2 := points[i+2], points[i+3]
		xMin := x1
		if x2 < xMin {
			xMin = x2
		}
		yMin := y1
		if y2 < yMin {
			yMin = y2
		}
		xMax := x1
		if x2 > xMax {
			xMax = x2
		}
		yMax := y1
		if y2 > yMax {
			yMax = y2
		}
		quads = append(quads, []float64{xMin, yMin, xMax, yMax})
	}
	if len(quads) == 0 {
		return nil
	}
	return quads
}

func legacySplitMarkedText(value string) []string {
	lines := strings.Split(strings.ReplaceAll(value, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	for i := range lines {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
