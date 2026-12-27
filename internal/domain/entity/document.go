// Package entity defines PDF document entities.
package entity

import (
	"io"
	"sync"
	"sync/atomic"

	"github.com/dh-kam/pdf-go/internal/domain/metadata"
)

// Document represents a PDF document.
type Document struct {
	mu                sync.RWMutex
	xref              XRef
	catalog           *Dict
	info              *Dict
	metadataDict      *Dict // Raw metadata stream dictionary
	parsedMetadata    *metadata.Metadata
	fileSize          int64
	cacheID           atomic.Uint64
	cachedPagesDict   *Dict
	pagesResolved     bool
	recoveryAttempted bool
	pageRefsCache     map[int]Object

	renderCacheMu sync.RWMutex
	renderCache   any
}

type catalogRecoveryXRef interface {
	RebuildCatalogByObjectScan() error
	GetCatalog() (*Dict, error)
}

type pageScanRecoveryXRef interface {
	RecoverPageRefsByObjectScan() ([]Ref, error)
}

type linearizedFallbackXRef interface {
	LinearizedPageCount() (int, bool)
}

type syntheticCatalogXRef interface {
	UsesSyntheticCatalog() bool
}

// NewDocument creates a new Document.
func NewDocument(xref XRef) *Document {
	d := &Document{
		xref: xref,
	}
	d.cacheID.Store(nextUniqueEntityID())
	return d
}

// CacheID returns a process-unique monotonic identifier for this Document.
func (d *Document) CacheID() uint64 {
	if d == nil {
		return 0
	}
	if id := d.cacheID.Load(); id != 0 {
		return id
	}
	id := nextUniqueEntityID()
	if d.cacheID.CompareAndSwap(0, id) {
		return id
	}
	return d.cacheID.Load()
}

// XRef returns the cross-reference table.
func (d *Document) XRef() XRef {
	return d.xref
}

// Catalog returns the document catalog.
func (d *Document) Catalog() *Dict {
	d.mu.RLock()
	catalog := d.catalog
	d.mu.RUnlock()
	return catalog
}

// SetCatalog sets the document catalog.
func (d *Document) SetCatalog(catalog *Dict) {
	d.mu.Lock()
	d.catalog = catalog
	d.cachedPagesDict = nil
	d.pagesResolved = false
	d.recoveryAttempted = false
	d.pageRefsCache = nil
	d.mu.Unlock()
}

// Info returns the document info dictionary.
func (d *Document) Info() *Dict {
	return d.info
}

// SetInfo sets the document info dictionary.
func (d *Document) SetInfo(info *Dict) {
	d.info = info
}

// Metadata returns the document metadata dictionary (raw stream).
func (d *Document) Metadata() *Dict {
	return d.metadataDict
}

// SetMetadata sets the document metadata dictionary (raw stream).
func (d *Document) SetMetadata(metadata *Dict) {
	d.metadataDict = metadata
}

// ParsedMetadata returns the parsed XMP metadata.
func (d *Document) ParsedMetadata() *metadata.Metadata {
	return d.parsedMetadata
}

// SetParsedMetadata sets the parsed XMP metadata.
func (d *Document) SetParsedMetadata(meta *metadata.Metadata) {
	d.parsedMetadata = meta
}

// SetFileSize sets the file size.
func (d *Document) SetFileSize(size int64) {
	d.fileSize = size
}

// FileSize returns the file size.
func (d *Document) FileSize() int64 {
	return d.fileSize
}

func (d *Document) tryRecoverCatalogLocked() bool {
	recoverable, ok := d.xref.(catalogRecoveryXRef)
	if !ok {
		return false
	}
	if err := recoverable.RebuildCatalogByObjectScan(); err != nil {
		return false
	}
	catalog, err := recoverable.GetCatalog()
	if err != nil || catalog == nil {
		return false
	}
	d.catalog = catalog
	d.cachedPagesDict = nil
	d.pagesResolved = false
	d.pageRefsCache = nil
	return true
}

func (d *Document) tryRecoverPagesByScanLocked(minCount int) (*Dict, bool) {
	if minCount > 2 {
		return nil, false
	}

	recoverable, ok := d.xref.(pageScanRecoveryXRef)
	if !ok {
		return nil, false
	}

	pageRefs, err := recoverable.RecoverPageRefsByObjectScan()
	if err != nil || len(pageRefs) == 0 || len(pageRefs) <= minCount+1 {
		return nil, false
	}

	kids := make([]Object, len(pageRefs))
	for i, ref := range pageRefs {
		kids[i] = ref
	}

	pagesDict := NewDict()
	pagesDict.Set(Name("/Type"), Name("Pages"))
	pagesDict.Set(Name("/Count"), NewInteger(int64(len(pageRefs))))
	pagesDict.Set(Name("/Kids"), NewArray(kids...))

	if d.catalog != nil {
		d.catalog.Set(Name("/Pages"), pagesDict)
	}
	d.cachedPagesDict = pagesDict
	d.pagesResolved = true
	d.pageRefsCache = nil

	return pagesDict, true
}

func (d *Document) tryRecoverSuspiciousPositivePagesCountLocked(pagesDict *Dict) (*Dict, bool) {
	if pagesDict == nil || d.recoveryAttempted {
		return nil, false
	}
	d.recoveryAttempted = true

	countVal := pagesDict.Get(Name("/Count"))
	if countVal == nil {
		countVal = pagesDict.Get(Name("Count"))
	}

	countObj, ok := countVal.(*Integer)
	if !ok {
		return nil, false
	}

	declaredCount := int(countObj.Value())
	if declaredCount <= 0 {
		return nil, false
	}

	// ISO 32000-1 §7.7.3 & Poppler Catalog.cc: a valid /Pages tree with resolvable
	// leaf pages must be honored even when unreferenced orphan /Type /Page objects
	// remain in the file (e.g. split/incrementally edited PDFs). Only scan raw
	// objects to expand a positive count when the catalog was synthetically rebuilt
	// or when the declared /Pages tree has zero resolvable leaf pages.
	useSynthetic := false
	if synth, ok := d.xref.(syntheticCatalogXRef); ok {
		useSynthetic = synth.UsesSyntheticCatalog()
	}
	if !useSynthetic {
		if leafCount, err := d.countLeafPages(pagesDict); err == nil && leafCount > 0 {
			return nil, false
		}
	}

	fallback, ok := d.xref.(linearizedFallbackXRef)
	if ok {
		if linearizedCount, hasLinearized := fallback.LinearizedPageCount(); hasLinearized && linearizedCount > declaredCount {
			return nil, false
		}
	}

	return d.tryRecoverPagesByScanLocked(declaredCount)
}

func (d *Document) blankPageFallbackCountLocked() (int, bool) {
	fallback, ok := d.xref.(linearizedFallbackXRef)
	if !ok {
		return 0, false
	}

	linearizedCount, ok := fallback.LinearizedPageCount()
	if !ok || linearizedCount <= 0 {
		return 0, false
	}

	pagesDict, err := d.resolvePagesDictLocked(false)
	if err != nil {
		return linearizedCount, true
	}

	currentCount := d.pageCountFromDict(pagesDict)
	if currentCount >= linearizedCount {
		return 0, false
	}

	return linearizedCount, true
}

func (d *Document) pageCountFromDict(pagesDict *Dict) int {
	if pagesDict == nil {
		return 0
	}

	countVal := pagesDict.Get(Name("/Count"))
	if countVal == nil {
		countVal = pagesDict.Get(Name("Count"))
	}
	if countObj, ok := countVal.(*Integer); ok && countObj.Value() > 0 {
		return int(countObj.Value())
	}

	count, err := d.countLeafPages(pagesDict)
	if err != nil {
		return 0
	}

	return count
}

func (d *Document) newBlankPlaceholderPage(index int) *Page {
	box := NewArray(
		NewInteger(0),
		NewInteger(0),
		NewInteger(0),
		NewInteger(0),
	)

	pageDict := NewDict()
	pageDict.Set(Name("/Type"), Name("Page"))
	pageDict.Set(Name("/MediaBox"), box)
	pageDict.Set(Name("/CropBox"), box.Clone())

	page := NewPage(d, pageDict, Ref{}, index)
	// Preserve explicit 0x0 placeholder dimensions (matching Poppler's null-page
	// size reporting for unresolvable linearized pages) without falling back to
	// default US Letter during MediaBox/CropBox parsing.
	page.mediaBox = [4]float64{0, 0, 0, 0}
	page.mediaBoxParsed = true
	page.cropBox = [4]float64{0, 0, 0, 0}
	page.cropBoxParsed = true
	return page
}

func (d *Document) resolvePagesDict(allowRecover bool) (*Dict, error) {
	d.mu.RLock()
	if d.pagesResolved && d.cachedPagesDict != nil {
		cached := d.cachedPagesDict
		d.mu.RUnlock()
		return cached, nil
	}
	d.mu.RUnlock()

	d.mu.Lock()
	defer d.mu.Unlock()
	return d.resolvePagesDictLocked(allowRecover)
}

func (d *Document) resolvePagesDictLocked(allowRecover bool) (*Dict, error) {
	if d.pagesResolved && d.cachedPagesDict != nil {
		return d.cachedPagesDict, nil
	}
	if d.catalog == nil {
		return nil, ErrCatalogNotFound
	}

	pagesRef := d.catalog.Get(Name("/Pages"))
	if pagesRef == nil {
		if allowRecover && d.tryRecoverCatalogLocked() {
			return d.resolvePagesDictLocked(false)
		}
		return nil, ErrPagesNotFound
	}

	switch v := pagesRef.(type) {
	case Ref:
		obj, err := d.xref.Fetch(v)
		if err != nil {
			if allowRecover && d.tryRecoverCatalogLocked() {
				return d.resolvePagesDictLocked(false)
			}
			return nil, err
		}
		pagesDict, ok := obj.(*Dict)
		if !ok {
			return nil, ErrInvalidPagesType
		}
		if allowRecover {
			if recovered, ok := d.tryRecoverSuspiciousPositivePagesCountLocked(pagesDict); ok {
				return recovered, nil
			}
		}
		if allowRecover {
			d.cachedPagesDict = pagesDict
			d.pagesResolved = true
		}
		return pagesDict, nil
	case *Dict:
		if allowRecover {
			if recovered, ok := d.tryRecoverSuspiciousPositivePagesCountLocked(v); ok {
				return recovered, nil
			}
		}
		if allowRecover {
			d.cachedPagesDict = v
			d.pagesResolved = true
		}
		return v, nil
	default:
		return nil, ErrInvalidPagesType
	}
}

// PageCount returns the number of pages in the document.
func (d *Document) PageCount() (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.pageCountLocked()
}

func (d *Document) pageCountLocked() (int, error) {
	if fallbackCount, ok := d.blankPageFallbackCountLocked(); ok {
		return fallbackCount, nil
	}

	pagesDict, err := d.resolvePagesDictLocked(true)
	if err != nil {
		return 0, err
	}

	// Get /Count from Pages dictionary
	countVal := pagesDict.Get(Name("/Count"))
	if countVal == nil {
		// Count may not be present, need to count leaf pages
		count, err := d.countLeafPages(pagesDict)
		if err != nil {
			return 0, err
		}
		// Page-scan recovery can mutate XRef caches; only use it when the
		// resolved tree yields no usable count.
		if count <= 0 {
			if _, ok := d.tryRecoverPagesByScanLocked(count); ok {
				return d.pageCountLocked()
			}
		}
		return count, nil
	}

	count, ok := countVal.(*Integer)
	if !ok {
		return 0, ErrInvalidCountType
	}

	resolvedCount := int(count.Value())
	if resolvedCount <= 0 {
		if _, ok := d.tryRecoverPagesByScanLocked(resolvedCount); ok {
			return d.pageCountLocked()
		}
	}

	return resolvedCount, nil
}

const maxPageTreeDepth = 128

// countLeafPages counts leaf pages by traversing the page tree.
func (d *Document) countLeafPages(pagesDict *Dict) (int, error) {
	return d.countLeafPagesBounded(pagesDict, make(map[*Dict]struct{}), 0)
}

func (d *Document) countLeafPagesBounded(pagesDict *Dict, visited map[*Dict]struct{}, depth int) (int, error) {
	if pagesDict == nil || depth > maxPageTreeDepth {
		return 0, ErrInvalidPagesType
	}
	if _, seen := visited[pagesDict]; seen {
		return 0, ErrInvalidPagesType
	}
	visited[pagesDict] = struct{}{}
	defer delete(visited, pagesDict)

	kidsVal := pagesDict.Get(Name("/Kids"))
	if kidsVal == nil {
		return 0, ErrKidsNotFound
	}

	kids, ok := kidsVal.(*Array)
	if !ok {
		return 0, ErrInvalidKidsType
	}

	count := 0
	for i := 0; i < kids.Len(); i++ {
		kidRef := kids.Get(i)
		if kidRef == nil {
			continue
		}

		var kidDict *Dict
		switch v := kidRef.(type) {
		case Ref:
			obj, err := d.xref.Fetch(v)
			if err != nil {
				continue
			}
			var ok bool
			kidDict, ok = obj.(*Dict)
			if !ok {
				continue
			}
		case *Dict:
			kidDict = v
		default:
			continue
		}

		// Check if this is a Page or Pages node
		typeVal := kidDict.Get(Name("/Type"))
		if typeVal == nil {
			continue
		}

		typeName, ok := typeVal.(Name)
		if !ok {
			continue
		}

		if typeName == "Page" {
			count++
		} else if typeName == "Pages" {
			subCount, err := d.countLeafPagesBounded(kidDict, visited, depth+1)
			if err != nil {
				continue
			}
			count += subCount
		}
	}

	return count, nil
}

// Document errors.
var (
	ErrCatalogNotFound  = &PDFError{Op: "document_catalog", Err: ErrNotFound, Type: ErrTypeInvalid}
	ErrPagesNotFound    = &PDFError{Op: "document_pages", Err: ErrNotFound, Type: ErrTypeInvalid}
	ErrKidsNotFound     = &PDFError{Op: "document_kids", Err: ErrNotFound, Type: ErrTypeInvalid}
	ErrInvalidPagesType = &PDFError{Op: "document_pages", Err: ErrInvalid, Type: ErrTypeInvalid}
	ErrInvalidKidsType  = &PDFError{Op: "document_kids", Err: ErrInvalid, Type: ErrTypeInvalid}
	ErrInvalidCountType = &PDFError{Op: "document_count", Err: ErrInvalid, Type: ErrTypeInvalid}
)

// PDFError is a base error type for PDF operations.
type PDFError struct {
	Err  error
	Op   string
	Type ErrorType
}

// Error returns the error message.
func (e *PDFError) Error() string {
	if e.Err == nil {
		return e.Op
	}
	return e.Op + ": " + e.Err.Error()
}

// Unwrap returns the wrapped error.
func (e *PDFError) Unwrap() error {
	return e.Err
}

// Error types.
var (
	ErrNotFound = &basicError{"not found"}
	ErrInvalid  = &basicError{"invalid"}
)

type basicError struct {
	msg string
}

// Error returns the error message.
func (e *basicError) Error() string {
	return e.msg
}

// ErrorType represents the category of an error.
type ErrorType int

const (
	// ErrTypeInvalid indicates invalid input or state.
	ErrTypeInvalid ErrorType = iota
	// ErrTypeNotFound indicates a requested entity was not found.
	ErrTypeNotFound
	// ErrTypeEncryption indicates encryption/decryption failures.
	ErrTypeEncryption
	// ErrTypeFont indicates font processing failures.
	ErrTypeFont
	// ErrTypeRendering indicates rendering pipeline failures.
	ErrTypeRendering
)

// GetOrInitRenderCache returns the document-scoped render cache, initializing
// it atomically with init if not yet created. The cache is released by Close().
func (d *Document) GetOrInitRenderCache(init func() any) any {
	if d == nil {
		return nil
	}
	d.renderCacheMu.RLock()
	cached := d.renderCache
	d.renderCacheMu.RUnlock()
	if cached != nil {
		return cached
	}
	if init == nil {
		return nil
	}
	d.renderCacheMu.Lock()
	defer d.renderCacheMu.Unlock()
	if d.renderCache == nil {
		d.renderCache = init()
	}
	return d.renderCache
}

// Close closes the document and releases resources.
func (d *Document) Close() error {
	d.renderCacheMu.Lock()
	rc := d.renderCache
	d.renderCache = nil
	d.renderCacheMu.Unlock()
	if closer, ok := rc.(io.Closer); ok {
		_ = closer.Close()
	}
	// If we have a Closer, close it
	if closer, ok := d.xref.(io.Closer); ok {
		return closer.Close()
	}
	return nil
}

// GetPage returns the page at the specified index (0-based).
func (d *Document) GetPage(index int) (*Page, error) {
	d.mu.RLock()
	if d.pagesResolved && d.pageRefsCache != nil {
		if cachedRef, ok := d.pageRefsCache[index]; ok {
			d.mu.RUnlock()
			return d.buildPageFromObject(cachedRef, index)
		}
	}
	d.mu.RUnlock()

	d.mu.Lock()
	if fallbackCount, ok := d.blankPageFallbackCountLocked(); ok {
		d.mu.Unlock()
		if index < 0 || index >= fallbackCount {
			return nil, ErrPageNotFound
		}
		return d.newBlankPlaceholderPage(index), nil
	}

	pagesDict, err := d.resolvePagesDictLocked(true)
	if err != nil {
		d.mu.Unlock()
		return nil, err
	}

	if d.pageRefsCache != nil {
		if cachedRef, ok := d.pageRefsCache[index]; ok {
			d.mu.Unlock()
			return d.buildPageFromObject(cachedRef, index)
		}
	}
	d.mu.Unlock()

	// Traverse page tree to find the page at index (read-only after pagesDict resolved).
	pageRef, err := d.findPageAtIndex(pagesDict, index)
	if err != nil {
		return nil, err
	}

	d.mu.Lock()
	if d.cachedPagesDict == pagesDict {
		if d.pageRefsCache == nil {
			d.pageRefsCache = make(map[int]Object)
		}
		d.pageRefsCache[index] = pageRef
	}
	d.mu.Unlock()

	return d.buildPageFromObject(pageRef, index)
}

func (d *Document) buildPageFromObject(pageRef Object, index int) (*Page, error) {
	var pageDict *Dict
	var pageRefVal Ref

	switch v := pageRef.(type) {
	case Ref:
		pageRefVal = v
		obj, err := d.xref.Fetch(v)
		if err != nil {
			return nil, err
		}
		var ok bool
		pageDict, ok = obj.(*Dict)
		if !ok {
			return nil, ErrInvalidPageType
		}
	case *Dict:
		pageDict = v
		pageRefVal = Ref{} // Zero ref for inline dictionaries
	default:
		return nil, ErrInvalidPageType
	}

	// Create Page object
	return NewPage(d, pageDict, pageRefVal, index), nil
}

// findPageAtIndex finds the page reference at the given index by traversing the page tree.
func (d *Document) findPageAtIndex(pagesDict *Dict, index int) (Object, error) {
	return d.findPageAtIndexBounded(pagesDict, index, make(map[*Dict]struct{}), 0)
}

func (d *Document) findPageAtIndexBounded(pagesDict *Dict, index int, visited map[*Dict]struct{}, depth int) (Object, error) {
	if pagesDict == nil || index < 0 || depth > maxPageTreeDepth {
		return nil, ErrPageNotFound
	}
	if _, seen := visited[pagesDict]; seen {
		return nil, ErrInvalidPagesType
	}
	visited[pagesDict] = struct{}{}
	defer delete(visited, pagesDict)

	// Get Kids array
	kidsVal := pagesDict.Get(Name("/Kids"))
	if kidsVal == nil {
		return nil, ErrKidsNotFound
	}

	kids, ok := kidsVal.(*Array)
	if !ok {
		return nil, ErrInvalidKidsType
	}

	// Track current index as we traverse
	currentIndex := 0

	// First, check if this is a leaf node (Pages node with direct Page children)
	for i := 0; i < kids.Len(); i++ {
		kidRef := kids.Get(i)
		if kidRef == nil {
			continue
		}

		// Fetch kid dictionary
		var kidDict *Dict
		switch v := kidRef.(type) {
		case Ref:
			obj, err := d.xref.Fetch(v)
			if err != nil {
				continue
			}
			var ok bool
			kidDict, ok = obj.(*Dict)
			if !ok {
				continue
			}
		case *Dict:
			kidDict = v
		default:
			continue
		}

		// Check type
		typeVal := kidDict.Get(Name("/Type"))
		if typeVal == nil {
			// Might be a leaf page without explicit Type
			typeVal = kidDict.Get(Name("/Contents"))
		}

		if typeVal != nil {
			typeName, ok := typeVal.(Name)
			if ok && typeName == "Pages" {
				// This is a Pages node - check Count
				countVal := kidDict.Get(Name("Count"))
				if countVal != nil {
					if count, ok := countVal.(*Integer); ok {
						pagesInSubtree := int(count.Value())
						if pagesInSubtree < 0 {
							continue
						}
						// Check if the desired page is in this subtree
						if index < currentIndex+pagesInSubtree {
							// Recurse into this subtree
							subIndex := index - currentIndex
							return d.findPageAtIndexBounded(kidDict, subIndex, visited, depth+1)
						}
						// Skip this subtree
						currentIndex += pagesInSubtree
						continue
					}
				}
				// No Count - recurse
				subRef, err := d.findPageAtIndexBounded(kidDict, index-currentIndex, visited, depth+1)
				if err == nil {
					return subRef, nil
				}
				// Continue to next kid
				continue
			}
		}

		// This is a Page node or leaf node
		if currentIndex == index {
			return kidRef, nil
		}
		currentIndex++
	}

	return nil, ErrPageNotFound
}

// ErrPageNotFound is returned when a page index is out of range.
var ErrPageNotFound = &PDFError{Op: "document_page", Err: ErrNotFound, Type: ErrTypeInvalid}

// ErrInvalidPageType is returned when a page is not a dictionary.
var ErrInvalidPageType = &PDFError{Op: "document_page", Err: ErrInvalid, Type: ErrTypeInvalid}
