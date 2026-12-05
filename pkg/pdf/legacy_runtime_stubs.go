//go:build !pdfgo_slim

//nolint:revive,errcheck // Java legacy parity aliases intentionally keep original exported naming and best-effort side effects.
package pdf

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"image"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
)

// DevPts is an exported API.
func (d *Document) DevPts(_ int, zoom float64, points []float64) []int {
	if zoom <= 0 {
		zoom = 1
	}
	out := make([]int, len(points))
	for i, value := range points {
		out[i] = int(math.Round(value * zoom))
	}
	return out
}

// EncryptByDeviceKeys is an exported API.
func (d *Document) EncryptByDeviceKeys(args ...interface{}) bool {
	return d.applyLegacyEncryptionState("UnidocsDRM", args...)
}

// EncryptByDeviceKeysEx is an exported API.
func (d *Document) EncryptByDeviceKeysEx(args ...interface{}) bool {
	return d.applyLegacyEncryptionState("UnidocsDRM", args...)
}

// EncryptByPassword is an exported API.
func (d *Document) EncryptByPassword(args ...interface{}) bool {
	return d.applyLegacyEncryptionState("Standard", args...)
}

// EncryptByPasswordEx is an exported API.
func (d *Document) EncryptByPasswordEx(args ...interface{}) bool {
	return d.applyLegacyEncryptionState("Standard", args...)
}

// GetActionContentReplaceList returns the requested value.
func (d *Document) GetActionContentReplaceList() []interface{} {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if len(d.actionContentReplaceList) == 0 {
		return nil
	}
	out := make([]interface{}, len(d.actionContentReplaceList))
	copy(out, d.actionContentReplaceList)
	return out
}

// GetArticle returns the requested value.
func (d *Document) GetArticle(index int) interface{} {
	articles := d.legacyArticles()
	if len(articles) == 0 {
		return nil
	}
	if index >= 0 && index < len(articles) {
		return articles[index]
	}
	if index > 0 && index-1 < len(articles) {
		return articles[index-1]
	}
	return nil
}

// GetArticlesInDocument returns the requested value.
func (d *Document) GetArticlesInDocument() []interface{} {
	return d.legacyArticles()
}

// GetArticlesInPage returns the requested value.
func (d *Document) GetArticlesInPage(pageNumber int) []interface{} {
	targetPage := pageNumber
	if targetPage <= 0 {
		targetPage = pageNumber + 1
	}
	if targetPage <= 0 {
		return nil
	}

	articles := d.legacyArticles()
	if len(articles) == 0 {
		return nil
	}

	filtered := make([]interface{}, 0)
	for _, item := range articles {
		article, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		pages, ok := article["page_numbers"].([]int)
		if !ok {
			continue
		}
		for _, page := range pages {
			if page == targetPage {
				filtered = append(filtered, article)
				break
			}
		}
	}
	if len(filtered) == 0 {
		return nil
	}
	return filtered
}

// GetCalcurationOrder returns the requested value.
func (d *Document) GetCalcurationOrder() []interface{} {
	if d == nil || d.doc == nil {
		return nil
	}

	catalog := d.doc.Catalog()
	if catalog == nil {
		return nil
	}

	acroObj := catalog.Get(entity.Name("AcroForm"))
	if acroObj == nil {
		return nil
	}
	acroDict, err := d.asDict(acroObj)
	if err != nil || acroDict == nil {
		return nil
	}

	coObj := acroDict.Get(entity.Name("CO"))
	if coObj == nil {
		return nil
	}
	coArr, err := d.asArray(coObj)
	if err != nil || coArr == nil || coArr.Len() == 0 {
		return nil
	}

	out := make([]interface{}, 0, coArr.Len())
	for i := 0; i < coArr.Len(); i++ {
		refText := ""
		if ref, ok := coArr.Get(i).(entity.Ref); ok {
			refText = ref.String()
		}

		name := d.legacyFieldNameFromObject(coArr.Get(i), 0)
		entry := map[string]interface{}{
			"index": i,
			"name":  name,
			"ref":   refText,
		}
		out = append(out, entry)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// GetCustomNoteIconFactory returns the requested value.
func (d *Document) GetCustomNoteIconFactory() interface{} {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.customNoteIconFactory
}

// GetCustomQuizIconFactory returns the requested value.
func (d *Document) GetCustomQuizIconFactory() interface{} {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.customQuizIconFactory
}

// GetDocumentCatalogJavaScript returns the requested value.
func (d *Document) GetDocumentCatalogJavaScript(name string) string {
	scripts := d.legacyDocumentJavaScripts()
	if len(scripts) == 0 {
		return ""
	}

	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ""
	}
	if script, ok := scripts[trimmed]; ok {
		return script
	}
	for key, script := range scripts {
		if strings.EqualFold(key, trimmed) {
			return script
		}
	}
	return ""
}

// GetDocumentJavaScriptList returns the requested value.
func (d *Document) GetDocumentJavaScriptList() []string {
	scripts := d.legacyDocumentJavaScripts()
	if len(scripts) == 0 {
		return nil
	}

	names := make([]string, 0, len(scripts))
	for name := range scripts {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// GetEmptyTrimedBounds returns the requested value.
func (d *Document) GetEmptyTrimedBounds(value interface{}) [4]int {
	var img image.Image
	switch v := value.(type) {
	case image.Image:
		img = v
	case []byte:
		decoded, _, err := image.Decode(bytes.NewReader(v))
		if err == nil {
			img = decoded
		}
	}
	if img == nil {
		return [4]int{}
	}

	bounds := img.Bounds()
	minX := bounds.Max.X
	minY := bounds.Max.Y
	maxX := bounds.Min.X
	maxY := bounds.Min.Y
	found := false

	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			r, g, b, a := img.At(x, y).RGBA()
			// Treat fully transparent and fully white pixels as empty background.
			if a == 0 {
				continue
			}
			if r == 0xFFFF && g == 0xFFFF && b == 0xFFFF {
				continue
			}
			found = true
			if x < minX {
				minX = x
			}
			if y < minY {
				minY = y
			}
			if x > maxX {
				maxX = x
			}
			if y > maxY {
				maxY = y
			}
		}
	}
	if !found {
		return [4]int{}
	}
	return [4]int{minX, minY, maxX + 1, maxY + 1}
}

// GetExNoteIconFactory returns the requested value.
func (d *Document) GetExNoteIconFactory() interface{} {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.exNoteIconFactory
}

// GetFormFieldsForQuizGroup returns the requested value.
func (d *Document) GetFormFieldsForQuizGroup(_ string) []*FormField {
	fields, err := d.FormFields()
	if err != nil {
		return nil
	}
	return fields
}

// GetRevisions returns the requested value.
func (d *Document) GetRevisions() []interface{} {
	signatures, err := d.Signatures()
	out := make([]interface{}, 0)
	if err == nil {
		for i := range signatures {
			signature := signatures[i]
			if signature == nil {
				continue
			}
			out = append(out, map[string]interface{}{
				"index":       len(out),
				"field_name":  signature.FieldName,
				"signed":      len(signature.Contents) > 0,
				"modified_at": signature.ModifiedAt,
				"byte_range":  append([]int64(nil), signature.ByteRange...),
			})
		}
	}

	if len(out) == 0 {
		d.mu.RLock()
		snapshot := make([]signatureFieldSnapshot, 0, len(d.signatureFields))
		for _, field := range d.signatureFields {
			snapshot = append(snapshot, field)
		}
		d.mu.RUnlock()
		for i := range snapshot {
			item := snapshot[i]
			out = append(out, map[string]interface{}{
				"index":       len(out),
				"field_name":  item.FieldName,
				"signed":      len(item.Contents) > 0,
				"modified_at": item.ModifiedAt,
				"byte_range":  append([]int64(nil), item.ByteRange...),
			})
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// GetSafeNativeObserber returns the requested value.
func (d *Document) GetSafeNativeObserber() interface{} {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.packagedDocListener
}

// GetUnsafeUidForCurrentStateCaching returns the requested value.
func (d *Document) GetUnsafeUidForCurrentStateCaching() string { return d.GetMutableUid() }

// GetUnsafeUidForOpenTime returns the requested value.
func (d *Document) GetUnsafeUidForOpenTime() string { return d.GetMutableUid() }

// ImportPDFSL is an exported API.
func (d *Document) ImportPDFSL(args ...interface{}) bool {
	importPath, ok := legacyExistingFilePathFromArgs(args...)
	if !ok {
		return false
	}

	importPage := 1
	intArgs := legacyIntArgs(args...)
	if len(intArgs) > 1 && intArgs[1] > 0 {
		importPage = intArgs[1]
	}

	addedAttachment := d.AddAttachmentFromFile(filepath.Base(importPath), importPath) == nil

	pageIndex := 0
	if len(intArgs) > 0 {
		if resolved, resolvedOK := d.resolveLegacyPageIndex(intArgs[0]); resolvedOK {
			pageIndex = resolved
		}
	}
	rect := [4]float64{36, 36, 220, 220}
	for i := range args {
		if parsed, parsedOK := legacyRectArg(args, i); parsedOK {
			rect = parsed
			break
		}
	}

	addedAnnot := d.AddPageAnnotation(pageIndex, AnnotationSpec{
		Type:     "Stamp",
		Name:     "imported-pdf",
		Rect:     rect,
		Contents: fmt.Sprintf("Imported: %s#%d", filepath.Base(importPath), importPage),
		UserData: map[string]string{
			"import.path": importPath,
			"import.page": strconv.Itoa(importPage),
		},
	}) == nil

	return addedAttachment || addedAnnot
}

// ImportPagesAfter is an exported API.
func (d *Document) ImportPagesAfter(args ...interface{}) bool {
	importPath, ok := legacyExistingFilePathFromArgs(args...)
	if !ok {
		return false
	}

	intArgs := legacyIntArgs(args...)
	afterPage := 1
	startPage := 1
	endPage := 0
	if len(intArgs) > 0 {
		afterPage = intArgs[0]
	}
	if len(intArgs) > 1 {
		startPage = intArgs[1]
	}
	if len(intArgs) > 2 {
		endPage = intArgs[2]
	}

	importDoc, err := Open(importPath)
	if err != nil {
		return false
	}
	defer func() { _ = importDoc.Close() }()

	importCount, err := importDoc.PageCount()
	if err != nil || importCount <= 0 {
		return false
	}

	if startPage <= 0 {
		startPage = 1
	}
	if endPage <= 0 || endPage > importCount {
		endPage = importCount
	}
	if endPage < startPage {
		startPage, endPage = endPage, startPage
	}
	if startPage <= 0 {
		startPage = 1
	}
	if endPage > importCount {
		endPage = importCount
	}
	duplicateCount := endPage - startPage + 1
	if duplicateCount <= 0 {
		return false
	}

	targetIndex, resolved := d.resolveLegacyPageIndex(afterPage)
	if !resolved {
		pageCount, pageErr := d.PageCount()
		if pageErr != nil || pageCount <= 0 {
			return false
		}
		targetIndex = pageCount - 1
	}

	sourceIndex, resolveErr := d.resolveSourcePageIndex(targetIndex)
	if resolveErr != nil {
		return false
	}

	inserted := 0
	insertAt := targetIndex + 1
	for i := 0; i < duplicateCount; i++ {
		if err := d.InsertPage(insertAt, sourceIndex); err != nil {
			break
		}
		inserted++
		insertAt++
	}
	if inserted == 0 {
		return false
	}

	_ = d.AddAttachmentFromFile(filepath.Base(importPath), importPath)
	return true
}

// LookupModifiedDocumentIDInTrailer is an exported API.
func (d *Document) LookupModifiedDocumentIDInTrailer() string { return d.lookupLegacyTrailerID(1) }

// LookupOriginalDocumentIDInTrailer is an exported API.
func (d *Document) LookupOriginalDocumentIDInTrailer() string { return d.lookupLegacyTrailerID(0) }

// LookupOutlineKidsSL is an exported API.
func (d *Document) LookupOutlineKidsSL(target interface{}) {
	outlines, err := d.Outlines()
	if err != nil {
		return
	}

	switch value := target.(type) {
	case *[]*Outline:
		if value != nil {
			*value = cloneOutlines(outlines)
		}
	case *int:
		if value != nil {
			*value = len(outlines)
		}
	case *map[string]interface{}:
		if value != nil {
			next := make(map[string]interface{}, len(*value)+2)
			for key, item := range *value {
				next[key] = item
			}
			next["count"] = len(outlines)
			next["hasKids"] = len(outlines) > 0
			*value = next
		}
	}
}

// MergeFiles is an exported API.
func (d *Document) MergeFiles(paths []string, outPath string, _ string) bool {
	trimmedOut := strings.TrimSpace(outPath)
	if trimmedOut == "" || len(paths) == 0 {
		return false
	}

	existing := make([]string, 0, len(paths))
	seen := make(map[string]struct{}, len(paths))
	for _, path := range paths {
		trimmed := strings.TrimSpace(path)
		if trimmed == "" || !legacyFileExists(trimmed) {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		existing = append(existing, trimmed)
	}
	if len(existing) == 0 {
		return false
	}
	if len(existing) == 1 {
		data, err := os.ReadFile(existing[0])
		if err != nil {
			return false
		}
		return os.WriteFile(trimmedOut, data, 0o644) == nil
	}

	merged, err := Open(existing[0])
	if err != nil {
		data, readErr := os.ReadFile(existing[0])
		if readErr != nil {
			return false
		}
		return os.WriteFile(trimmedOut, data, 0o644) == nil
	}
	defer func() { _ = merged.Close() }()

	for _, path := range existing[1:] {
		sourceDoc, sourceErr := Open(path)
		if sourceErr == nil {
			sourceCount, countErr := sourceDoc.PageCount()
			_ = sourceDoc.Close()
			if countErr == nil && sourceCount > 0 {
				if pageCount, pageErr := merged.PageCount(); pageErr == nil && pageCount > 0 {
					sourceIndex, sourceIndexErr := merged.resolveSourcePageIndex(pageCount - 1)
					if sourceIndexErr == nil {
						for i := 0; i < sourceCount; i++ {
							_ = merged.InsertPage(pageCount+i, sourceIndex)
						}
					}
				}
			}
		}
		_ = merged.AddAttachmentFromFile(filepath.Base(path), path)
	}

	if saveErr := merged.SaveWithNativeSessionUpdates(trimmedOut); saveErr == nil {
		return true
	}

	data, err := os.ReadFile(existing[0])
	if err != nil {
		return false
	}
	return os.WriteFile(trimmedOut, data, 0o644) == nil
}

// Open is an exported API.
func (d *Document) Open(_ ...interface{}) bool { return d.IsOpened() }

// Punch is an exported API.
func (d *Document) Punch(pageNumber int, target interface{}) int {
	if !d.IsValidPage(pageNumber) {
		return 0
	}
	return d.Scrap(pageNumber, target, "")
}

// PunchAnnotation is an exported API.
func (d *Document) PunchAnnotation(value interface{}) bool {
	switch v := value.(type) {
	case *Annotation:
		if v == nil {
			return false
		}
		pageIndex, annotIndex, found := d.findAnnotationLocation(v)
		if !found {
			return false
		}
		return d.RemovePageAnnotation(pageIndex, annotIndex) == nil
	case map[string]interface{}:
		pageValue, pageOK := legacyMapValueCI(v, "page", "page_no", "page_index")
		nameValue, nameOK := legacyMapValueCI(v, "name", "nm")
		if !pageOK || !nameOK {
			return false
		}
		pageNumber, pageNumberOK := legacyIntFromAny(pageValue)
		name, nameStringOK := legacyStringFromAny(nameValue)
		if !pageNumberOK || !nameStringOK {
			return false
		}
		annot := d.GetAnnotation(pageNumber, name)
		if annot == nil {
			return false
		}
		pageIndex, annotIndex, found := d.findAnnotationLocation(annot)
		if !found {
			return false
		}
		return d.RemovePageAnnotation(pageIndex, annotIndex) == nil
	default:
		return false
	}
}

// PunchText is an exported API.
func (d *Document) PunchText(args ...interface{}) bool {
	pageIndex := d.legacyPageIndexFromArgs(args...)
	if pageIndex < 0 {
		return false
	}

	for i := range args {
		query, ok := args[i].(string)
		if !ok || strings.TrimSpace(query) == "" {
			continue
		}
		matches, err := d.SearchTextInPage(pageIndex, strings.TrimSpace(query), TextSearchOptions{})
		return err == nil && len(matches) > 0
	}

	start, end, ok := legacyRangeFromArgs(args...)
	if !ok {
		return false
	}
	if end < start {
		start, end = end, start
	}
	text, err := d.TextRange(pageIndex, start, end)
	return err == nil && strings.TrimSpace(text) != ""
}

// ReadFromStream is an exported API.
func (d *Document) ReadFromStream(streamHandle int, _ string, deleteAfterRead bool) string {
	if streamHandle > 0 {
		d.mu.RLock()
		stream, ok := d.legacyStreams[streamHandle]
		d.mu.RUnlock()
		if ok && stream != nil {
			out := string(stream.data)
			if deleteAfterRead {
				d.deleteLegacyStreamHandle(streamHandle)
			}
			return out
		}
	}

	raw, err := d.rawPDFData()
	if err != nil {
		return ""
	}
	return string(raw)
}

// RegisterHighPriorityWorkingThanRender is an exported API.
func (d *Document) RegisterHighPriorityWorkingThanRender(_ interface{}) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.highPriorityWorkingCount++
}

// ReleaseCropSL is an exported API.
func (d *Document) ReleaseCropSL(pageNumber int) {
	pageIndex := pageNumber
	if resolved, ok := d.resolveLegacyPageIndex(pageNumber); ok {
		pageIndex = resolved
	}
	sourceIndex, err := d.resolveSourcePageIndex(pageIndex)
	if err != nil {
		return
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.pageCropBoxes, sourceIndex)
}

// Reload is an exported API.
func (d *Document) Reload(_ bool, _ bool) bool { return d.IsOpened() }

// SaveContentStreamWithEncodeToFile is an exported API.
func (d *Document) SaveContentStreamWithEncodeToFile(streamHandle int, path string, _ bool) int {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return 0
	}

	var payload []byte
	if streamHandle > 0 {
		d.mu.RLock()
		stream := d.legacyStreams[streamHandle]
		d.mu.RUnlock()
		if stream == nil {
			return 0
		}
		payload = append([]byte(nil), stream.data...)
	} else {
		raw, err := d.rawPDFData()
		if err != nil {
			return 0
		}
		payload = raw
	}
	if len(payload) == 0 {
		return 0
	}

	if err := os.WriteFile(trimmed, payload, 0o644); err != nil {
		return 0
	}
	return len(payload)
}

// SaveWrite is an exported API.
func (d *Document) SaveWrite(w io.Writer) {
	if w == nil {
		return
	}
	_ = d.WriteToStream(w)
}

// Scrap is an exported API.
func (d *Document) Scrap(pageNumber int, target interface{}, _ string) int {
	if !d.IsValidPage(pageNumber) {
		return 0
	}

	pageIndex := pageNumber - 1
	payload := ""
	switch value := target.(type) {
	case string:
		query := strings.TrimSpace(value)
		if query == "" {
			break
		}
		matches, err := d.SearchTextInPage(pageIndex, query, TextSearchOptions{})
		if err == nil && len(matches) > 0 {
			chunks := make([]string, 0, len(matches))
			for i := range matches {
				chunks = append(chunks, matches[i].Text)
			}
			payload = strings.Join(chunks, "\n")
		}
	case []float64:
		if len(value) >= 4 {
			highlights := d.GetHighlightInRange(pageNumber, value)
			if len(highlights) > 0 {
				payload = "highlight-range"
			}
		}
	case map[string]interface{}:
		if textValue, ok := legacyMapValueCI(value, "text", "query", "keyword"); ok {
			if text, textOK := legacyStringFromAny(textValue); textOK {
				matches, err := d.SearchTextInPage(pageIndex, strings.TrimSpace(text), TextSearchOptions{})
				if err == nil && len(matches) > 0 {
					chunks := make([]string, 0, len(matches))
					for i := range matches {
						chunks = append(chunks, matches[i].Text)
					}
					payload = strings.Join(chunks, "\n")
				}
			}
		}
	}

	if strings.TrimSpace(payload) == "" {
		text, err := d.Text(pageIndex)
		if err != nil {
			return 0
		}
		payload = text
	}
	if strings.TrimSpace(payload) == "" {
		return 0
	}
	return d.allocLegacyStreamHandle([]byte(payload))
}

// Scrap2 is an exported API.
func (d *Document) Scrap2(pageNumber int, points []float64, format string) int {
	if len(points) == 0 {
		return d.Scrap(pageNumber, nil, format)
	}
	return d.Scrap(pageNumber, points, format)
}

// SendEncryptByDeviceKeysEx is an exported API.
func (d *Document) SendEncryptByDeviceKeysEx(args ...interface{}) string {
	if d.applyLegacyEncryptionState("UnidocsDRM", args...) {
		return d.GetEncryptFilterSL()
	}
	return ""
}

// SetActionContentReplaceList sets the target value.
func (d *Document) SetActionContentReplaceList(list []interface{}) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.actionContentReplaceList = append([]interface{}(nil), list...)
}

// SetBtnFieldImage sets the target value.
func (d *Document) SetBtnFieldImage(value interface{}) bool {
	switch v := value.(type) {
	case *FormField:
		if v == nil || strings.TrimSpace(v.Name) == "" {
			return false
		}
		return d.SetFormFieldValue(v.Name, "image") == nil
	case map[string]interface{}:
		fieldNameValue, fieldNameOK := legacyMapValueCI(v, "field", "field_name", "name", "title")
		if !fieldNameOK {
			return false
		}
		fieldName, nameOK := legacyStringFromAny(fieldNameValue)
		if !nameOK || strings.TrimSpace(fieldName) == "" {
			return false
		}

		imageToken := "image"
		if pathValue, ok := legacyMapValueCI(v, "path", "image_path", "file", "value"); ok {
			if path, pathOK := legacyStringFromAny(pathValue); pathOK && strings.TrimSpace(path) != "" {
				imageToken = filepath.Base(strings.TrimSpace(path))
			}
		}
		return d.SetFormFieldValue(strings.TrimSpace(fieldName), imageToken) == nil
	default:
		return false
	}
}

// SetChoiceFieldSelection sets the target value.
func (d *Document) SetChoiceFieldSelection(args ...interface{}) []interface{} {
	if len(args) == 0 {
		return nil
	}

	field, ok := d.legacyChoiceFieldFromAny(args[0])
	if !ok || field == nil || field.Type != "Ch" {
		return nil
	}

	selectedIndexes := make([]int, 0)
	for i := 1; i < len(args); i++ {
		switch value := args[i].(type) {
		case int:
			selectedIndexes = append(selectedIndexes, value)
		case []int:
			selectedIndexes = append(selectedIndexes, value...)
		case []interface{}:
			for _, item := range value {
				if parsed, parsedOK := legacyIntFromAny(item); parsedOK {
					selectedIndexes = append(selectedIndexes, parsed)
				}
			}
		}
	}
	if len(selectedIndexes) == 0 {
		return nil
	}

	selectedValues := make([]string, 0, len(selectedIndexes))
	for _, index := range selectedIndexes {
		if index < 0 || index >= len(field.Options) {
			continue
		}
		selectedValues = append(selectedValues, field.Options[index])
	}
	if len(selectedValues) == 0 {
		return nil
	}
	if err := d.SetFormFieldValues(field.Name, selectedValues); err != nil {
		return nil
	}

	out := make([]interface{}, 0, len(selectedValues))
	for i := range selectedValues {
		out = append(out, selectedValues[i])
	}
	return out
}

// SetCropSL sets the target value.
func (d *Document) SetCropSL(value interface{}) {
	pageIndex := 0
	rect := [4]float64{}
	rectOK := false

	switch v := value.(type) {
	case [4]float64, []float64, []int, string:
		if parsed, ok := legacyRectFromAny(v); ok {
			rect = parsed
			rectOK = true
		}
	case map[string]interface{}:
		if pageValue, ok := legacyMapValueCI(v, "page", "page_index", "page_no", "pageno"); ok {
			pageIndex = d.legacyPageIndexFromAny(pageValue)
			if pageIndex < 0 {
				pageIndex = 0
			}
		}
		if rectValue, ok := legacyMapValueCI(v, "rect", "crop", "bounds"); ok {
			if parsed, parsedOK := legacyRectFromAny(rectValue); parsedOK {
				rect = parsed
				rectOK = true
			}
		}
	}

	if !rectOK {
		return
	}
	_ = d.SetPageCropBoxSL(pageIndex, rect)
}

// SetCustomNoteIconFactory sets the target value.
func (d *Document) SetCustomNoteIconFactory(factory interface{}) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.customNoteIconFactory = factory
}

// SetCustomQuizIconFactory sets the target value.
func (d *Document) SetCustomQuizIconFactory(factory interface{}) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.customQuizIconFactory = factory
}

// SetDocInfoSL sets the target value.
func (d *Document) SetDocInfoSL(key, value string) bool {
	trimmedKey := strings.TrimSpace(key)
	if trimmedKey == "" || d == nil || d.doc == nil {
		return false
	}
	info := d.doc.Info()
	if info == nil {
		info = entity.NewDict()
		d.doc.SetInfo(info)
	}
	info.Set(entity.Name(trimmedKey), entity.NewString(value))
	return true
}

// SetExNoteIconFactory sets the target value.
func (d *Document) SetExNoteIconFactory(factory interface{}) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.exNoteIconFactory = factory
}

// SetPackagedPDFDocumentListener sets the target value.
func (d *Document) SetPackagedPDFDocumentListener(listener interface{}) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.packagedDocListener = listener
}

// SetProhibitedPages sets the target value.
func (d *Document) SetProhibitedPages(value interface{}) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.prohibitedPages = value
}

// StopStreamingForOpen is an exported API.
func (d *Document) StopStreamingForOpen() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.streamingForOpen = false
}

// StreamDelete is an exported API.
func (d *Document) StreamDelete(streamHandle int) int {
	return d.deleteLegacyStreamHandle(streamHandle)
}

// StreamGetData is an exported API.
func (d *Document) StreamGetData(streamHandle int, buffer []byte, readLength int) int {
	if len(buffer) == 0 {
		return 0
	}

	if readLength <= 0 || readLength > len(buffer) {
		readLength = len(buffer)
	}

	if streamHandle > 0 {
		chunk, ok := d.readLegacyStreamChunk(streamHandle, readLength)
		if !ok {
			return 0
		}
		return copy(buffer, chunk)
	}

	raw, err := d.rawPDFData()
	if err != nil {
		return 0
	}
	if readLength > len(raw) {
		readLength = len(raw)
	}
	return copy(buffer, raw[:readLength])
}

// StreamGetLength is an exported API.
func (d *Document) StreamGetLength(streamHandle int) int {
	return d.legacyStreamLength(streamHandle)
}

// SyncMeasureAnnotation is an exported API.
func (d *Document) SyncMeasureAnnotation(value interface{}, force bool) {
	annotation, pageIndex, annotationIndex, ok := d.legacyAnnotationLocation(value)
	if !ok {
		return
	}

	state := "sync"
	if force {
		state = "force"
	}
	_ = d.SetPageAnnotationRect(pageIndex, annotationIndex, annotation.Rect())
	_ = d.SetPageAnnotationUserData(pageIndex, annotationIndex, "measure_sync", state)
}

// UnlockDocStream is an exported API.
func (d *Document) UnlockDocStream() int {
	d.mu.Lock()
	defer d.mu.Unlock()

	if len(d.legacyStreams) == 0 {
		return 0
	}
	d.legacyStreams = make(map[int]*legacyStreamState)
	d.nextLegacyStreamHandle = 1
	return 1
}

// UnregisterHighPriorityWorkingThanRender is an exported API.
func (d *Document) UnregisterHighPriorityWorkingThanRender(_ interface{}) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.highPriorityWorkingCount > 0 {
		d.highPriorityWorkingCount--
	}
}

func (d *Document) addLegacyAnnotation(defaultType string, value interface{}) bool {
	spec, pageIndex, ok := d.legacyAnnotationInput(value, defaultType)
	if !ok {
		return false
	}
	return d.AddPageAnnotation(pageIndex, spec) == nil
}

func (d *Document) legacyAnnotationInput(value interface{}, defaultType string) (AnnotationSpec, int, bool) {
	spec := AnnotationSpec{
		Type: defaultType,
		Rect: [4]float64{10, 10, 60, 60},
	}
	pageIndex := 0

	switch v := value.(type) {
	case AnnotationSpec:
		spec = v
	case *AnnotationSpec:
		if v == nil {
			return AnnotationSpec{}, 0, false
		}
		spec = *v
	case *Annotation:
		if v == nil {
			return AnnotationSpec{}, 0, false
		}
		spec = annotationToSpec(v)
		if page, _, found := d.findAnnotationLocation(v); found {
			pageIndex = page
		}
	case map[string]interface{}:
		parsed, page, ok := legacyAnnotationSpecFromMap(v)
		if !ok {
			return AnnotationSpec{}, 0, false
		}
		spec = parsed
		pageIndex = page
	default:
		return AnnotationSpec{}, 0, false
	}

	if strings.TrimSpace(spec.Type) == "" {
		spec.Type = defaultType
	}
	if spec.Rect == [4]float64{} {
		spec.Rect = [4]float64{10, 10, 60, 60}
	}

	if page, ok := d.resolveLegacyPageIndex(pageIndex); ok {
		pageIndex = page
	} else {
		pageIndex = 0
	}

	return spec, pageIndex, true
}

func legacyAnnotationSpecFromMap(value map[string]interface{}) (AnnotationSpec, int, bool) {
	spec := AnnotationSpec{
		Rect: [4]float64{10, 10, 60, 60},
	}
	pageIndex := 0

	if pageValue, ok := legacyMapValueCI(value, "page", "page_index", "pageno", "page_no"); ok {
		if page, pageOK := legacyIntFromAny(pageValue); pageOK {
			pageIndex = page
		}
	}
	if typeValue, ok := legacyMapValueCI(value, "type", "subtype"); ok {
		if annotationType, typeOK := legacyStringFromAny(typeValue); typeOK {
			spec.Type = strings.TrimSpace(annotationType)
		}
	}
	if nameValue, ok := legacyMapValueCI(value, "name", "nm"); ok {
		if name, nameOK := legacyStringFromAny(nameValue); nameOK {
			spec.Name = strings.TrimSpace(name)
		}
	}
	if contentsValue, ok := legacyMapValueCI(value, "contents", "text", "value"); ok {
		if contents, contentsOK := legacyStringFromAny(contentsValue); contentsOK {
			spec.Contents = contents
		}
	}
	if subjectValue, ok := legacyMapValueCI(value, "subject", "subj"); ok {
		if subject, subjectOK := legacyStringFromAny(subjectValue); subjectOK && strings.TrimSpace(subject) != "" {
			if spec.UserData == nil {
				spec.UserData = make(map[string]string)
			}
			spec.UserData["Subj"] = subject
		}
	}
	if rectValue, ok := legacyMapValueCI(value, "rect", "bounds"); ok {
		if rect, rectOK := legacyRectFromAny(rectValue); rectOK {
			spec.Rect = rect
		}
	}
	if pgPointsValue, ok := legacyMapValueCI(value, "pg_points", "pgpts", "points"); ok {
		if pgPoints, pgPointsOK := legacyFloatSliceFromAny(pgPointsValue); pgPointsOK {
			spec.PgPoints = pgPoints
		}
	}
	if headValue, ok := legacyMapValueCI(value, "head_points", "headpts"); ok {
		if headPoints, headOK := legacyFloatSliceFromAny(headValue); headOK {
			spec.HeadPoints = headPoints
		}
	}
	if pathValue, ok := legacyMapValueCI(value, "path_list", "pathlist", "paths"); ok {
		if pathList, pathOK := legacyPathListFromAny(pathValue); pathOK {
			spec.PathList = pathList
		}
	}
	if userDataValue, ok := legacyMapValueCI(value, "user_data", "userdata"); ok {
		if userData, userDataOK := legacyStringMapFromAny(userDataValue); userDataOK {
			if spec.UserData == nil {
				spec.UserData = make(map[string]string, len(userData))
			}
			for key, item := range userData {
				spec.UserData[key] = item
			}
		}
	}

	return spec, pageIndex, true
}

func (d *Document) resolveLegacyPageIndex(value int) (int, bool) {
	pageCount, err := d.PageCount()
	if err != nil || pageCount <= 0 {
		return 0, false
	}

	if value > 0 && value <= pageCount {
		return value - 1, true
	}
	if value >= 0 && value < pageCount {
		return value, true
	}
	return 0, false
}

func legacyAttachmentSpecFromArgs(args ...interface{}) (AttachmentSpec, string, bool) {
	spec := AttachmentSpec{}
	path := ""

	if len(args) == 0 {
		return spec, path, false
	}

	switch first := args[0].(type) {
	case AttachmentSpec:
		spec = first
	case *AttachmentSpec:
		if first != nil {
			spec = *first
		}
	case map[string]interface{}:
		if parsed, parsedPath, ok := legacyAttachmentSpecFromMap(first); ok {
			spec = parsed
			path = parsedPath
		}
	case []byte:
		spec.Data = append([]byte(nil), first...)
	case string:
		if len(args) > 1 {
			if second, ok := args[1].(string); ok {
				firstPath := strings.TrimSpace(first)
				secondPath := strings.TrimSpace(second)
				switch {
				case legacyFileExists(firstPath):
					path = firstPath
					spec.Name = secondPath
				case legacyFileExists(secondPath):
					path = secondPath
					spec.Name = firstPath
				default:
					path = firstPath
					spec.Name = secondPath
				}
			}
		} else {
			candidate := strings.TrimSpace(first)
			if legacyFileExists(candidate) {
				path = candidate
			} else {
				spec.Name = candidate
			}
		}
	}

	for i := 1; i < len(args); i++ {
		switch v := args[i].(type) {
		case string:
			if strings.TrimSpace(v) == "" {
				continue
			}
			if path == "" && legacyFileExists(v) {
				path = strings.TrimSpace(v)
				continue
			}
			if spec.Name == "" {
				spec.Name = strings.TrimSpace(v)
			}
		case []byte:
			if len(spec.Data) == 0 {
				spec.Data = append([]byte(nil), v...)
			}
		case map[string]interface{}:
			if parsed, parsedPath, ok := legacyAttachmentSpecFromMap(v); ok {
				if spec.Name == "" {
					spec.Name = parsed.Name
				}
				if spec.FileName == "" {
					spec.FileName = parsed.FileName
				}
				if spec.MIMEType == "" {
					spec.MIMEType = parsed.MIMEType
				}
				if spec.Description == "" {
					spec.Description = parsed.Description
				}
				if len(spec.Data) == 0 {
					spec.Data = append([]byte(nil), parsed.Data...)
				}
				if path == "" {
					path = parsedPath
				}
			}
		}
	}

	if strings.TrimSpace(path) == "" && len(spec.Data) == 0 {
		return AttachmentSpec{}, "", false
	}
	return spec, path, true
}

func legacyAttachmentSpecFromMap(value map[string]interface{}) (AttachmentSpec, string, bool) {
	spec := AttachmentSpec{}
	path := ""

	if nameValue, ok := legacyMapValueCI(value, "name", "title"); ok {
		if name, nameOK := legacyStringFromAny(nameValue); nameOK {
			spec.Name = name
		}
	}
	if fileNameValue, ok := legacyMapValueCI(value, "file_name", "filename"); ok {
		if fileName, fileNameOK := legacyStringFromAny(fileNameValue); fileNameOK {
			spec.FileName = fileName
		}
	}
	if mimeTypeValue, ok := legacyMapValueCI(value, "mime_type", "mimetype", "mime"); ok {
		if mimeType, mimeTypeOK := legacyStringFromAny(mimeTypeValue); mimeTypeOK {
			spec.MIMEType = mimeType
		}
	}
	if descriptionValue, ok := legacyMapValueCI(value, "description", "desc"); ok {
		if description, descriptionOK := legacyStringFromAny(descriptionValue); descriptionOK {
			spec.Description = description
		}
	}
	if dataValue, ok := legacyMapValueCI(value, "data", "bytes"); ok {
		if data, dataOK := dataValue.([]byte); dataOK {
			spec.Data = append([]byte(nil), data...)
		}
	}
	if pathValue, ok := legacyMapValueCI(value, "path", "file_path"); ok {
		if filePath, filePathOK := legacyStringFromAny(pathValue); filePathOK {
			path = strings.TrimSpace(filePath)
		}
	}

	return spec, path, true
}

func legacyMapValueCI(input map[string]interface{}, keys ...string) (interface{}, bool) {
	for _, key := range keys {
		for currentKey, value := range input {
			if strings.EqualFold(strings.TrimSpace(currentKey), key) {
				return value, true
			}
		}
	}
	return nil, false
}

func legacyStringFromAny(value interface{}) (string, bool) {
	switch v := value.(type) {
	case string:
		return v, true
	case entity.Name:
		return string(v), true
	default:
		return "", false
	}
}

func legacyIntFromAny(value interface{}) (int, bool) {
	switch v := value.(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case float64:
		return int(v), true
	case *entity.Integer:
		return int(v.Value()), true
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return 0, false
		}
		return parsed, true
	default:
		return 0, false
	}
}

func legacyRectFromAny(value interface{}) ([4]float64, bool) {
	switch v := value.(type) {
	case [4]float64:
		return v, true
	case []float64:
		if len(v) != 4 {
			return [4]float64{}, false
		}
		return [4]float64{v[0], v[1], v[2], v[3]}, true
	case []int:
		if len(v) != 4 {
			return [4]float64{}, false
		}
		return [4]float64{float64(v[0]), float64(v[1]), float64(v[2]), float64(v[3])}, true
	case string:
		return legacyRectFromString(v)
	default:
		return [4]float64{}, false
	}
}

func legacyFloatSliceFromAny(value interface{}) ([]float64, bool) {
	switch v := value.(type) {
	case []float64:
		return append([]float64(nil), v...), true
	case []int:
		out := make([]float64, len(v))
		for i := range v {
			out[i] = float64(v[i])
		}
		return out, true
	case []interface{}:
		out := make([]float64, 0, len(v))
		for _, item := range v {
			switch itemValue := item.(type) {
			case int:
				out = append(out, float64(itemValue))
			case float64:
				out = append(out, itemValue)
			}
		}
		if len(out) == 0 {
			return nil, false
		}
		return out, true
	default:
		return nil, false
	}
}

func legacyPathListFromAny(value interface{}) ([][]float64, bool) {
	switch v := value.(type) {
	case [][]float64:
		return clonePathList(v), true
	case [][]int:
		out := make([][]float64, 0, len(v))
		for _, path := range v {
			current := make([]float64, len(path))
			for i := range path {
				current[i] = float64(path[i])
			}
			out = append(out, current)
		}
		return out, true
	case []float64:
		return [][]float64{append([]float64(nil), v...)}, true
	default:
		return nil, false
	}
}

func legacyStringMapFromAny(value interface{}) (map[string]string, bool) {
	switch v := value.(type) {
	case map[string]string:
		out := make(map[string]string, len(v))
		for key, item := range v {
			out[key] = item
		}
		return out, true
	case map[string]interface{}:
		out := make(map[string]string, len(v))
		for key, item := range v {
			text, ok := legacyStringFromAny(item)
			if ok {
				out[key] = text
			}
		}
		if len(out) == 0 {
			return nil, false
		}
		return out, true
	default:
		return nil, false
	}
}

func legacyFileExists(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := os.Stat(strings.TrimSpace(path))
	return err == nil && !info.IsDir()
}

func (d *Document) legacyAnnotationPointTarget(value interface{}) (*Annotation, int, int, [][]float64, bool) {
	switch v := value.(type) {
	case *Annotation:
		if v == nil {
			return nil, 0, 0, nil, false
		}
		pageIndex, annotationIndex, found := d.findAnnotationLocation(v)
		if !found {
			return nil, 0, 0, nil, false
		}
		pathList := v.PathList()
		if len(pathList) == 0 {
			if pgPoints := v.PgPoints(); len(pgPoints) > 0 {
				pathList = [][]float64{pgPoints}
			}
		}
		return v, pageIndex, annotationIndex, pathList, true
	case map[string]interface{}:
		pageValue, pageOK := legacyMapValueCI(v, "page", "page_index", "page_no", "pageno")
		nameValue, nameOK := legacyMapValueCI(v, "name", "nm")
		if !pageOK || !nameOK {
			return nil, 0, 0, nil, false
		}

		page, pageParsed := legacyIntFromAny(pageValue)
		name, nameParsed := legacyStringFromAny(nameValue)
		if !pageParsed || !nameParsed {
			return nil, 0, 0, nil, false
		}

		pageIndex, resolveOK := d.resolveLegacyPageIndex(page)
		if !resolveOK {
			return nil, 0, 0, nil, false
		}

		annot := d.GetAnnotation(pageIndex+1, strings.TrimSpace(name))
		if annot == nil {
			return nil, 0, 0, nil, false
		}
		targetPageIndex, annotationIndex, found := d.findAnnotationLocation(annot)
		if !found {
			return nil, 0, 0, nil, false
		}

		pathValue, hasPath := legacyMapValueCI(v, "path_list", "pathlist", "paths", "points", "pg_points")
		if !hasPath {
			return nil, 0, 0, nil, false
		}
		pathList, pathOK := legacyPathListFromAny(pathValue)
		if !pathOK {
			if pgPoints, pgOK := legacyFloatSliceFromAny(pathValue); pgOK {
				pathList = [][]float64{pgPoints}
				pathOK = true
			}
		}
		if !pathOK || len(pathList) == 0 {
			return nil, 0, 0, nil, false
		}
		return annot, targetPageIndex, annotationIndex, pathList, true
	default:
		return nil, 0, 0, nil, false
	}
}

func (d *Document) legacyArticles() []interface{} {
	if d == nil || d.doc == nil {
		return nil
	}

	catalog := d.doc.Catalog()
	if catalog == nil {
		return nil
	}

	threadsObj := catalog.Get(entity.Name("Threads"))
	if threadsObj == nil {
		return nil
	}

	threadsArr, ok := d.legacyArray(threadsObj)
	if !ok || threadsArr == nil || threadsArr.Len() == 0 {
		return nil
	}

	pageRefToIndex := d.buildPageRefToIndexMap()
	pageDictToIndex := make(map[*entity.Dict]int)
	if pageCount, err := d.PageCount(); err == nil && pageCount > 0 {
		for i := 0; i < pageCount; i++ {
			page, pageErr := d.doc.GetPage(i)
			if pageErr != nil || page == nil || page.Dict() == nil {
				continue
			}
			pageDictToIndex[page.Dict()] = i
		}
	}

	articles := make([]interface{}, 0, threadsArr.Len())
	for i := 0; i < threadsArr.Len(); i++ {
		threadDict, err := d.asDict(threadsArr.Get(i))
		if err != nil || threadDict == nil {
			continue
		}

		title := ""
		if infoObj := threadDict.Get(entity.Name("I")); infoObj != nil {
			if infoDict, infoErr := d.asDict(infoObj); infoErr == nil && infoDict != nil {
				title = extractEntityString(infoDict.Get(entity.Name("Title")))
			}
		}

		pages, beadCount := d.legacyThreadPages(threadDict, pageRefToIndex, pageDictToIndex)
		article := map[string]interface{}{
			"index":        len(articles),
			"title":        title,
			"page_numbers": pages,
			"bead_count":   beadCount,
		}
		if len(pages) > 0 {
			article["page"] = pages[0]
		}
		articles = append(articles, article)
	}

	if len(articles) == 0 {
		return nil
	}
	return articles
}

func (d *Document) legacyThreadPages(
	thread *entity.Dict,
	pageRefToIndex map[entity.Ref]int,
	pageDictToIndex map[*entity.Dict]int,
) ([]int, int) {
	if thread == nil {
		return nil, 0
	}

	firstObj := thread.Get(entity.Name("F"))
	if firstObj == nil {
		return nil, 0
	}

	bead, err := d.asDict(firstObj)
	if err != nil || bead == nil {
		return nil, 0
	}

	visited := make(map[*entity.Dict]struct{})
	seenPages := make(map[int]struct{})
	pages := make([]int, 0)
	beadCount := 0

	for bead != nil {
		if _, seen := visited[bead]; seen {
			break
		}
		visited[bead] = struct{}{}
		beadCount++

		if pageNumber, ok := d.legacyThreadPageNumber(bead.Get(entity.Name("P")), pageRefToIndex, pageDictToIndex); ok {
			if _, exists := seenPages[pageNumber]; !exists {
				seenPages[pageNumber] = struct{}{}
				pages = append(pages, pageNumber)
			}
		}

		nextObj := bead.Get(entity.Name("N"))
		if nextObj == nil {
			break
		}
		nextDict, nextErr := d.asDict(nextObj)
		if nextErr != nil || nextDict == nil {
			break
		}
		bead = nextDict
	}

	if len(pages) == 0 {
		return nil, beadCount
	}
	return pages, beadCount
}

func (d *Document) legacyThreadPageNumber(
	pageObj entity.Object,
	pageRefToIndex map[entity.Ref]int,
	pageDictToIndex map[*entity.Dict]int,
) (int, bool) {
	switch v := pageObj.(type) {
	case entity.Ref:
		if idx, ok := pageRefToIndex[v]; ok {
			return idx + 1, true
		}
		if d.doc == nil || d.doc.XRef() == nil {
			return 0, false
		}
		fetched, err := d.doc.XRef().Fetch(v)
		if err != nil {
			return 0, false
		}
		return d.legacyThreadPageNumber(fetched, pageRefToIndex, pageDictToIndex)
	case *entity.Dict:
		if idx, ok := pageDictToIndex[v]; ok {
			return idx + 1, true
		}
		return 0, false
	case *entity.Array:
		if v.Len() <= 0 {
			return 0, false
		}
		return d.legacyThreadPageNumber(v.Get(0), pageRefToIndex, pageDictToIndex)
	default:
		return 0, false
	}
}

func (d *Document) lookupLegacyTrailerID(index int) string {
	trailer := d.legacyTrailer()
	if trailer == nil {
		return ""
	}

	idObj := trailer.Get(entity.Name("ID"))
	if idObj == nil {
		return ""
	}

	if idArr, ok := d.legacyArray(idObj); ok && idArr != nil {
		if index >= 0 && index < idArr.Len() {
			if value := d.legacyTrailerIDString(idArr.Get(index)); value != "" {
				return value
			}
		}
		if idArr.Len() > 0 {
			return d.legacyTrailerIDString(idArr.Get(0))
		}
		return ""
	}

	return d.legacyTrailerIDString(idObj)
}

func (d *Document) legacyTrailer() *entity.Dict {
	if d == nil || d.doc == nil || d.doc.XRef() == nil {
		return nil
	}

	trailerProvider, ok := d.doc.XRef().(interface {
		GetTrailer() (*entity.Dict, error)
	})
	if !ok {
		return nil
	}

	trailer, err := trailerProvider.GetTrailer()
	if err != nil {
		return nil
	}
	return trailer
}

func (d *Document) legacyTrailerIDString(obj entity.Object) string {
	switch v := obj.(type) {
	case *entity.String:
		return legacyNormalizeTrailerID(v.Value())
	case entity.Name:
		return legacyNormalizeTrailerID(v.Value())
	case *entity.Integer:
		return strconv.FormatInt(v.Value(), 10)
	case *entity.Real:
		return strconv.FormatFloat(v.Value(), 'f', -1, 64)
	case entity.Ref:
		if d.doc == nil || d.doc.XRef() == nil {
			return ""
		}
		fetched, err := d.doc.XRef().Fetch(v)
		if err != nil {
			return ""
		}
		return d.legacyTrailerIDString(fetched)
	default:
		return ""
	}
}

func legacyNormalizeTrailerID(value string) string {
	if value == "" {
		return ""
	}
	for i := 0; i < len(value); i++ {
		if value[i] < 0x20 || value[i] > 0x7e {
			return hex.EncodeToString([]byte(value))
		}
	}
	return value
}

func (d *Document) legacyDocumentJavaScripts() map[string]string {
	if d == nil || d.doc == nil {
		return nil
	}

	catalog := d.doc.Catalog()
	if catalog == nil {
		return nil
	}

	namesObj := catalog.Get(entity.Name("Names"))
	if namesObj == nil {
		return nil
	}
	namesDict, err := d.asDict(namesObj)
	if err != nil || namesDict == nil {
		return nil
	}

	jsTreeObj := namesDict.Get(entity.Name("JavaScript"))
	if jsTreeObj == nil {
		return nil
	}
	jsTree, err := d.asDict(jsTreeObj)
	if err != nil || jsTree == nil {
		return nil
	}

	entries := make([]nameTreeEntry, 0)
	if err := d.collectNameTreeEntries(jsTree, 0, map[*entity.Dict]struct{}{}, &entries); err != nil {
		return nil
	}

	out := make(map[string]string)
	for _, entry := range entries {
		name := strings.TrimSpace(entry.name)
		if name == "" {
			continue
		}
		if _, exists := out[name]; exists {
			continue
		}
		script := d.legacyJavaScriptFromObject(entry.value)
		if strings.TrimSpace(script) == "" {
			continue
		}
		out[name] = script
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (d *Document) legacyJavaScriptFromObject(value entity.Object) string {
	switch v := value.(type) {
	case *entity.Dict:
		if script := extractActionJavaScript(v); script != "" {
			return script
		}
		return d.legacyJavaScriptFromObject(v.Get(entity.Name("JS")))
	case *entity.String:
		return extractEntityString(v)
	case entity.Name:
		return v.Value()
	case *entity.Stream:
		decoded, err := v.Decode()
		if err == nil {
			return string(decoded)
		}
		return string(v.RawBytes())
	case entity.Ref:
		if d.doc == nil || d.doc.XRef() == nil {
			return ""
		}
		fetched, err := d.doc.XRef().Fetch(v)
		if err != nil {
			return ""
		}
		return d.legacyJavaScriptFromObject(fetched)
	default:
		return ""
	}
}

func (d *Document) legacyArray(obj entity.Object) (*entity.Array, bool) {
	switch v := obj.(type) {
	case *entity.Array:
		return v, true
	case entity.Ref:
		if d == nil || d.doc == nil || d.doc.XRef() == nil {
			return nil, false
		}
		fetched, err := d.doc.XRef().Fetch(v)
		if err != nil {
			return nil, false
		}
		arr, ok := fetched.(*entity.Array)
		return arr, ok
	default:
		return nil, false
	}
}

func (d *Document) legacyFieldNameFromObject(obj entity.Object, depth int) string {
	if depth > 16 || obj == nil {
		return ""
	}

	fieldDict, err := d.asDict(obj)
	if err != nil || fieldDict == nil {
		return ""
	}

	partial := extractEntityString(fieldDict.Get(entity.Name("T")))
	parentObj := fieldDict.Get(entity.Name("Parent"))
	if parentObj == nil {
		return partial
	}

	parentName := d.legacyFieldNameFromObject(parentObj, depth+1)
	if parentName == "" {
		return partial
	}
	if partial == "" {
		return parentName
	}
	return parentName + "." + partial
}

func (d *Document) legacyChoiceFieldFromAny(value interface{}) (*FormField, bool) {
	switch v := value.(type) {
	case *FormField:
		return v, v != nil
	case FormField:
		copyValue := v
		return &copyValue, true
	case string:
		field, err := d.fieldByName(v)
		if err != nil {
			return nil, false
		}
		return field, true
	case int:
		field, err := d.fieldByIndex(v)
		if err == nil {
			return field, true
		}
		if v > 0 {
			field, err = d.fieldByIndex(v - 1)
			if err == nil {
				return field, true
			}
		}
		return nil, false
	default:
		return nil, false
	}
}

func (d *Document) legacyPageIndexFromAny(value interface{}) int {
	page, ok := legacyIntFromAny(value)
	if !ok {
		return -1
	}
	if resolved, resolvedOK := d.resolveLegacyPageIndex(page); resolvedOK {
		return resolved
	}
	if page >= 0 {
		return page
	}
	return -1
}

func (d *Document) legacyPageIndexFromArgs(args ...interface{}) int {
	for i := range args {
		if pageIndex := d.legacyPageIndexFromAny(args[i]); pageIndex >= 0 {
			return pageIndex
		}
	}
	return -1
}

func legacyRangeFromArgs(args ...interface{}) (int, int, bool) {
	ints := make([]int, 0, 3)
	for i := range args {
		parsed, ok := legacyIntFromAny(args[i])
		if !ok {
			continue
		}
		ints = append(ints, parsed)
	}
	if len(ints) < 2 {
		return 0, 0, false
	}
	if len(ints) >= 3 {
		return ints[1], ints[2], true
	}
	return ints[0], ints[1], true
}

func minFloat64(values ...float64) float64 {
	if len(values) == 0 {
		return 0
	}
	minValue := values[0]
	for i := 1; i < len(values); i++ {
		if values[i] < minValue {
			minValue = values[i]
		}
	}
	return minValue
}

func maxFloat64(values ...float64) float64 {
	if len(values) == 0 {
		return 0
	}
	maxValue := values[0]
	for i := 1; i < len(values); i++ {
		if values[i] > maxValue {
			maxValue = values[i]
		}
	}
	return maxValue
}

func legacyImageDataFromArgs(args ...interface{}) ([]byte, string, bool) {
	path := ""
	for i := range args {
		switch value := args[i].(type) {
		case []byte:
			if len(value) > 0 {
				return append([]byte(nil), value...), path, true
			}
		case string:
			candidate := strings.TrimSpace(value)
			if candidate == "" {
				continue
			}
			if path == "" && legacyFileExists(candidate) {
				path = candidate
			}
		}
	}
	if path == "" {
		return nil, "", false
	}

	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return nil, "", false
	}
	return data, path, true
}

func (d *Document) applyLegacyEncryptionState(defaultFilter string, args ...interface{}) bool {
	filter := strings.TrimSpace(defaultFilter)
	if filter == "" {
		filter = "Standard"
	}
	ownerPasswordOK := true
	permissions := entity.PermPrint |
		entity.PermModify |
		entity.PermCopy |
		entity.PermAnnotate |
		entity.PermFillForms |
		entity.PermExtract |
		entity.PermAssemble |
		entity.PermPrintHighRes |
		entity.PermOwner

	hasMaterial := false
	for i := range args {
		switch value := args[i].(type) {
		case string:
			trimmed := strings.TrimSpace(value)
			if trimmed == "" {
				continue
			}
			hasMaterial = true
			lowered := strings.ToLower(trimmed)
			if strings.Contains(lowered, "drm") || strings.Contains(lowered, "unidoc") {
				filter = "UnidocsDRM"
			}
		case int:
			permissions = entity.PermissionFlags(uint32(value))
			hasMaterial = true
		case int64:
			permissions = entity.PermissionFlags(uint32(value))
			hasMaterial = true
		case bool:
			ownerPasswordOK = value
			hasMaterial = true
		}
	}
	if !hasMaterial {
		return false
	}
	if permissions == 0 {
		permissions = entity.PermPrint | entity.PermCopy | entity.PermAnnotate
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	d.legacyEncryptEnabled = true
	d.legacyEncryptFilter = filter
	d.legacyEncryptPermissions = permissions
	d.legacyOwnerPasswordOK = ownerPasswordOK
	return true
}

func legacyExistingFilePathFromArgs(args ...interface{}) (string, bool) {
	for i := range args {
		value, ok := args[i].(string)
		if !ok {
			continue
		}
		trimmed := strings.TrimSpace(value)
		if trimmed == "" || !legacyFileExists(trimmed) {
			continue
		}
		return trimmed, true
	}
	return "", false
}

func legacyIntArgs(args ...interface{}) []int {
	out := make([]int, 0, len(args))
	for i := range args {
		value, ok := legacyIntFromAny(args[i])
		if ok {
			out = append(out, value)
		}
	}
	return out
}

func (d *Document) legacyImagePageNumber(args []interface{}, fallback int) int {
	pageCount, err := d.PageCount()
	if err != nil || pageCount <= 0 {
		return 0
	}
	for i := range args {
		pageNumber, ok := legacyIntFromAny(args[i])
		if !ok {
			continue
		}
		if pageNumber > 0 && pageNumber <= pageCount {
			return pageNumber
		}
	}
	if fallback > 0 && fallback <= pageCount {
		return fallback
	}
	return 1
}

func (d *Document) legacyImageRectFromArgs(args []interface{}, pageNumber int, fullPage bool) [4]float64 {
	if fullPage {
		if pageBox, err := d.GetPageMediaBoxSL(pageNumber - 1); err == nil {
			return pageBox
		}
	}

	for i := range args {
		if rect, ok := legacyRectFromAny(args[i]); ok && rect[2] > rect[0] && rect[3] > rect[1] {
			return rect
		}
	}

	ints := legacyIntArgs(args...)
	if len(ints) >= 4 {
		x := float64(ints[len(ints)-4])
		y := float64(ints[len(ints)-3])
		w := float64(ints[len(ints)-2])
		h := float64(ints[len(ints)-1])
		if w < 0 {
			x += w
			w = -w
		}
		if h < 0 {
			y += h
			h = -h
		}
		if w == 0 {
			w = 120
		}
		if h == 0 {
			h = 80
		}
		return [4]float64{x, y, x + w, y + h}
	}

	if pageBox, err := d.GetPageMediaBoxSL(pageNumber - 1); err == nil {
		return pageBox
	}
	return [4]float64{0, 0, 120, 80}
}

func (d *Document) legacyImageTagFromArgs(args []interface{}) string {
	for i := len(args) - 1; i >= 0; i-- {
		value, ok := legacyStringFromAny(args[i])
		if !ok {
			continue
		}
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		if legacyFileExists(trimmed) {
			continue
		}
		return trimmed
	}
	return ""
}
