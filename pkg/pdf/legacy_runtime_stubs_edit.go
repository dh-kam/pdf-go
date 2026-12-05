//go:build !pdfgo_slim

//nolint:revive,errcheck // Java legacy parity aliases intentionally keep original exported naming and best-effort side effects.
package pdf

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// AddClosedFigure is an exported API.
func (d *Document) AddClosedFigure(annotation interface{}) bool {
	return d.addLegacyAnnotation("Polygon", annotation)
}

// AddEmptyPageAfter is an exported API.
func (d *Document) AddEmptyPageAfter(pageNumber int, _ bool) bool {
	if !d.IsValidPage(pageNumber) {
		return false
	}

	sourceIndex, err := d.resolveSourcePageIndex(pageNumber - 1)
	if err != nil {
		return false
	}

	return d.InsertPage(pageNumber, sourceIndex) == nil
}

// AddEmptyPageBefore is an exported API.
func (d *Document) AddEmptyPageBefore(pageNumber int, _ bool) bool {
	if pageNumber <= 0 {
		return false
	}

	pageCount, err := d.PageCount()
	if err != nil || pageCount <= 0 {
		return false
	}

	index := pageNumber - 1
	if index < 0 {
		index = 0
	}
	if index >= pageCount {
		index = pageCount - 1
	}

	sourceIndex, resolveErr := d.resolveSourcePageIndex(index)
	if resolveErr != nil {
		return false
	}

	return d.InsertPage(index, sourceIndex) == nil
}

// AddFileAttachment is an exported API.
func (d *Document) AddFileAttachment(args ...interface{}) bool {
	spec, path, ok := legacyAttachmentSpecFromArgs(args...)
	if !ok {
		return false
	}

	if strings.TrimSpace(path) != "" {
		if err := d.AddAttachmentFromFile(spec.Name, path); err != nil {
			return false
		}
		return true
	}

	return d.AddAttachment(spec) == nil
}

// AddImage is an exported API.
func (d *Document) AddImage(annotation interface{}) bool {
	return d.addLegacyAnnotation("Stamp", annotation)
}

// AddInk is an exported API.
func (d *Document) AddInk(annotation interface{}) bool {
	return d.addLegacyAnnotation("Ink", annotation)
}

// AddInkAnnotationPointPart is an exported API.
func (d *Document) AddInkAnnotationPointPart(value interface{}) bool {
	annotation, pageIndex, annotationIndex, pathList, ok := d.legacyAnnotationPointTarget(value)
	if !ok || annotation == nil {
		return false
	}

	current := annotation.PathList()
	next := make([][]float64, 0, len(current)+len(pathList))
	next = append(next, current...)
	next = append(next, pathList...)
	if len(next) == 0 {
		return false
	}
	return d.SetPageAnnotationPathList(pageIndex, annotationIndex, next) == nil
}

// AddNote is an exported API.
func (d *Document) AddNote(annotation interface{}) bool {
	return d.addLegacyAnnotation("Text", annotation)
}

// AddPolygon is an exported API.
func (d *Document) AddPolygon(annotation interface{}) bool {
	return d.addLegacyAnnotation("Polygon", annotation)
}

// AddScreen is an exported API.
func (d *Document) AddScreen(args ...interface{}) bool {
	if len(args) > 1 {
		if path, ok := legacyStringFromAny(args[1]); ok && strings.TrimSpace(path) != "" {
			name := ""
			if fileName := strings.TrimSpace(path); fileName != "" {
				name = fileName
			}
			_ = d.AddAttachmentFromFile(name, path)
		}
	}
	if len(args) == 0 {
		return false
	}
	return d.addLegacyAnnotation("Screen", args[0])
}

// AddTextMarkup is an exported API.
func (d *Document) AddTextMarkup(args ...interface{}) bool {
	if len(args) == 0 {
		return false
	}
	return d.addLegacyAnnotation("Highlight", args[0])
}

// AddWatermark is an exported API.
func (d *Document) AddWatermark(value interface{}) int {
	watermark, ok := legacyStringFromAny(value)
	if !ok || strings.TrimSpace(watermark) == "" {
		watermark = "watermark"
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	d.instantWatermarks = append(d.instantWatermarks, watermark)
	return len(d.instantWatermarks)
}

// AppendFullPageImage is an exported API.
func (d *Document) AppendFullPageImage(args ...interface{}) {
	d.appendLegacyImage(args, false, true, false)
}

// AppendFullPageMonoColorImage is an exported API.
func (d *Document) AppendFullPageMonoColorImage(args ...interface{}) {
	d.appendLegacyImage(args, true, true, false)
}

// AppendImage is an exported API.
func (d *Document) AppendImage(args ...interface{}) {
	d.appendLegacyImage(args, false, false, false)
}

// AppendImageJpeg is an exported API.
func (d *Document) AppendImageJpeg(args ...interface{}) {
	d.appendLegacyImage(args, false, false, true)
}

// AppendMonoColorImage is an exported API.
func (d *Document) AppendMonoColorImage(args ...interface{}) {
	d.appendLegacyImage(args, true, false, false)
}

// CreatePutImage is an exported API.
func (d *Document) CreatePutImage(args ...interface{}) int {
	data, _, ok := legacyImageDataFromArgs(args...)
	if !ok {
		return 0
	}
	return d.allocLegacyStreamHandle(data)
}

// CreatePutImageJpeg is an exported API.
func (d *Document) CreatePutImageJpeg(args ...interface{}) int {
	data, _, ok := legacyImageDataFromArgs(args...)
	if !ok {
		return 0
	}
	return d.allocLegacyStreamHandle(data)
}

// CreatePutMonoColorImage is an exported API.
func (d *Document) CreatePutMonoColorImage(args ...interface{}) int {
	width := 0
	height := 0
	colorValue := 0xFF000000
	ints := legacyIntArgs(args...)
	if len(ints) > 0 {
		width = ints[0]
	}
	if len(ints) > 1 {
		height = ints[1]
	}
	if len(ints) > 2 {
		colorValue = ints[2]
	}

	if width <= 0 || height <= 0 {
		if data, _, ok := legacyImageDataFromArgs(args...); ok {
			return d.allocLegacyStreamHandle(data)
		}
		return 0
	}

	if width > 4096 {
		width = 4096
	}
	if height > 4096 {
		height = 4096
	}

	payload := []byte(fmt.Sprintf("mono:%dx%d:%08x", width, height, colorValue))
	return d.allocLegacyStreamHandle(payload)
}

func (d *Document) appendLegacyImage(args []interface{}, monoColor bool, fullPage bool, forceJPEG bool) {
	if len(args) == 0 {
		return
	}

	pageNumber := d.legacyImagePageNumber(args, 1)
	if !d.IsValidPage(pageNumber) {
		return
	}
	pageIndex, resolved := d.resolveLegacyPageIndex(pageNumber)
	if !resolved {
		pageIndex = pageNumber - 1
	}

	rect := d.legacyImageRectFromArgs(args, pageNumber, fullPage)
	if rect[2] <= rect[0] || rect[3] <= rect[1] {
		return
	}

	handle := 0
	switch {
	case monoColor:
		handle = d.CreatePutMonoColorImage(args...)
	case forceJPEG:
		handle = d.CreatePutImageJpeg(args...)
	default:
		handle = d.CreatePutImage(args...)
	}
	if handle <= 0 {
		return
	}

	tag := d.legacyImageTagFromArgs(args)
	if tag == "" {
		tag = fmt.Sprintf("image-%d", handle)
	}

	spec := AnnotationSpec{
		Type:     "Stamp",
		Name:     tag,
		Rect:     rect,
		Contents: "appended-image",
		UserData: map[string]string{
			"image_handle":          strconv.Itoa(handle),
			"image_tag":             tag,
			"image_appended_as_tag": "true",
		},
	}
	_ = d.AddPageAnnotation(pageIndex, spec)
}

// CreateWriteEmptyPDF is an exported API.
func (d *Document) CreateWriteEmptyPDF(path string) bool {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return false
	}
	const emptyPDF = "%PDF-1.4\n1 0 obj << /Type /Catalog /Pages 2 0 R >> endobj\n2 0 obj << /Type /Pages /Count 0 /Kids [] >> endobj\nxref\n0 3\n0000000000 65535 f \n0000000010 00000 n \n0000000060 00000 n \ntrailer << /Size 3 /Root 1 0 R >>\nstartxref\n110\n%%EOF\n"
	return os.WriteFile(trimmed, []byte(emptyPDF), 0o644) == nil
}

// CreateWriteToStream is an exported API.
func (d *Document) CreateWriteToStream(reader io.Reader, _ bool, _ bool) int {
	if reader != nil {
		data, err := io.ReadAll(reader)
		if err == nil && len(data) > 0 {
			return d.allocLegacyStreamHandle(data)
		}
	}

	raw, err := d.rawPDFData()
	if err != nil {
		return 0
	}
	return d.allocLegacyStreamHandle(raw)
}

// DeleteAppendedImageSL is an exported API.
func (d *Document) DeleteAppendedImageSL(_ int, imageID string) {
	trimmed := strings.TrimSpace(imageID)
	if trimmed == "" {
		return
	}
	handle, err := strconv.Atoi(trimmed)
	if err != nil {
		return
	}
	_ = d.deleteLegacyStreamHandle(handle)
}
