package xref

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"
	"strconv"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
	"github.com/dh-kam/pdf-go/internal/domain/repository"
	"github.com/dh-kam/pdf-go/internal/infrastructure/pdf/parser"
	pdfstream "github.com/dh-kam/pdf-go/internal/infrastructure/pdf/stream"
)

// parseByObjectScanning scans the entire PDF for indirect objects.
// This is a fallback for PDFs with XRef streams.
func (x *Table) parseByObjectScanning() error {
	// Use enhanced object scanning
	return x.scanAllObjects()
}

// RebuildCatalogByObjectScan rebuilds xref entries/catalog by scanning raw objects.
// This is used as a fallback for malformed documents with broken xref references.
func (x *Table) RebuildCatalogByObjectScan() error {
	return x.scanAllObjects()
}

// RecoverPageRefsByObjectScan scans objects and returns page references found in raw PDF data.
func (x *Table) RecoverPageRefsByObjectScan() ([]entity.Ref, error) {
	if err := x.scanAllObjects(); err != nil {
		return nil, err
	}

	pageRefs := x.collectPageRefsFromEntries()
	if rawPageRefs := x.collectPageRefsFromRawPatterns(x.stream); len(rawPageRefs) > len(pageRefs) {
		pageRefs = rawPageRefs
	}
	if len(pageRefs) == 0 {
		return nil, fmt.Errorf("no pages found by object scan")
	}

	out := make([]entity.Ref, len(pageRefs))
	copy(out, pageRefs)
	return out, nil
}

func ensureLocalEntryIndex(entries []*repository.XRefEntry, objNum int) ([]*repository.XRefEntry, bool) {
	if objNum < 0 || objNum > maxXRefObjectNum {
		return entries, false
	}
	if len(entries) <= objNum {
		newCap := max(objNum+1, len(entries)*2)
		if newCap > maxXRefObjectNum+1 {
			newCap = maxXRefObjectNum + 1
		}
		grown := make([]*repository.XRefEntry, objNum+1, newCap)
		copy(grown, entries)
		entries = grown
	}
	return entries, true
}

func (x *Table) snapshotEntries() []*repository.XRefEntry {
	x.mu.RLock()
	snap := make([]*repository.XRefEntry, len(x.entries))
	copy(snap, x.entries)
	x.mu.RUnlock()
	return snap
}

func (x *Table) setRecoveredCatalog(catalog *entity.Dict, synthetic bool, fallbackTrailer *entity.Dict) {
	x.mu.Lock()
	x.catalog = catalog
	x.syntheticCatalog = synthetic
	if x.trailer == nil && fallbackTrailer != nil {
		x.trailer = fallbackTrailer
	}
	x.mu.Unlock()
}

// scanAllObjects scans the entire PDF for all indirect objects.
// This works for PDFs with or without XRef streams, as long as objects are not compressed.
func (x *Table) scanAllObjects() error {
	x.recoveryMu.Lock()
	defer x.recoveryMu.Unlock()

	data := x.stream

	// Build entries and cache locally so concurrent Fetch/encryptionForRef calls
	// inside parseObjectAt can safely acquire x.mu without deadlocking or racing.
	localEntries := make([]*repository.XRefEntry, 0)
	localCache := make(map[entity.Ref]entity.Object)

	// Scan for all indirect objects by looking for "N N obj" patterns
	// We scan byte-by-byte to find "obj" keyword, then look backwards for numbers
	pos := 0
	for pos < len(data)-3 {
		// Find "obj" keyword
		if data[pos] != 'o' || data[pos+1] != 'b' || data[pos+2] != 'j' {
			pos++
			continue
		}

		// Found "obj", now look backwards for "N N" pattern
		// Skip past "obj" for next iteration
		lookBehind := pos
		var objNum, gen int64

		// Look backwards: we expect "...digit digit whitespace obj" or "...digit digit obj"
		// So we need to find two numbers before "obj"
		lookBehind -= 1 // Move past 'o'

		// Skip whitespace between gen number and "obj"
		for lookBehind >= 0 && isWhitespace(data[lookBehind]) {
			lookBehind--
		}

		// Now look for generation number
		gen, newPos := parseNumberBackward(data, lookBehind)
		if newPos < 0 {
			pos++ // Not a valid object header
			continue
		}
		lookBehind = newPos

		// Skip whitespace between objNum and gen
		for lookBehind >= 0 && isWhitespace(data[lookBehind]) {
			lookBehind--
		}

		// Look for object number
		objNum, newPos = parseNumberBackward(data, lookBehind)
		if newPos < 0 {
			pos++ // Not a valid object header
			continue
		}

		// Successfully found "N N obj" pattern!
		objStart := newPos + 1 // First digit of object number

		// Find object end. -1 means the real endobj is beyond the 100 KB search window
		// (e.g. a large image stream). Treat the rest of the file as this object's extent
		// so it is not skipped; parseObjectAt will locate the stream independently.
		endPos := x.findObjectEnd(data, pos+3)
		if endPos == -1 {
			endPos = len(data)
		}
		if endPos <= objStart {
			pos++
			continue
		}

		// Ensure local entries array is large enough with upper-bound guard
		var ok bool
		localEntries, ok = ensureLocalEntryIndex(localEntries, int(objNum))
		if !ok {
			pos++
			continue
		}

		ref := entity.NewRef(uint32(objNum), uint16(gen))
		obj, err := x.parseObjectAt(uint64(objStart), ref)
		if err != nil {
			// False-positive "obj" match (often inside stream bytes). Keep scanning.
			pos++
			continue
		}

		// Create XRef entry
		entry := &repository.XRefEntry{
			Offset:     uint64(objStart),
			Generation: uint16(gen),
			Type:       repository.EntryTypeUncompressed,
			Free:       false,
		}

		// Prefer later offsets for duplicate object numbers (incremental updates).
		existing := localEntries[int(objNum)]
		if existing == nil || entry.Offset > existing.Offset {
			localEntries[int(objNum)] = entry
			localCache[ref] = obj
		}

		// Move past current object. For large objects where endPos == len(data)
		// we only know the object header position, not the real end — skip past
		// the "obj" keyword so we keep scanning for subsequent objects.
		if endPos == len(data) {
			pos = pos + 3 // resume scan just past "obj"
		} else {
			pos = endPos
		}
	}

	// After scanning, check if we found any objects
	if len(localEntries) == 0 {
		return fmt.Errorf("no objects found in PDF")
	}

	// Publish rebuilt entries/cache atomically under x.mu, then release x.mu
	// before catalog discovery (which calls parseObjectAt/Fetch).
	x.mu.Lock()
	x.entries = localEntries
	if x.cache == nil {
		x.cache = make(map[entity.Ref]entity.Object, len(localCache))
	}
	for ref, obj := range localCache {
		x.cache[ref] = obj
	}
	x.mu.Unlock()

	// Try to find catalog
	return x.findCatalogInScannedObjects()
}

// parseNumberBackward parses a number by scanning backwards from the given position.
// Returns the number and the position BEFORE the first digit.
func parseNumberBackward(data []byte, pos int) (int64, int) {
	if pos < 0 || pos >= len(data) {
		return 0, -1
	}

	// Skip trailing whitespace first
	for pos >= 0 && isWhitespace(data[pos]) {
		pos--
	}

	if pos < 0 || data[pos] < '0' || data[pos] > '9' {
		return 0, -1
	}

	// Found a digit, parse the full number (might have multiple digits)
	end := pos
	start := pos

	// Check for negative sign
	isNegative := false
	if start > 0 && data[start-1] == '-' {
		isNegative = true
		start--
	}

	// Find the start of the number
	for start > 0 && data[start-1] >= '0' && data[start-1] <= '9' {
		start--
	}

	// Parse the number
	var result int64
	for i := start; i <= end; i++ {
		result = result*10 + int64(data[i]-'0')
	}

	if isNegative {
		result = -result
	}

	return result, start - 1
}

func parseNumberForward(data []byte, pos int) (int64, int, bool) {
	for pos < len(data) && isWhitespace(data[pos]) {
		pos++
	}
	if pos >= len(data) || !isDigitByte(data[pos]) {
		return 0, pos, false
	}

	var result int64
	for pos < len(data) && isDigitByte(data[pos]) {
		result = result*10 + int64(data[pos]-'0')
		pos++
	}

	return result, pos, true
}

func countParentRefMentions(data []byte, ref entity.Ref) int {
	if len(data) == 0 {
		return 0
	}

	count := 0
	searchPos := 0
	parentToken := []byte("/Parent")

	for searchPos < len(data) {
		idxRel := bytes.Index(data[searchPos:], parentToken)
		if idxRel == -1 {
			break
		}

		idx := searchPos + idxRel
		cursor := idx + len(parentToken)

		objNum, cursor, ok := parseNumberForward(data, cursor)
		if !ok {
			searchPos = idx + 1
			continue
		}

		genNum, cursor, ok := parseNumberForward(data, cursor)
		if !ok {
			searchPos = idx + 1
			continue
		}

		for cursor < len(data) && isWhitespace(data[cursor]) {
			cursor++
		}
		if cursor >= len(data) || data[cursor] != 'R' {
			searchPos = idx + 1
			continue
		}

		if objNum == int64(ref.Num()) && genNum == int64(ref.Gen()) {
			count++
		}
		searchPos = idx + 1
	}

	return count
}

// isWhitespace checks if a byte is a PDF whitespace character.
func isWhitespace(b byte) bool {
	return b == 0x00 || b == 0x09 || b == 0x0A || b == 0x0C || b == 0x0D || b == 0x20
}

func isDigitByte(b byte) bool {
	return b >= '0' && b <= '9'
}

func isLikelyObjectHeaderStart(data []byte, idx int) bool {
	if idx <= 0 {
		return true
	}

	cursor := idx - 1
	for cursor >= 0 && (data[cursor] == ' ' || data[cursor] == '\t') {
		cursor--
	}
	if cursor < 0 {
		return true
	}

	return data[cursor] == '\n' || data[cursor] == '\r'
}

// findObjectEnd finds the end of an object definition by looking for "endobj".
// Returns the position after "endobj" or -1 if not found.
// No upper bound is applied: content streams can exceed 100 KB (e.g. compressed
// page streams), so we search the full tail.
func (x *Table) findObjectEnd(data []byte, objPos int) int {
	if objPos < 0 || objPos >= len(data) {
		return -1
	}
	idx := bytes.Index(data[objPos:], []byte("endobj"))
	if idx == -1 {
		return -1
	}
	return objPos + idx + 6 // Position after "endobj"
}

// findCatalogInScannedObjects finds the catalog by scanning parsed objects
func (x *Table) findCatalogInScannedObjects() error {
	var fallbackCatalog *entity.Dict
	fallbackCatalogObjNum := -1

	entries := x.snapshotEntries()

	// Try to find catalog object by checking each object
	for objNum, entry := range entries {
		if entry == nil || entry.Free {
			continue
		}

		// Fetch the object
		obj, err := x.parseObjectAt(entry.Offset, entity.Ref{})
		if err != nil {
			continue
		}

		// Check if it's a catalog
		if dict, ok := obj.(*entity.Dict); ok {
			typeVal := dict.Get(entity.Name("/Type"))
			if typeVal == entity.Name("Catalog") || typeVal == entity.Name("/Catalog") {
				if x.catalogHasResolvablePages(dict) {
					trailer := entity.NewDict()
					trailer.Set(entity.Name("/Root"), entity.NewRef(uint32(objNum), 0))
					trailer.Set(entity.Name("/Size"), entity.NewInteger(int64(len(entries))))
					x.setRecoveredCatalog(dict, false, trailer)
					return nil
				}
				if fallbackCatalog == nil {
					fallbackCatalog = dict
					fallbackCatalogObjNum = objNum
				}
			}
		}
	}

	if err := x.buildCatalogAndPagesFromScan(x.stream); err == nil {
		if cat, catErr := x.GetCatalog(); catErr == nil && cat != nil {
			return nil
		}
	}

	if fallbackCatalog != nil {
		var trailer *entity.Dict
		if fallbackCatalogObjNum >= 0 {
			trailer = entity.NewDict()
			trailer.Set(entity.Name("/Root"), entity.NewRef(uint32(fallbackCatalogObjNum), 0))
			trailer.Set(entity.Name("/Size"), entity.NewInteger(int64(len(entries))))
		}
		x.setRecoveredCatalog(fallbackCatalog, false, trailer)
		return nil
	}

	// No catalog found, build minimal structure.
	return x.buildCatalogFromScan(x.stream)
}

// buildCatalogFromScan builds a minimal catalog by scanning for key objects.
func (x *Table) buildCatalogFromScan(data []byte) error {
	// Look for catalog-like patterns
	// "/Type /Catalog" indicates a catalog dictionary
	if idx := bytes.Index(data, []byte("/Type /Catalog")); idx != -1 {
		// Found catalog - create a minimal structure
		catalog := entity.NewDict()
		catalog.Set(entity.Name("/Type"), entity.Name("Catalog"))

		// Try to find Pages reference
		// Look for "/Pages" before or after the catalog
		contextEnd := idx + 200
		if contextEnd > len(data) {
			contextEnd = len(data)
		}

		context := data[idx:contextEnd]
		if pagesIdx := bytes.Index(context, []byte("/Pages")); pagesIdx != -1 {
			// Found Pages reference - for now just create a placeholder
			pagesDict := entity.NewDict()
			pagesDict.Set(entity.Name("Type"), entity.Name("Pages"))
			pagesDict.Set(entity.Name("Count"), entity.NewInteger(1))
			pagesDict.Set(entity.Name("Kids"), entity.NewArray())
			catalog.Set(entity.Name("Pages"), pagesDict)
		}

		trailer := entity.NewDict()
		trailer.Set(entity.Name("/Root"), catalog)
		x.setRecoveredCatalog(catalog, true, trailer)

		return nil
	}

	// Fallback - create minimal catalog
	catalog := entity.NewDict()
	catalog.Set(entity.Name("/Type"), entity.Name("Catalog"))
	pagesDict := entity.NewDict()
	pagesDict.Set(entity.Name("/Type"), entity.Name("Pages"))
	pagesDict.Set(entity.Name("/Count"), entity.NewInteger(1))
	pagesDict.Set(entity.Name("/Kids"), entity.NewArray())
	catalog.Set(entity.Name("/Pages"), pagesDict)

	trailer := entity.NewDict()
	trailer.Set(entity.Name("/Root"), catalog)
	x.setRecoveredCatalog(catalog, true, trailer)

	return nil
}

// buildCatalogAndPagesFromScan builds catalog and page tree by scanning for page objects.
// This is used for PDFs with XRef streams where we can't parse the stream directly.
func (x *Table) buildCatalogAndPagesFromScan(data []byte) error {
	pageRefs := x.collectPageRefsFromEntries()
	if rawPageRefs := x.collectPageRefsFromRawPatterns(data); len(rawPageRefs) > len(pageRefs) {
		pageRefs = rawPageRefs
	}

	if len(pageRefs) == 0 {
		// No pages found, fall back to minimal catalog
		return x.buildCatalogFromScan(data)
	}

	// Create catalog and pages structure
	catalog := entity.NewDict()
	catalog.Set(entity.Name("/Type"), entity.Name("Catalog"))

	// Create Kids array with page references
	kidsItems := make([]entity.Object, len(pageRefs))
	for i, pageRef := range pageRefs {
		kidsItems[i] = pageRef
	}
	kidsArray := entity.NewArray(kidsItems...)

	pagesDict := entity.NewDict()
	pagesDict.Set(entity.Name("/Type"), entity.Name("Pages"))
	pagesDict.Set(entity.Name("/Count"), entity.NewInteger(int64(len(pageRefs))))
	pagesDict.Set(entity.Name("/Kids"), kidsArray)

	catalog.Set(entity.Name("/Pages"), pagesDict)

	trailer := entity.NewDict()
	trailer.Set(entity.Name("/Root"), catalog)
	trailer.Set(entity.Name("/Size"), entity.NewInteger(int64(len(pageRefs))))
	x.mu.Lock()
	x.catalog = catalog
	if x.trailer == nil {
		x.trailer = trailer
	}
	x.mu.Unlock()

	return nil
}

func (x *Table) detectLinearizedPageCount() int {
	// ISO 32000-1 Annex F.3.2 & Poppler Linearization.cc: the linearization
	// dictionary must be the first indirect object within the leading 1024 bytes
	// (we allow 4096 bytes for leading comments/BOM). Checking for "/Linearized"
	// first avoids parsing every object in non-linearized PDFs on Open().
	const linearizedScanLimit = 4096
	prefixLen := len(x.stream)
	if prefixLen > linearizedScanLimit {
		prefixLen = linearizedScanLimit
	}
	if bytes.Index(x.stream[:prefixLen], []byte("/Linearized")) < 0 {
		return 0
	}

	entries := x.snapshotEntries()
	for objNum, entry := range entries {
		if entry == nil || entry.Free || entry.Type != repository.EntryTypeUncompressed {
			continue
		}
		if entry.Offset >= linearizedScanLimit {
			continue
		}

		ref := entity.NewRef(uint32(objNum), entry.Generation)
		obj, err := x.parseObjectAt(entry.Offset, ref)
		if err != nil {
			continue
		}

		dict, ok := objectAsDict(obj)
		if !ok || dict.Get(entity.Name("/Linearized")) == nil {
			continue
		}

		nVal := dict.Get(entity.Name("/N"))
		nObj, ok := nVal.(*entity.Integer)
		if !ok || nObj.Value() <= 0 {
			continue
		}

		return int(nObj.Value())
	}

	return 0
}

type pageCandidate struct {
	ref    entity.Ref
	offset uint64
}

func (x *Table) collectPageRefsFromEntries() []entity.Ref {
	candidates := make([]pageCandidate, 0)
	seen := make(map[entity.Ref]struct{})

	entries := x.snapshotEntries()
	for objNum, entry := range entries {
		if entry == nil || entry.Free || entry.Type != repository.EntryTypeUncompressed {
			continue
		}

		ref := entity.NewRef(uint32(objNum), entry.Generation)
		start := int(entry.Offset)
		end := x.findObjectEnd(x.stream, start)
		if end > start && end <= len(x.stream) {
			if hasPageTypeToken(x.stream[start:end]) {
				if _, exists := seen[ref]; !exists {
					seen[ref] = struct{}{}
					candidates = append(candidates, pageCandidate{ref: ref, offset: entry.Offset})
				}
				continue
			}
		}

		obj, err := x.parseObjectAt(entry.Offset, ref)
		if err != nil {
			continue
		}

		dict, ok := obj.(*entity.Dict)
		if !ok || !isPageDict(dict) {
			continue
		}

		if _, exists := seen[ref]; exists {
			continue
		}
		seen[ref] = struct{}{}
		candidates = append(candidates, pageCandidate{ref: ref, offset: entry.Offset})
	}

	slices.SortStableFunc(candidates, comparePageCandidates)

	pageRefs := make([]entity.Ref, 0, len(candidates))
	for _, candidate := range candidates {
		pageRefs = append(pageRefs, candidate.ref)
	}

	return pageRefs
}

func comparePageCandidates(a, b pageCandidate) int {
	if c := cmp.Compare(a.offset, b.offset); c != 0 {
		return c
	}
	return cmp.Compare(a.ref.Num(), b.ref.Num())
}

func hasPageTypeToken(objData []byte) bool {
	patterns := [][]byte{
		[]byte("/Type/Page"),
		[]byte("/Type /Page"),
	}

	for _, pattern := range patterns {
		searchPos := 0
		for searchPos < len(objData) {
			idxRel := bytes.Index(objData[searchPos:], pattern)
			if idxRel == -1 {
				break
			}
			idx := searchPos + idxRel
			next := idx + len(pattern)
			if next >= len(objData) || (objData[next] != 's' && objData[next] != 'S') {
				return true
			}
			searchPos = idx + 1
		}
	}

	return false
}

func (x *Table) collectPageRefsFromRawPatterns(data []byte) []entity.Ref {
	patterns := [][]byte{
		[]byte("/Type/Page"),
		[]byte("/Type /Page"),
	}

	candidates := make([]pageCandidate, 0)
	seen := make(map[entity.Ref]struct{})

	for _, pattern := range patterns {
		searchPos := 0
		for searchPos < len(data) {
			idxRel := bytes.Index(data[searchPos:], pattern)
			if idxRel == -1 {
				break
			}
			pageTypePos := searchPos + idxRel
			searchPos = pageTypePos + len(pattern)

			headerSearchStart := pageTypePos - 128
			if headerSearchStart < 0 {
				headerSearchStart = 0
			}
			objKeywordRel := bytes.LastIndex(data[headerSearchStart:pageTypePos], []byte("obj"))
			if objKeywordRel == -1 {
				continue
			}
			objKeywordPos := headerSearchStart + objKeywordRel
			if objKeywordPos <= 0 {
				continue
			}

			lookBehind := objKeywordPos - 1
			genNum, newPos := parseNumberBackward(data, lookBehind)
			if newPos < 0 || genNum < 0 || genNum > 65535 {
				continue
			}

			lookBehind = newPos
			for lookBehind >= 0 && isWhitespace(data[lookBehind]) {
				lookBehind--
			}

			objNum, newPos := parseNumberBackward(data, lookBehind)
			if newPos < 0 || objNum < 0 || objNum > int64(^uint32(0)) {
				continue
			}

			ref := entity.NewRef(uint32(objNum), uint16(genNum))
			if _, ok := seen[ref]; ok {
				continue
			}
			seen[ref] = struct{}{}
			candidates = append(candidates, pageCandidate{
				ref:    ref,
				offset: uint64(newPos + 1),
			})
		}
	}

	slices.SortStableFunc(candidates, comparePageCandidates)

	entries := x.snapshotEntries()
	pageRefs := make([]entity.Ref, 0, len(candidates))
	for _, candidate := range candidates {
		// Prefer currently active xref entry generation for each object number.
		// Raw pattern scan can discover stale generations from incremental updates.
		if int(candidate.ref.Num()) < len(entries) {
			entry := entries[candidate.ref.Num()]
			if entry != nil && !entry.Free && entry.Type == repository.EntryTypeUncompressed {
				if entry.Generation != candidate.ref.Gen() {
					continue
				}
				x.mu.RLock()
				parsedObj, ok := x.cache[candidate.ref]
				x.mu.RUnlock()
				if !ok {
					var err error
					parsedObj, err = x.parseObjectAt(entry.Offset, candidate.ref)
					if err != nil {
						continue
					}
				}
				pageDict, dictOK := objectAsDict(parsedObj)
				if !dictOK || !isPageDict(pageDict) {
					continue
				}
				pageRefs = append(pageRefs, candidate.ref)
				continue
			}
		}

		// Fallback validation when entry metadata is missing: require a parsable Page dict.
		if !isLikelyObjectHeaderStart(data, int(candidate.offset)) {
			continue
		}
		obj, err := x.parseObjectAt(candidate.offset, candidate.ref)
		if err != nil {
			continue
		}
		dict, ok := objectAsDict(obj)
		if !ok || !isPageDict(dict) {
			continue
		}
		pageRefs = append(pageRefs, candidate.ref)
	}

	return pageRefs
}

func objectAsDict(obj entity.Object) (*entity.Dict, bool) {
	if dict, ok := obj.(*entity.Dict); ok {
		return dict, true
	}
	if streamObj, ok := obj.(*entity.Stream); ok {
		dict := streamObj.Dict()
		return dict, dict != nil
	}
	return nil, false
}

func (x *Table) catalogHasResolvablePages(catalog *entity.Dict) bool {
	if catalog == nil {
		return false
	}

	pagesRaw := catalog.GetRaw(entity.Name("/Pages"))
	if pagesRaw == nil {
		pagesRaw = catalog.GetRaw(entity.Name("Pages"))
	}
	switch raw := pagesRaw.(type) {
	case entity.Ref:
		obj, err := x.Fetch(raw)
		if err != nil {
			return false
		}
		pagesDict, ok := obj.(*entity.Dict)
		if !ok {
			return false
		}
		return x.pagesDictLooksValid(pagesDict) && x.pagesCountConsistentWithParentRefs(raw, pagesDict)
	case *entity.Dict:
		return x.pagesDictLooksValid(raw)
	}

	pagesVal := catalog.Get(entity.Name("/Pages"))
	if pagesVal == nil {
		pagesVal = catalog.Get(entity.Name("Pages"))
	}
	if pagesVal == nil {
		return false
	}

	switch v := pagesVal.(type) {
	case *entity.Dict:
		return x.pagesDictLooksValid(v)
	case entity.Ref:
		obj, err := x.Fetch(v)
		if err != nil {
			return false
		}
		pagesDict, ok := obj.(*entity.Dict)
		if !ok {
			return false
		}
		return x.pagesDictLooksValid(pagesDict) && x.pagesCountConsistentWithParentRefs(v, pagesDict)
	default:
		return false
	}
}

func (x *Table) pagesCountConsistentWithParentRefs(pagesRef entity.Ref, pagesDict *entity.Dict) bool {
	countVal := pagesDict.Get(entity.Name("/Count"))
	if countVal == nil {
		countVal = pagesDict.Get(entity.Name("Count"))
	}
	countObj, ok := countVal.(*entity.Integer)
	if !ok {
		return true
	}

	declaredCount := int(countObj.Value())
	if declaredCount <= 0 {
		return true
	}

	parentMentions := countParentRefMentions(x.stream, pagesRef)
	if parentMentions <= 0 {
		return true
	}

	return declaredCount >= parentMentions
}

func (x *Table) pagesDictLooksValid(dict *entity.Dict) bool {
	if !isPagesDict(dict) {
		return false
	}

	kidsVal := dict.Get(entity.Name("/Kids"))
	if kidsVal == nil {
		kidsVal = dict.Get(entity.Name("Kids"))
	}
	kids, ok := kidsVal.(*entity.Array)
	if !ok || kids.Len() == 0 {
		return false
	}

	if rawPageRefs := x.collectPageRefsFromRawPatterns(x.stream); len(rawPageRefs) > 0 {
		countVal := dict.Get(entity.Name("/Count"))
		if countVal == nil {
			countVal = dict.Get(entity.Name("Count"))
		}
		if countObj, ok := countVal.(*entity.Integer); ok {
			if int(countObj.Value()) > 0 && int(countObj.Value()) < len(rawPageRefs) {
				return false
			}
		}
	}

	for i := 0; i < kids.Len(); i++ {
		kid := kids.Get(i)
		switch v := kid.(type) {
		case *entity.Dict:
			if isPageDict(v) || isPagesDict(v) {
				return true
			}
		case entity.Ref:
			obj, err := x.Fetch(v)
			if err != nil {
				continue
			}
			kidDict, ok := obj.(*entity.Dict)
			if !ok {
				continue
			}
			if isPageDict(kidDict) || isPagesDict(kidDict) {
				return true
			}
		}
	}

	return false
}

func isPagesDict(dict *entity.Dict) bool {
	if dict == nil {
		return false
	}

	typeVal := dict.Get(entity.Name("/Type"))
	if typeVal == nil {
		typeVal = dict.Get(entity.Name("Type"))
	}
	if typeName, ok := typeVal.(entity.Name); ok {
		if typeName == entity.Name("Pages") || typeName == entity.Name("/Pages") {
			return true
		}
		if typeName == entity.Name("Page") || typeName == entity.Name("/Page") {
			return false
		}
	}

	return dict.Get(entity.Name("/Kids")) != nil || dict.Get(entity.Name("Kids")) != nil
}

func isPageDict(dict *entity.Dict) bool {
	if dict == nil {
		return false
	}

	typeVal := dict.Get(entity.Name("/Type"))
	if typeVal == nil {
		typeVal = dict.Get(entity.Name("Type"))
	}
	if typeName, ok := typeVal.(entity.Name); ok {
		if typeName == entity.Name("Page") || typeName == entity.Name("/Page") {
			return true
		}
		if typeName == entity.Name("Pages") || typeName == entity.Name("/Pages") {
			return false
		}
	}

	parentVal := dict.Get(entity.Name("/Parent"))
	if parentVal == nil {
		parentVal = dict.Get(entity.Name("Parent"))
	}
	contentsVal := dict.Get(entity.Name("/Contents"))
	if contentsVal == nil {
		contentsVal = dict.Get(entity.Name("Contents"))
	}
	mediaBoxVal := dict.Get(entity.Name("/MediaBox"))
	if mediaBoxVal == nil {
		mediaBoxVal = dict.Get(entity.Name("MediaBox"))
	}

	return parentVal != nil && (contentsVal != nil || mediaBoxVal != nil)
}

// tryRecoverUncompressedEntry scans raw PDF bytes for a missing indirect object header.
// This recovers malformed xref tables that miss valid "N G obj" entries.
func (x *Table) tryRecoverUncompressedEntry(ref entity.Ref, skipOffset uint64) bool {
	objNum := int(ref.Num())
	if objNum < 0 {
		return false
	}

	offset, gen, ok := x.findUncompressedObjectOffset(objNum, ref.Gen(), skipOffset)
	if !ok {
		return false
	}

	x.mu.Lock()
	if !x.ensureEntryIndex(objNum) {
		x.mu.Unlock()
		return false
	}
	x.entries[objNum] = &repository.XRefEntry{
		Offset:     offset,
		Generation: gen,
		Type:       repository.EntryTypeUncompressed,
		Free:       false,
	}
	x.mu.Unlock()

	return true
}

// findUncompressedObjectOffset finds "objNum gen obj" in the raw byte stream.
// It prefers the expected generation and falls back to the first matching header.
func (x *Table) findUncompressedObjectOffset(objNum int, expectedGen uint16, skipOffset uint64) (uint64, uint16, bool) {
	if objNum < 0 || len(x.stream) == 0 {
		return 0, 0, false
	}

	target := []byte(strconv.Itoa(objNum))
	searchPos := 0
	foundFallback := false
	var fallbackOffset uint64
	var fallbackGen uint16

	for searchPos < len(x.stream) {
		idxRel := bytes.Index(x.stream[searchPos:], target)
		if idxRel == -1 {
			break
		}
		idx := searchPos + idxRel
		searchPos = idx + len(target)

		if skipOffset > 0 && uint64(idx) == skipOffset {
			continue
		}
		if idx > 0 && isDigitByte(x.stream[idx-1]) {
			continue
		}
		if !isLikelyObjectHeaderStart(x.stream, idx) {
			continue
		}

		lexer := parser.NewLexerBytes(x.stream[idx:])

		tokenObjNum, err := lexer.NextToken()
		if err != nil || tokenObjNum.Type != parser.TokenNumber {
			continue
		}
		if parseInt64(tokenObjNum.Value) != int64(objNum) {
			continue
		}

		tokenGen, err := lexer.NextToken()
		if err != nil || tokenGen.Type != parser.TokenNumber {
			continue
		}
		genValue := parseInt64(tokenGen.Value)
		if genValue < 0 || genValue > 65535 {
			continue
		}
		gen := uint16(genValue)

		tokenObjKeyword, err := lexer.NextToken()
		if err != nil || tokenObjKeyword.Type != parser.TokenKeyword || tokenObjKeyword.Value != "obj" {
			continue
		}
		if x.findObjectEnd(x.stream, idx+3) == -1 {
			continue
		}

		if gen == expectedGen {
			return uint64(idx), gen, true
		}

		if !foundFallback {
			foundFallback = true
			fallbackOffset = uint64(idx)
			fallbackGen = gen
		}
	}

	if foundFallback {
		return fallbackOffset, fallbackGen, true
	}

	return 0, 0, false
}

func (x *Table) tryRecoverCompressedEntry(ref entity.Ref) bool {
	refNum := ref.Num()

	x.mu.Lock()
	if loc, ok := x.objStreamLocations[refNum]; ok {
		okSet := x.setRecoveredCompressedEntryLocked(refNum, loc)
		x.mu.Unlock()
		return okSet
	}
	alreadyBuilt := x.objStreamIndexBuilt
	if alreadyBuilt {
		x.mu.Unlock()
		return false
	}
	entriesSnapshot := make([]*repository.XRefEntry, len(x.entries))
	copy(entriesSnapshot, x.entries)
	x.mu.Unlock()

	locations := x.scanObjectStreamLocations(entriesSnapshot)

	x.mu.Lock()
	if x.objStreamLocations == nil {
		x.objStreamLocations = make(map[uint32]objectStreamLocation, len(locations))
	}
	for k, v := range locations {
		if _, exists := x.objStreamLocations[k]; !exists {
			x.objStreamLocations[k] = v
		}
	}
	x.objStreamIndexBuilt = true
	loc, ok := x.objStreamLocations[refNum]
	if !ok {
		x.mu.Unlock()
		return false
	}
	okSet := x.setRecoveredCompressedEntryLocked(refNum, loc)
	x.mu.Unlock()
	return okSet
}

func (x *Table) setRecoveredCompressedEntryLocked(refNum uint32, loc objectStreamLocation) bool {
	objNum := int(refNum)
	if objNum < 0 {
		return false
	}
	if !x.ensureEntryIndex(objNum) {
		return false
	}
	x.entries[objNum] = &repository.XRefEntry{
		Type:               repository.EntryTypeCompressed,
		Free:               false,
		ObjectStreamNumber: loc.streamNum,
		ObjectStreamIndex:  loc.index,
	}
	return true
}

func (x *Table) scanObjectStreamLocations(entries []*repository.XRefEntry) map[uint32]objectStreamLocation {
	locations := make(map[uint32]objectStreamLocation)
	for streamObjNum, entry := range entries {
		if entry == nil || entry.Free || entry.Type != repository.EntryTypeUncompressed {
			continue
		}

		ref := entity.NewRef(uint32(streamObjNum), entry.Generation)
		obj, err := x.parseObjectAt(entry.Offset, ref)
		if err != nil {
			continue
		}

		streamObj, ok := obj.(*entity.Stream)
		if !ok {
			continue
		}

		dict := streamObj.Dict()
		if dict == nil {
			continue
		}
		typeVal := dict.Get(entity.Name("/Type"))
		if typeVal != entity.Name("ObjStm") && typeVal != entity.Name("/ObjStm") {
			continue
		}

		nVal, ok := dict.Get(entity.Name("/N")).(*entity.Integer)
		if !ok || nVal.Value() <= 0 || nVal.Value() > maxXRefObjectNum {
			continue
		}
		firstVal, ok := dict.Get(entity.Name("/First")).(*entity.Integer)
		if !ok || firstVal.Value() < 0 {
			continue
		}

		decoded, err := pdfstream.NewFromEntity(streamObj).Decode()
		if err != nil {
			continue
		}

		firstOffset := int(firstVal.Value())
		count := int(nVal.Value())
		if firstOffset <= 0 || firstOffset > len(decoded) {
			continue
		}

		header := decoded[:firstOffset]
		lexer := parser.NewLexerBytes(header)

		for i := 0; i < count; i++ {
			objNumTok, err := lexer.NextToken()
			if err != nil || objNumTok.Type != parser.TokenNumber {
				break
			}
			offsetTok, err := lexer.NextToken()
			if err != nil || offsetTok.Type != parser.TokenNumber {
				break
			}

			objNum := parseInt64(objNumTok.Value)
			if objNum < 0 || objNum > int64(^uint32(0)) {
				continue
			}
			locRef := uint32(objNum)
			if _, exists := locations[locRef]; exists {
				continue
			}
			locations[locRef] = objectStreamLocation{
				streamNum: uint32(streamObjNum),
				index:     uint16(i),
			}
		}
	}
	return locations
}
