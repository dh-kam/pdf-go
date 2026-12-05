//go:build !pdfgo_slim

//nolint:revive,errcheck // Java legacy parity aliases intentionally keep original exported naming and best-effort side effects.
package pdf

import (
	"sort"
	"strings"
)

// GetSignData returns the requested value.
func (d *Document) GetSignData(target interface{}) interface{} {
	if prepared := legacySignDataFromArg(target); prepared != nil {
		return cloneLegacySignData(prepared)
	}

	signatures, err := d.Signatures()
	if err != nil {
		return nil
	}

	byName := func(fieldName string) interface{} {
		for idx, signature := range signatures {
			if signature == nil || signature.FieldName != fieldName {
				continue
			}
			return d.newLegacySignDataFromSignature(signature, idx)
		}
		d.mu.RLock()
		snapshot, ok := d.signatureFields[fieldName]
		d.mu.RUnlock()
		if ok {
			return d.newLegacySignDataFromSnapshot(snapshot, -1)
		}
		return nil
	}

	switch v := target.(type) {
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return nil
		}
		return byName(trimmed)
	case int:
		if v >= 0 && v < len(signatures) {
			return d.newLegacySignDataFromSignature(signatures[v], v)
		}
		if v > 0 && v-1 < len(signatures) {
			return d.newLegacySignDataFromSignature(signatures[v-1], v-1)
		}
		d.mu.RLock()
		names := make([]string, 0, len(d.signatureFields))
		for name := range d.signatureFields {
			names = append(names, name)
		}
		d.mu.RUnlock()
		if len(names) > 0 {
			sort.Strings(names)
			index := v
			if index > 0 {
				index--
			}
			if index >= 0 && index < len(names) {
				d.mu.RLock()
				snapshot := d.signatureFields[names[index]]
				d.mu.RUnlock()
				return d.newLegacySignDataFromSnapshot(snapshot, index)
			}
		}
	case *FormField:
		if v == nil {
			return nil
		}
		trimmed := strings.TrimSpace(v.Name)
		if trimmed == "" {
			return nil
		}
		return byName(trimmed)
	}
	return nil
}

// IsSigned reports whether the condition is met.
func (d *Document) IsSigned(target interface{}) bool {
	if prepared := legacySignDataFromArg(target); prepared != nil {
		return len(prepared.signed) > 0
	}

	signData, ok := d.GetSignData(target).(*LegacySignData)
	return ok && signData != nil && len(signData.signed) > 0
}

// ReleaseSignData is an exported API.
func (d *Document) ReleaseSignData(target interface{}) {
	signData := legacySignDataFromArg(target)
	if signData == nil || signData.originalStreamHandle <= 0 {
		return
	}
	_ = d.deleteLegacyStreamHandle(signData.originalStreamHandle)
}

// SignCommit is an exported API.
func (d *Document) SignCommit(target interface{}) {
	signData := legacySignDataFromArg(target)
	if signData == nil {
		return
	}

	if d.applyLegacySignData(signData) {
		d.ReleaseSignData(signData)
	}
}

// SignDetachedCommit is an exported API.
func (d *Document) SignDetachedCommit(target interface{}) {
	signData := legacySignDataFromArg(target)
	if signData == nil {
		return
	}

	if d.applyLegacySignData(signData) {
		d.ReleaseSignData(signData)
	}
	d.UnregisterHighPriorityWorkingThanRender(nil)
	d.setNowSigning(false)
}

// SignDetachedPrepare is an exported API.
func (d *Document) SignDetachedPrepare(signedBy string, pageHint int) interface{} {
	pageIndex, ok := d.legacySignaturePageIndex(pageHint)
	if !ok {
		return nil
	}

	data := d.newPreparedLegacySignData(d.nextLegacySignatureFieldName("ezPDFSignature"), signedBy, pageIndex, [4]float64{})
	if data == nil {
		return nil
	}

	d.RegisterHighPriorityWorkingThanRender(nil)
	d.setNowSigning(true)
	return cloneLegacySignData(data)
}

// SignDetachedPrepareAsVisible is an exported API.
func (d *Document) SignDetachedPrepareAsVisible(args ...interface{}) interface{} {
	signedBy, _ := legacyStringArg(args, 0)
	pageHint, _ := legacyIntArg(args, 1)
	fieldName := d.nextLegacySignatureFieldName("ezPDFSignature")
	return d.signDetachedPrepareVisible(fieldName, signedBy, pageHint, args...)
}

// SignDetachedPrepareAsVisibleToSpecificField is an exported API.
func (d *Document) SignDetachedPrepareAsVisibleToSpecificField(args ...interface{}) interface{} {
	fieldName, ok := legacyStringArg(args, 0)
	if !ok {
		return nil
	}
	signedBy, _ := legacyStringArg(args, 1)
	pageHint, _ := legacyIntArg(args, 2)
	return d.signDetachedPrepareVisible(fieldName, signedBy, pageHint, args...)
}

// SignDetachedRollback is an exported API.
func (d *Document) SignDetachedRollback(target interface{}) {
	signData := legacySignDataFromArg(target)
	if signData == nil {
		return
	}

	if strings.TrimSpace(signData.fieldName) != "" {
		d.ClearVisibleSignatureField(signData.fieldName)
	}
	d.ReleaseSignData(signData)
	d.UnregisterHighPriorityWorkingThanRender(nil)
	d.setNowSigning(false)
}

// SignPrepare is an exported API.
func (d *Document) SignPrepare(signedBy string) interface{} {
	pageIndex, ok := d.legacySignaturePageIndex(1)
	if !ok {
		return nil
	}

	fieldName := d.nextLegacySignatureFieldName("ezPDFSignature")
	data := &LegacySignData{
		fieldName:  fieldName,
		signedBy:   strings.TrimSpace(signedBy),
		filter:     "Adobe.PPKLite",
		subFilter:  "adbe.pkcs7.sha1",
		original:   make([]byte, 20),
		byteRange:  []int64{0, 0, 0, 0},
		pageIndex:  pageIndex,
		signedAt:   normalizeLegacySignTimestamp(""),
		fieldIndex: -1,
	}
	if !d.applyLegacySignData(data) {
		return nil
	}
	return cloneLegacySignData(data)
}

// SignRollback is an exported API.
func (d *Document) SignRollback(target interface{}) {
	signData := legacySignDataFromArg(target)
	if signData == nil {
		return
	}
	if strings.TrimSpace(signData.fieldName) != "" {
		d.ClearVisibleSignatureField(signData.fieldName)
	}
	d.ReleaseSignData(signData)
}

func (d *Document) signDetachedPrepareVisible(
	fieldName string,
	signedBy string,
	pageHint int,
	args ...interface{},
) interface{} {
	pageIndex, ok := d.legacySignaturePageIndex(pageHint)
	if !ok {
		return nil
	}

	rect := [4]float64{36, 36, 216, 96}
	for idx := range args {
		if parsed, parsedOK := legacyRectArg(args, idx); parsedOK {
			rect = parsed
			break
		}
	}

	data := d.newPreparedLegacySignData(fieldName, signedBy, pageIndex, rect)
	if data == nil {
		return nil
	}

	d.RegisterHighPriorityWorkingThanRender(nil)
	d.setNowSigning(true)
	return cloneLegacySignData(data)
}

func (d *Document) newPreparedLegacySignData(
	fieldName string,
	signedBy string,
	pageIndex int,
	rect [4]float64,
) *LegacySignData {
	trimmedName := strings.TrimSpace(fieldName)
	if trimmedName == "" {
		return nil
	}

	streamHandle := d.LockDocStream()
	data := &LegacySignData{
		fieldName:            trimmedName,
		signedBy:             strings.TrimSpace(signedBy),
		filter:               "Adobe.PPKLite",
		subFilter:            "adbe.pkcs7.detached",
		byteRange:            []int64{0, 0, 0, 0},
		pageIndex:            pageIndex,
		rect:                 rect,
		signedAt:             normalizeLegacySignTimestamp(""),
		originalStreamHandle: streamHandle,
		fieldIndex:           -1,
	}
	if !d.applyLegacySignData(data) {
		d.deleteLegacyStreamHandle(streamHandle)
		return nil
	}
	return data
}

func (d *Document) newLegacySignDataFromSignature(signature *Signature, index int) *LegacySignData {
	if signature == nil {
		return nil
	}

	pageIndex, ok := d.lookupLegacySignaturePageIndex(signature.FieldName)
	if !ok {
		pageIndex = 0
	}

	data := &LegacySignData{
		fieldIndex: index,
		fieldName:  signature.FieldName,
		filter:     signature.Filter,
		subFilter:  signature.SubFilter,
		signed:     append([]byte(nil), signature.Contents...),
		byteRange:  append([]int64(nil), signature.ByteRange...),
		signedBy:   signature.Name,
		signedAt:   signature.ModifiedAt,
		reason:     signature.Reason,
		location:   signature.Location,
		pageIndex:  pageIndex,
	}
	data.originalStreamHandle = d.LockDocStream()
	return data
}

func (d *Document) newLegacySignDataFromSnapshot(snapshot signatureFieldSnapshot, index int) *LegacySignData {
	data := &LegacySignData{
		fieldIndex: index,
		fieldName:  snapshot.FieldName,
		filter:     "Adobe.PPKLite",
		subFilter:  "adbe.pkcs7.detached",
		signed:     append([]byte(nil), snapshot.Contents...),
		byteRange:  append([]int64(nil), snapshot.ByteRange...),
		signedBy:   snapshot.Name,
		signedAt:   snapshot.ModifiedAt,
		reason:     snapshot.Reason,
		location:   snapshot.Location,
		pageIndex:  snapshot.PageIndex,
		rect:       snapshot.Rect,
	}
	data.originalStreamHandle = d.LockDocStream()
	return data
}

func (d *Document) lookupLegacySignaturePageIndex(fieldName string) (int, bool) {
	fields, err := d.FormFields()
	if err != nil || len(fields) == 0 {
		return 0, false
	}

	trimmed := strings.TrimSpace(fieldName)
	if trimmed == "" {
		return 0, false
	}

	for _, field := range fields {
		if field == nil || field.Type != "Sig" {
			continue
		}
		if field.Name != trimmed || field.PageIndex < 0 {
			continue
		}
		return field.PageIndex, true
	}
	return 0, false
}

func (d *Document) applyLegacySignData(data *LegacySignData) bool {
	if data == nil {
		return false
	}

	fieldName := strings.TrimSpace(data.fieldName)
	if fieldName == "" {
		return false
	}

	d.mu.RLock()
	existing, hasExisting := d.signatureFields[fieldName]
	d.mu.RUnlock()

	pageIndex := data.pageIndex
	if pageIndex < 0 && hasExisting {
		pageIndex = existing.PageIndex
	}
	if resolved, ok := d.legacySignaturePageIndex(pageIndex); ok {
		pageIndex = resolved
	} else {
		return false
	}

	rect := data.rect
	if rect == [4]float64{} && hasExisting {
		rect = existing.Rect
	}

	contents := append([]byte(nil), data.signed...)
	if len(contents) == 0 {
		if len(data.original) > 0 {
			contents = append([]byte(nil), data.original...)
		} else if hasExisting {
			contents = append([]byte(nil), existing.Contents...)
		}
	}

	byteRange := append([]int64(nil), data.byteRange...)
	if len(byteRange) != 4 {
		if hasExisting && len(existing.ByteRange) == 4 {
			byteRange = append([]int64(nil), existing.ByteRange...)
		} else {
			byteRange = []int64{0, 0, 0, 0}
		}
	}

	signedBy := strings.TrimSpace(data.signedBy)
	if signedBy == "" && hasExisting {
		signedBy = existing.Name
	}
	reason := strings.TrimSpace(data.reason)
	if reason == "" && hasExisting {
		reason = existing.Reason
	}
	location := strings.TrimSpace(data.location)
	if location == "" && hasExisting {
		location = existing.Location
	}

	modifiedAt := normalizeLegacySignTimestamp(data.signedAt)
	if strings.TrimSpace(data.signedAt) == "" && hasExisting && strings.TrimSpace(existing.ModifiedAt) != "" {
		modifiedAt = existing.ModifiedAt
	}

	spec := SignatureFieldSpec{
		FieldName:  fieldName,
		Name:       signedBy,
		Reason:     reason,
		Location:   location,
		ModifiedAt: modifiedAt,
		Contents:   contents,
		ByteRange:  byteRange,
		Rect:       rect,
		PageIndex:  pageIndex,
	}
	if err := d.SetVisibleSignatureField(spec); err != nil {
		return false
	}
	data.fieldName = fieldName
	data.pageIndex = pageIndex
	data.rect = rect
	data.signedAt = modifiedAt
	data.byteRange = append([]int64(nil), byteRange...)
	data.signed = append([]byte(nil), contents...)
	return true
}

func legacySignDataFromArg(value interface{}) *LegacySignData {
	switch v := value.(type) {
	case *LegacySignData:
		return v
	case LegacySignData:
		copyValue := v
		return &copyValue
	case *Signature:
		if v == nil {
			return nil
		}
		return &LegacySignData{
			fieldName: v.FieldName,
			filter:    v.Filter,
			subFilter: v.SubFilter,
			signed:    append([]byte(nil), v.Contents...),
			byteRange: append([]int64(nil), v.ByteRange...),
			signedBy:  v.Name,
			signedAt:  v.ModifiedAt,
			reason:    v.Reason,
			location:  v.Location,
			pageIndex: -1,
		}
	case map[string]interface{}:
		out := &LegacySignData{pageIndex: -1}
		if fieldName, ok := v["field_name"].(string); ok {
			out.fieldName = strings.TrimSpace(fieldName)
		}
		if fieldIndex, ok := v["field_index"].(int); ok {
			out.fieldIndex = fieldIndex
		}
		if signed, ok := v["signed"].([]byte); ok {
			out.signed = append([]byte(nil), signed...)
		}
		if len(out.fieldName) == 0 && out.fieldIndex == 0 && len(out.signed) == 0 {
			return nil
		}
		return out
	default:
		return nil
	}
}
