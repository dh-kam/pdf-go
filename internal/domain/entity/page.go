// Package entity defines PDF page entities.
package entity

import (
	stderrors "errors"
	"sync"
	"sync/atomic"

	pdferrors "github.com/dh-kam/pdf-go/internal/domain/errors"
)

// Page represents a PDF page.
type Page struct {
	mu             sync.RWMutex
	resources      *Dict
	dict           *Dict
	doc            *Document
	annotations    []*Annotation
	contents       []Object
	mediaBox       [4]float64
	cropBox        [4]float64
	index          int
	rotate         int
	ref            Ref
	mediaBoxParsed bool
	cropBoxParsed  bool
	rotateParsed   bool
	cacheID        atomic.Uint64
}

// NewPage creates a new Page.
func NewPage(doc *Document, dict *Dict, ref Ref, index int) *Page {
	p := &Page{
		doc:   doc,
		dict:  dict,
		ref:   ref,
		index: index,
	}
	p.cacheID.Store(nextUniqueEntityID())
	return p
}

// NewTestPage creates a minimal page for testing purposes.
func NewTestPage() *Page {
	p := &Page{
		dict:     NewDict(),
		contents: []Object{},
	}
	p.cacheID.Store(nextUniqueEntityID())
	return p
}

// CacheID returns a process-unique monotonic identifier for this Page.
func (p *Page) CacheID() uint64 {
	if p == nil {
		return 0
	}
	if id := p.cacheID.Load(); id != 0 {
		return id
	}
	id := nextUniqueEntityID()
	if p.cacheID.CompareAndSwap(0, id) {
		return id
	}
	return p.cacheID.Load()
}

// Document returns the parent document.
func (p *Page) Document() *Document {
	return p.doc
}

// Dict returns the page dictionary.
func (p *Page) Dict() *Dict {
	return p.dict
}

// Ref returns the indirect reference to this page.
func (p *Page) Ref() Ref {
	return p.ref
}

// Index returns the page index (0-based).
func (p *Page) Index() int {
	return p.index
}

// MediaBox returns the media box rectangle [x1, y1, x2, y2].
func (p *Page) MediaBox() [4]float64 {
	if p == nil {
		return [4]float64{0, 0, 612, 792}
	}
	p.mu.RLock()
	if p.mediaBoxParsed {
		box := p.mediaBox
		p.mu.RUnlock()
		return box
	}
	p.mu.RUnlock()

	p.mu.Lock()
	defer p.mu.Unlock()
	return p.mediaBoxLocked()
}

func (p *Page) mediaBoxLocked() [4]float64 {
	if !p.mediaBoxParsed {
		p.parseMediaBox()
	}
	return p.mediaBox
}

// parseMediaBox parses the media box from the page dictionary and its /Parent chain.
// Matches upstream Poppler PageAttrs::PageAttrs + PageAttrs::readBox (Page.cc:112-262):
// defaults to US Letter [0, 0, 612, 792] when missing or invalid (including [0, 0, 0, 0]).
func (p *Page) parseMediaBox() {
	p.mediaBoxParsed = true
	if box, ok := p.readInheritedBox(Name("MediaBox")); ok {
		p.mediaBox = box
		return
	}
	// Default to US Letter size (in points)
	p.mediaBox = [4]float64{0, 0, 612, 792}
}

// CropBox returns the crop box rectangle clipped to MediaBox.
func (p *Page) CropBox() [4]float64 {
	if p == nil {
		return [4]float64{0, 0, 612, 792}
	}
	p.mu.RLock()
	if p.cropBoxParsed {
		box := p.cropBox
		p.mu.RUnlock()
		return box
	}
	p.mu.RUnlock()

	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.cropBoxParsed {
		p.parseCropBox()
	}
	return p.cropBox
}

// parseCropBox parses the crop box from the page dictionary and its /Parent chain,
// clamping its dimensions and coordinates to MediaBox.
// Matches upstream Poppler PageAttrs::PageAttrs (Page.cc:144-161) and
// Page::Page -> PageAttrs::clipBoxes -> PDFRectangle::clipTo (Page.cc:200-206, 283;
// PDFRectangle.h:56-78).
func (p *Page) parseCropBox() {
	p.cropBoxParsed = true
	mediaBox := p.mediaBoxLocked()

	cropBox, haveCropBox := p.readInheritedBox(Name("CropBox"))
	if !haveCropBox {
		p.cropBox = mediaBox
		return
	}

	// CropBox cannot be bigger than MediaBox (Poppler Page.cc:151-161).
	if cropBox[2]-cropBox[0] > mediaBox[2]-mediaBox[0] {
		cropBox[0] = mediaBox[0]
		cropBox[2] = mediaBox[2]
	}
	if cropBox[3]-cropBox[1] > mediaBox[3]-mediaBox[1] {
		cropBox[1] = mediaBox[1]
		cropBox[3] = mediaBox[3]
	}

	// Clip CropBox to MediaBox (Poppler PageAttrs::clipBoxes / PDFRectangle::clipTo).
	p.cropBox = clipRectTo(cropBox, mediaBox)
}

// readInheritedBox walks from the page dictionary up through /Parent nodes and
// returns the first valid box matching Poppler PageAttrs::readBox semantics.
func (p *Page) readInheritedBox(key Name) ([4]float64, bool) {
	if p == nil || p.dict == nil {
		return [4]float64{}, false
	}

	cur := p.dict
	seen := map[*Dict]struct{}{}

	for cur != nil {
		if _, ok := seen[cur]; ok {
			return [4]float64{}, false
		}
		seen[cur] = struct{}{}

		if box, ok := p.readBoxFromDict(cur, key); ok {
			return box, true
		}

		parentVal := cur.Get(Name("Parent"))
		if parentVal == nil {
			return [4]float64{}, false
		}

		switch v := parentVal.(type) {
		case *Dict:
			cur = v
		case Ref:
			if p.doc == nil || p.doc.XRef() == nil {
				return [4]float64{}, false
			}
			obj, err := p.doc.XRef().Fetch(v)
			if err != nil {
				return [4]float64{}, false
			}
			parentDict, ok := obj.(*Dict)
			if !ok {
				return [4]float64{}, false
			}
			cur = parentDict
		default:
			return [4]float64{}, false
		}
	}

	return [4]float64{}, false
}

// readBoxFromDict parses a 4-number PDF rectangle from dict[key], rejecting
// non-numeric elements and all-zero [0,0,0,0] rectangles and normalizing
// x1 <= x2, y1 <= y2 (Poppler PageAttrs::readBox, Page.cc:208-262).
func (p *Page) readBoxFromDict(dict *Dict, key Name) ([4]float64, bool) {
	val := dict.Get(key)
	if val == nil {
		return [4]float64{}, false
	}
	if ref, ok := val.(Ref); ok {
		if p.doc == nil || p.doc.XRef() == nil {
			return [4]float64{}, false
		}
		resolved, err := p.doc.XRef().Fetch(ref)
		if err != nil {
			return [4]float64{}, false
		}
		val = resolved
	}

	arr, ok := val.(*Array)
	if !ok || arr.Len() != 4 {
		return [4]float64{}, false
	}

	var box [4]float64
	for i := 0; i < 4; i++ {
		elem := arr.Get(i)
		if ref, isRef := elem.(Ref); isRef {
			if p.doc == nil || p.doc.XRef() == nil {
				return [4]float64{}, false
			}
			resolved, err := p.doc.XRef().Fetch(ref)
			if err != nil {
				return [4]float64{}, false
			}
			elem = resolved
		}
		switch v := elem.(type) {
		case *Integer:
			box[i] = float64(v.Value())
		case *Real:
			box[i] = v.Value()
		default:
			return [4]float64{}, false
		}
	}

	if box[0] == 0 && box[1] == 0 && box[2] == 0 && box[3] == 0 {
		return [4]float64{}, false
	}
	if box[0] > box[2] {
		box[0], box[2] = box[2], box[0]
	}
	if box[1] > box[3] {
		box[1], box[3] = box[3], box[1]
	}
	return box, true
}

// clipRectTo clips box coordinates to limit (Poppler PDFRectangle::clipTo).
func clipRectTo(box, limit [4]float64) [4]float64 {
	if box[0] < limit[0] {
		box[0] = limit[0]
	} else if box[0] > limit[2] {
		box[0] = limit[2]
	}
	if box[2] < limit[0] {
		box[2] = limit[0]
	} else if box[2] > limit[2] {
		box[2] = limit[2]
	}
	if box[1] < limit[1] {
		box[1] = limit[1]
	} else if box[1] > limit[3] {
		box[1] = limit[3]
	}
	if box[3] < limit[1] {
		box[3] = limit[1]
	} else if box[3] > limit[3] {
		box[3] = limit[3]
	}
	return box
}

// Rotate returns the page rotation in degrees.
func (p *Page) Rotate() int {
	if p == nil {
		return 0
	}
	p.mu.RLock()
	if p.rotateParsed {
		rot := p.rotate
		p.mu.RUnlock()
		return rot
	}
	p.mu.RUnlock()

	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.rotateParsed {
		p.parseRotate()
		p.rotateParsed = true
	}
	return p.rotate
}

// parseRotate parses the rotation from the page dictionary.
func (p *Page) parseRotate() {
	rotateVal := p.inheritedValue(Name("Rotate"))
	if rotateVal == nil {
		return
	}

	rotate, ok := rotateVal.(*Integer)
	if !ok {
		return
	}

	// Normalize to 0, 90, 180, 270
	angle := int(rotate.Value()) % 360
	if angle < 0 {
		angle += 360
	}

	// Round to nearest 90 degrees
	switch {
	case angle < 45:
		p.rotate = 0
	case angle < 135:
		p.rotate = 90
	case angle < 225:
		p.rotate = 180
	case angle < 315:
		p.rotate = 270
	default:
		p.rotate = 0
	}
}

// Resources returns the page resources dictionary.
func (p *Page) Resources() (*Dict, error) {
	if p == nil {
		return NewDict(), nil
	}
	p.mu.RLock()
	if p.resources != nil {
		res := p.resources
		p.mu.RUnlock()
		return res, nil
	}
	p.mu.RUnlock()

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.resources == nil {
		resourcesVal := p.inheritedValue(Name("Resources"))
		if resourcesVal == nil {
			p.resources = NewDict()
			return p.resources, nil
		}

		switch v := resourcesVal.(type) {
		case Ref:
			if p.doc == nil || p.doc.XRef() == nil {
				return nil, pdferrors.Invalid("page_resources", nil)
			}
			obj, err := p.doc.XRef().Fetch(v)
			if err != nil {
				return nil, pdferrors.IO("page_resources", err)
			}
			resources, ok := obj.(*Dict)
			if !ok {
				return nil, pdferrors.Invalid("page_resources", nil)
			}
			p.resources = resources
		case *Dict:
			p.resources = v
		default:
			p.resources = NewDict()
		}
	}

	return p.resources, nil
}

// inheritedValue resolves page tree inheritable attributes from the page
// dictionary and its parent /Pages nodes.
func (p *Page) inheritedValue(key Name) Object {
	if p == nil || p.dict == nil {
		return nil
	}

	cur := p.dict
	seen := map[*Dict]struct{}{}

	for cur != nil {
		if _, ok := seen[cur]; ok {
			return nil
		}
		seen[cur] = struct{}{}

		if v := cur.Get(key); v != nil {
			return v
		}

		parentVal := cur.Get(Name("Parent"))
		if parentVal == nil {
			return nil
		}

		switch v := parentVal.(type) {
		case *Dict:
			cur = v
		case Ref:
			if p.doc == nil || p.doc.XRef() == nil {
				return nil
			}
			obj, err := p.doc.XRef().Fetch(v)
			if err != nil {
				return nil
			}
			parentDict, ok := obj.(*Dict)
			if !ok {
				return nil
			}
			cur = parentDict
		default:
			return nil
		}
	}

	return nil
}

// Contents returns the page content streams.
func (p *Page) Contents() ([]Object, error) {
	if p == nil {
		return []Object{}, nil
	}
	p.mu.RLock()
	if p.contents != nil {
		c := p.contents
		p.mu.RUnlock()
		return c, nil
	}
	p.mu.RUnlock()

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.contents == nil {
		if p.dict == nil {
			p.contents = []Object{}
			return p.contents, nil
		}
		contentsVal := p.dict.Get(Name("Contents"))
		if contentsVal == nil {
			p.contents = []Object{}
			return p.contents, nil
		}

		switch v := contentsVal.(type) {
		case Ref:
			if p.doc == nil || p.doc.XRef() == nil {
				p.contents = []Object{}
				return p.contents, nil
			}
			obj, err := p.doc.XRef().Fetch(v)
			if err != nil {
				// Keep rendering best-effort when one content stream ref is stale.
				if isNotFoundFetchError(err) {
					p.contents = []Object{}
					return p.contents, nil
				}
				return nil, pdferrors.IO("page_contents", err)
			}
			p.contents = []Object{obj}
		case *Stream:
			p.contents = []Object{v}
		case *Array:
			resolved := make([]Object, 0, v.Len())
			for i := 0; i < v.Len(); i++ {
				elem := v.Get(i)
				if ref, ok := elem.(Ref); ok {
					if p.doc == nil || p.doc.XRef() == nil {
						continue
					}
					obj, err := p.doc.XRef().Fetch(ref)
					if err != nil {
						if isNotFoundFetchError(err) {
							continue
						}
						return nil, pdferrors.IO("page_contents", err)
					}
					resolved = append(resolved, obj)
				} else {
					resolved = append(resolved, elem)
				}
			}
			p.contents = resolved
		case *Dict:
			p.contents = []Object{v}
		default:
			p.contents = []Object{}
		}
	}

	return p.contents, nil
}

func isNotFoundFetchError(err error) bool {
	var pdfErr *pdferrors.PDFError
	return stderrors.As(err, &pdfErr) && pdfErr.Type == pdferrors.ErrTypeNotFound
}

// GetContent returns the first content stream for the page.
// Returns nil if there is no content.
func (p *Page) GetContent() Object {
	contents, err := p.Contents()
	if err != nil || len(contents) == 0 {
		return nil
	}
	return contents[0]
}

// Annotations returns the page annotations.
func (p *Page) Annotations() ([]*Annotation, error) {
	if p == nil {
		return []*Annotation{}, nil
	}
	p.mu.RLock()
	if p.annotations != nil {
		annots := p.annotations
		p.mu.RUnlock()
		return annots, nil
	}
	p.mu.RUnlock()

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.annotations == nil {
		if p.dict == nil {
			p.annotations = []*Annotation{}
			return p.annotations, nil
		}
		annotsVal := p.dict.Get(Name("Annots"))
		if annotsVal == nil {
			p.annotations = []*Annotation{}
			return p.annotations, nil
		}
		if ref, ok := annotsVal.(Ref); ok && p.doc != nil && p.doc.XRef() != nil {
			if resolved, err := p.doc.XRef().Fetch(ref); err == nil {
				annotsVal = resolved
			}
		}

		annotsArray, ok := annotsVal.(*Array)
		if !ok {
			p.annotations = []*Annotation{}
			return p.annotations, nil
		}

		annots := make([]*Annotation, 0, annotsArray.Len())
		for i := 0; i < annotsArray.Len(); i++ {
			elem := annotsArray.Get(i)
			var annotDict *Dict

			switch v := elem.(type) {
			case Ref:
				if p.doc == nil || p.doc.XRef() == nil {
					continue
				}
				obj, err := p.doc.XRef().Fetch(v)
				if err != nil {
					continue
				}
				annotDict, ok = obj.(*Dict)
				if !ok {
					continue
				}
			case *Dict:
				annotDict = v
			default:
				continue
			}

			annots = append(annots, NewAnnotation(annotDict))
		}
		p.annotations = annots
	}

	return p.annotations, nil
}

// Width returns the page width in points.
func (p *Page) Width() float64 {
	box := p.MediaBox()
	return box[2] - box[0]
}

// Height returns the page height in points.
func (p *Page) Height() float64 {
	box := p.MediaBox()
	return box[3] - box[1]
}

// Annotation represents a PDF annotation.
type Annotation struct {
	dict *Dict
}

// NewAnnotation creates a new Annotation.
func NewAnnotation(dict *Dict) *Annotation {
	return &Annotation{dict: dict}
}

// Dict returns the annotation dictionary.
func (a *Annotation) Dict() *Dict {
	return a.dict
}

// Type returns the annotation type.
func (a *Annotation) Type() Name {
	if a == nil || a.dict == nil {
		return ""
	}
	typeVal := a.dict.Get(Name("Subtype"))
	if typeVal == nil {
		return ""
	}
	if name, ok := typeVal.(Name); ok {
		return name
	}
	return ""
}

// Contents returns the annotation contents.
func (a *Annotation) Contents() string {
	if a == nil || a.dict == nil {
		return ""
	}
	contentsVal := a.dict.Get(Name("Contents"))
	if contentsVal == nil {
		return ""
	}
	if str, ok := contentsVal.(*String); ok {
		return str.Value()
	}
	return ""
}

// Rect returns the annotation rectangle [x1, y1, x2, y2].
func (a *Annotation) Rect() [4]float64 {
	if a == nil || a.dict == nil {
		return [4]float64{}
	}
	rectVal := a.dict.Get(Name("Rect"))
	if rectVal == nil {
		return [4]float64{}
	}

	rectArr, ok := rectVal.(*Array)
	if !ok || rectArr.Len() != 4 {
		return [4]float64{}
	}

	var rect [4]float64
	for i := 0; i < 4; i++ {
		elem := rectArr.Get(i)
		switch v := elem.(type) {
		case *Integer:
			rect[i] = float64(v.Value())
		case *Real:
			rect[i] = v.Value()
		}
	}

	return rect
}
