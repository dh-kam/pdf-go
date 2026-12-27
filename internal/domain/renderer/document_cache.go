package renderer

import (
	"container/list"
	"sync"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
)

const (
	defaultDocFontCacheMaxEntries   = 256
	defaultDocStreamCacheMaxBytes   = 32 << 20
	defaultDocStreamMaxEntryBytes   = maxCachedDecodedStreamBytes
	defaultDocFormCacheMaxEntries   = 128
	defaultDocFormCacheMaxBytes     = 32 << 20
	estimatedBytesPerCachedOperator = 96
)

// DocumentRenderCache holds thread-safe, bounded caches scoped to a single
// *entity.Document lifetime (released when Document.Close() runs).
type DocumentRenderCache struct {
	fontMu     sync.Mutex
	fontMap    map[*entity.Dict]*list.Element
	fontOrder  *list.List
	fontMaxLen int

	streamMu       sync.Mutex
	streamMap      map[uint64]*list.Element
	streamOrder    *list.List
	streamBytes    int64
	streamMaxBytes int64

	formMu       sync.Mutex
	formMap      map[uint64]*list.Element
	formOrder    *list.List
	formBytes    int64
	formMaxBytes int64
	formMaxLen   int
}

type docFontEntry struct {
	dict *entity.Dict
	font entity.Font
}

type docStreamEntry struct {
	id   uint64
	data []byte
}

type docFormEntry struct {
	id   uint64
	ops  []Operator
	size int64
}

// NewDocumentRenderCache creates a new bounded document-scoped cache.
func NewDocumentRenderCache() *DocumentRenderCache {
	return &DocumentRenderCache{
		fontMap:        make(map[*entity.Dict]*list.Element, 32),
		fontOrder:      list.New(),
		fontMaxLen:     defaultDocFontCacheMaxEntries,
		streamMap:      make(map[uint64]*list.Element, 64),
		streamOrder:    list.New(),
		streamMaxBytes: defaultDocStreamCacheMaxBytes,
		formMap:        make(map[uint64]*list.Element, 32),
		formOrder:      list.New(),
		formMaxBytes:   defaultDocFormCacheMaxBytes,
		formMaxLen:     defaultDocFormCacheMaxEntries,
	}
}

// Close clears all cached fonts, decoded streams, and parsed form operators.
func (c *DocumentRenderCache) Close() error {
	if c == nil {
		return nil
	}
	c.fontMu.Lock()
	clear(c.fontMap)
	c.fontOrder.Init()
	c.fontMu.Unlock()

	c.streamMu.Lock()
	clear(c.streamMap)
	c.streamOrder.Init()
	c.streamBytes = 0
	c.streamMu.Unlock()

	c.formMu.Lock()
	clear(c.formMap)
	c.formOrder.Init()
	c.formBytes = 0
	c.formMu.Unlock()
	return nil
}

// GetFont retrieves a resolved font for the given font dictionary.
func (c *DocumentRenderCache) GetFont(dict *entity.Dict) (entity.Font, bool) {
	if c == nil || dict == nil {
		return nil, false
	}
	c.fontMu.Lock()
	elem, ok := c.fontMap[dict]
	if !ok {
		c.fontMu.Unlock()
		return nil, false
	}
	c.fontOrder.MoveToFront(elem)
	font := elem.Value.(*docFontEntry).font
	c.fontMu.Unlock()
	return font, true
}

// SetFont stores a resolved font for the given font dictionary.
func (c *DocumentRenderCache) SetFont(dict *entity.Dict, font entity.Font) {
	if c == nil || dict == nil || font == nil {
		return
	}
	c.fontMu.Lock()
	if elem, ok := c.fontMap[dict]; ok {
		elem.Value.(*docFontEntry).font = font
		c.fontOrder.MoveToFront(elem)
		c.fontMu.Unlock()
		return
	}
	if len(c.fontMap) >= c.fontMaxLen {
		if back := c.fontOrder.Back(); back != nil {
			entry := c.fontOrder.Remove(back).(*docFontEntry)
			delete(c.fontMap, entry.dict)
		}
	}
	elem := c.fontOrder.PushFront(&docFontEntry{dict: dict, font: font})
	c.fontMap[dict] = elem
	c.fontMu.Unlock()
}

// GetStream retrieves an immutable capacity-locked decoded stream buffer.
func (c *DocumentRenderCache) GetStream(streamID uint64) ([]byte, bool) {
	if c == nil || streamID == 0 {
		return nil, false
	}
	c.streamMu.Lock()
	elem, ok := c.streamMap[streamID]
	if !ok {
		c.streamMu.Unlock()
		return nil, false
	}
	c.streamOrder.MoveToFront(elem)
	data := elem.Value.(*docStreamEntry).data
	c.streamMu.Unlock()
	return data, true
}

// SetStream caches an immutable capacity-locked decoded stream buffer when within budget.
func (c *DocumentRenderCache) SetStream(streamID uint64, data []byte) {
	if c == nil || streamID == 0 || len(data) == 0 || len(data) > defaultDocStreamMaxEntryBytes {
		return
	}
	// Lock slice capacity so accidental appends by callers cannot corrupt the cached backing array.
	immutable := data[:len(data):len(data)]
	entrySize := int64(len(immutable))
	if entrySize > c.streamMaxBytes {
		return
	}

	c.streamMu.Lock()
	if elem, ok := c.streamMap[streamID]; ok {
		entry := elem.Value.(*docStreamEntry)
		c.streamBytes += entrySize - int64(len(entry.data))
		entry.data = immutable
		c.streamOrder.MoveToFront(elem)
		for c.streamBytes > c.streamMaxBytes {
			back := c.streamOrder.Back()
			if back == nil || back == elem {
				break
			}
			evicted := c.streamOrder.Remove(back).(*docStreamEntry)
			delete(c.streamMap, evicted.id)
			c.streamBytes -= int64(len(evicted.data))
		}
		c.streamMu.Unlock()
		return
	}

	for c.streamBytes+entrySize > c.streamMaxBytes {
		back := c.streamOrder.Back()
		if back == nil {
			break
		}
		evicted := c.streamOrder.Remove(back).(*docStreamEntry)
		delete(c.streamMap, evicted.id)
		c.streamBytes -= int64(len(evicted.data))
	}

	elem := c.streamOrder.PushFront(&docStreamEntry{id: streamID, data: immutable})
	c.streamMap[streamID] = elem
	c.streamBytes += entrySize
	c.streamMu.Unlock()
}

// EstimateFormOperatorsBytes estimates the retained heap size of a parsed operator slice.
func EstimateFormOperatorsBytes(ops []Operator) int64 {
	size := int64(len(ops)) * estimatedBytesPerCachedOperator
	for i := range ops {
		if ops[i].InlineImage != nil {
			size += int64(len(ops[i].InlineImage.Data)) + 128
		}
		size += int64(len(ops[i].Operands)) * 24
	}
	if size < 128 {
		return 128
	}
	return size
}

// Get retrieves parsed Form XObject operators zero-copy (implements FormOperatorCache).
func (c *DocumentRenderCache) Get(xobj *entity.Stream) ([]Operator, bool) {
	if c == nil || xobj == nil {
		return nil, false
	}
	id := xobj.CacheID()
	if id == 0 {
		return nil, false
	}
	c.formMu.Lock()
	elem, ok := c.formMap[id]
	if !ok {
		c.formMu.Unlock()
		return nil, false
	}
	c.formOrder.MoveToFront(elem)
	ops := elem.Value.(*docFormEntry).ops
	c.formMu.Unlock()
	return ops, true
}

// Set stores parsed Form XObject operators (implements FormOperatorCache).
func (c *DocumentRenderCache) Set(xobj *entity.Stream, ops []Operator) {
	if c == nil || xobj == nil || len(ops) == 0 {
		return
	}
	id := xobj.CacheID()
	if id == 0 {
		return
	}
	immutable := ops[:len(ops):len(ops)]
	entrySize := EstimateFormOperatorsBytes(immutable)
	if entrySize > c.formMaxBytes {
		return
	}

	c.formMu.Lock()
	if elem, ok := c.formMap[id]; ok {
		entry := elem.Value.(*docFormEntry)
		c.formBytes += entrySize - entry.size
		entry.ops = immutable
		entry.size = entrySize
		c.formOrder.MoveToFront(elem)
		for c.formBytes > c.formMaxBytes {
			back := c.formOrder.Back()
			if back == nil || back == elem {
				break
			}
			evicted := c.formOrder.Remove(back).(*docFormEntry)
			delete(c.formMap, evicted.id)
			c.formBytes -= evicted.size
		}
		c.formMu.Unlock()
		return
	}

	for len(c.formMap) >= c.formMaxLen || c.formBytes+entrySize > c.formMaxBytes {
		back := c.formOrder.Back()
		if back == nil {
			break
		}
		evicted := c.formOrder.Remove(back).(*docFormEntry)
		delete(c.formMap, evicted.id)
		c.formBytes -= evicted.size
	}

	elem := c.formOrder.PushFront(&docFormEntry{id: id, ops: immutable, size: entrySize})
	c.formMap[id] = elem
	c.formBytes += entrySize
	c.formMu.Unlock()
}

func streamHasFilter(entityStream *entity.Stream) bool {
	if entityStream == nil || entityStream.Dict() == nil {
		return false
	}
	dict := entityStream.Dict()
	return dict.GetRaw(pdfNameFilter) != nil || dict.GetRaw(pdfNameF) != nil
}
