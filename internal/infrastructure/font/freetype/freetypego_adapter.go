package freetype

import (
	"encoding/binary"
	"fmt"
	"hash/maphash"
	"math"
	"os"
	"sync"

	ftapi "github.com/dh-kam/freetype-go/api"
	ftcore "github.com/dh-kam/freetype-go/core"
	ftraster "github.com/dh-kam/freetype-go/raster"
	ftsfnt "github.com/dh-kam/freetype-go/sfnt"
	fttype1 "github.com/dh-kam/freetype-go/type1"
	"github.com/dh-kam/pdf-go/internal/domain/entity"
)

var (
	freeTypeGoAdapterEnabledFlag = func() bool {
		switch os.Getenv("PDF_FREETYPE_GO") {
		case "0", "false", "FALSE", "no", "NO", "off", "OFF":
			return false
		case "1", "true", "TRUE", "yes", "YES", "on", "ON":
			return true
		default:
			return true
		}
	}()
	freeTypeGoType1AdapterEnabledFlag = func() bool {
		switch os.Getenv("PDF_FREETYPE_GO_TYPE1") {
		case "0", "false", "FALSE", "no", "NO", "off", "OFF":
			return false
		case "1", "true", "TRUE", "yes", "YES", "on", "ON":
			return true
		default:
			return true
		}
	}()
)

func useFreeTypeGoAdapter() bool {
	return freeTypeGoAdapterEnabledFlag
}

func useFreeTypeGoType1Adapter() bool {
	return freeTypeGoType1AdapterEnabledFlag
}

const (
	glyphBitmapCacheShardCount     = 32
	glyphBitmapCacheShardMaxActive = 256 // 32 * 256 = 8,192 active entries (2-gen = up to 16,384)
)

type freeTypeGoGlyphBitmapCacheKey struct {
	faceKey    freeTypeGoFaceCacheKey
	glyphIndex uint32
	sizePx     int32
	rm0        int32
	rm1        int32
	rm2        int32
	rm3        int32
	phaseX26   int32
	phaseY26   int32
}

type freeTypeGoGlyphBitmapEntry struct {
	buf  []byte
	w    int
	h    int
	left int
	top  int
}

type glyphBitmapCacheShard struct {
	mu   sync.RWMutex
	cur  map[freeTypeGoGlyphBitmapCacheKey]freeTypeGoGlyphBitmapEntry
	prev map[freeTypeGoGlyphBitmapCacheKey]freeTypeGoGlyphBitmapEntry
}

var freeTypeGoGlyphBitmapShards [glyphBitmapCacheShardCount]glyphBitmapCacheShard

func glyphBitmapShardFor(key freeTypeGoGlyphBitmapCacheKey) *glyphBitmapCacheShard {
	h := key.faceKey.hash ^ uint64(key.glyphIndex)*0x9e3779b97f4a7c15 ^ uint64(uint32(key.sizePx))*0xbf58476d1ce4e5b9 ^ uint64(uint32(key.phaseX26))
	return &freeTypeGoGlyphBitmapShards[h&(glyphBitmapCacheShardCount-1)]
}

func lookupFreeTypeGoGlyphBitmap(key freeTypeGoGlyphBitmapCacheKey) (freeTypeGoGlyphBitmapEntry, bool) {
	shard := glyphBitmapShardFor(key)
	shard.mu.RLock()
	if shard.cur != nil {
		if entry, ok := shard.cur[key]; ok {
			shard.mu.RUnlock()
			return entry, true
		}
	}
	if shard.prev != nil {
		if entry, ok := shard.prev[key]; ok {
			shard.mu.RUnlock()
			// Promote hot entry from previous generation into active generation.
			shard.mu.Lock()
			if shard.cur == nil {
				shard.cur = make(map[freeTypeGoGlyphBitmapCacheKey]freeTypeGoGlyphBitmapEntry, glyphBitmapCacheShardMaxActive)
			}
			if len(shard.cur) >= glyphBitmapCacheShardMaxActive {
				shard.prev = shard.cur
				shard.cur = make(map[freeTypeGoGlyphBitmapCacheKey]freeTypeGoGlyphBitmapEntry, glyphBitmapCacheShardMaxActive)
			}
			shard.cur[key] = entry
			shard.mu.Unlock()
			return entry, true
		}
	}
	shard.mu.RUnlock()
	return freeTypeGoGlyphBitmapEntry{}, false
}

func storeFreeTypeGoGlyphBitmap(key freeTypeGoGlyphBitmapCacheKey, entry freeTypeGoGlyphBitmapEntry) {
	shard := glyphBitmapShardFor(key)
	shard.mu.Lock()
	if shard.cur == nil {
		shard.cur = make(map[freeTypeGoGlyphBitmapCacheKey]freeTypeGoGlyphBitmapEntry, glyphBitmapCacheShardMaxActive)
	}
	if len(shard.cur) >= glyphBitmapCacheShardMaxActive {
		shard.prev = shard.cur
		shard.cur = make(map[freeTypeGoGlyphBitmapCacheKey]freeTypeGoGlyphBitmapEntry, glyphBitmapCacheShardMaxActive)
	}
	shard.cur[key] = entry
	shard.mu.Unlock()
}

func renderGlyphBitmapByIndexFreeTypeGo(fontData []byte, glyphIndex uint32, sizePt float64, matrix [4]float64, phaseX, phaseY float64, dpi int, normalizeMatrix bool, floorPhase bool) ([]byte, int, int, int, int, bool, error) {
	if !useFreeTypeGoAdapter() {
		return nil, 0, 0, 0, 0, false, nil
	}
	entry, err := acquireFreeTypeGoFace(fontData)
	if err != nil {
		return nil, 0, 0, 0, 0, false, nil
	}
	return renderGlyphBitmapByIndexFreeTypeGoEntry(entry, glyphIndex, sizePt, matrix, phaseX, phaseY, dpi, normalizeMatrix, floorPhase)
}

func renderGlyphBitmapByIndexFreeTypeGoEntry(entry *freeTypeGoFaceEntry, glyphIndex uint32, sizePt float64, matrix [4]float64, phaseX, phaseY float64, dpi int, normalizeMatrix bool, floorPhase bool) ([]byte, int, int, int, int, bool, error) {
	if entry == nil {
		return nil, 0, 0, 0, 0, false, nil
	}
	ppem, rasterMatrix := legacySFNTBitmapMatrix(sizePt, matrix, dpi)
	if normalizeMatrix {
		ppem, rasterMatrix = popplerSFNTBitmapMatrix(sizePt, matrix, dpi)
	}
	sizePx := int(ppem >> 6)
	if sizePx <= 0 {
		return nil, 0, 0, 0, 0, true, fmt.Errorf("invalid glyph ppem")
	}

	bmpKey := freeTypeGoGlyphBitmapCacheKey{
		faceKey:    entry.key,
		glyphIndex: glyphIndex,
		sizePx:     int32(sizePx),
		rm0:        freeTypeGoFixed(rasterMatrix[0]),
		rm1:        freeTypeGoFixed(rasterMatrix[1]),
		rm2:        freeTypeGoFixed(rasterMatrix[2]),
		rm3:        freeTypeGoFixed(rasterMatrix[3]),
		phaseX26:   freeTypeGoPhase26Dot6(phaseX, floorPhase),
		phaseY26:   freeTypeGoPhase26Dot6(-phaseY, floorPhase),
	}
	if cached, ok := lookupFreeTypeGoGlyphBitmap(bmpKey); ok {
		return cached.buf, cached.w, cached.h, cached.left, cached.top, true, nil
	}

	entry.mu.Lock()
	if err := entry.ensurePixelSizeLocked(sizePx); err != nil {
		entry.mu.Unlock()
		return nil, 0, 0, 0, 0, false, nil
	}
	slot, err := entry.face.LoadGlyph(int(glyphIndex), ftapi.LoadNoBitmap|ftapi.LoadNoHinting)
	if err != nil {
		entry.mu.Unlock()
		return nil, 0, 0, 0, 0, false, nil
	}
	outline := cloneFreeTypeGoOutline(slot.GetOutline())
	fillRule := useFreeTypeGoFillRule(entry.face)
	entry.mu.Unlock()
	if outline == nil || len(outline.Points) == 0 {
		storeFreeTypeGoGlyphBitmap(bmpKey, freeTypeGoGlyphBitmapEntry{})
		return nil, 0, 0, 0, 0, true, nil
	}
	transformFreeTypeGoOutline(outline, rasterMatrix, phaseX, phaseY, floorPhase)

	renderOutline, bitmap, _, ok := ftcore.PrepareBitmapForOutline(outline, -1, ftapi.RenderModeNormal)
	if !ok || bitmap == nil {
		storeFreeTypeGoGlyphBitmap(bmpKey, freeTypeGoGlyphBitmapEntry{})
		return nil, 0, 0, 0, 0, true, nil
	}
	if renderOutline != nil {
		rasterizer := ftraster.NewSmoothRasterizer()
		if fillRule {
			rasterizer.SetFreeTypeFillRule(true)
		}
		if err := rasterizer.Render(renderOutline, bitmap); err != nil {
			return nil, 0, 0, 0, 0, true, err
		}
	}
	buf := copyFreeTypeGoGrayBitmap(bitmap)
	w, h, left, top := bitmap.GetWidth(), bitmap.GetRows(), bitmap.GetLeft(), bitmap.GetTop()
	storeFreeTypeGoGlyphBitmap(bmpKey, freeTypeGoGlyphBitmapEntry{
		buf:  buf,
		w:    w,
		h:    h,
		left: left,
		top:  top,
	})
	return buf, w, h, left, top, true, nil
}

func renderGlyphPathByIndexFreeTypeGo(fontData []byte, glyphIndex uint32, sizePt float64, matrix [4]float64) (*entity.GlyphPath, bool, error) {
	if !useFreeTypeGoAdapter() {
		return nil, false, nil
	}
	ppem, rasterMatrix := popplerSFNTBitmapMatrix(sizePt, matrix, 72)
	sizePx := int(ppem >> 6)
	if sizePx <= 0 {
		return nil, true, fmt.Errorf("invalid glyph ppem")
	}
	entry, err := acquireFreeTypeGoFace(fontData)
	if err != nil {
		return nil, false, nil
	}
	entry.mu.Lock()
	if err := entry.ensurePixelSizeLocked(sizePx); err != nil {
		entry.mu.Unlock()
		return nil, true, err
	}
	slot, err := entry.face.LoadGlyph(int(glyphIndex), ftapi.LoadNoBitmap|ftapi.LoadNoHinting)
	if err != nil {
		entry.mu.Unlock()
		return nil, true, err
	}
	outline := cloneFreeTypeGoOutline(slot.GetOutline())
	entry.mu.Unlock()
	if outline == nil || len(outline.Points) == 0 {
		return nil, true, nil
	}
	path := freeTypeGoOutlineToPopplerTextGlyphPath(outline, rasterMatrix)
	if path == nil || len(path.Commands) == 0 {
		return nil, true, nil
	}
	return path, true, nil
}

func renderGlyphPathByIndexTextMatrixFreeTypeGo(fontData []byte, glyphIndex uint32, sizePt float64, matrix [4]float64) (*entity.GlyphPath, bool, error) {
	if !useFreeTypeGoAdapter() {
		return nil, false, nil
	}
	ppem, rasterMatrix := popplerSFNTBitmapMatrix(sizePt, matrix, 72)
	sizePx := int(ppem >> 6)
	if sizePx <= 0 {
		return nil, true, fmt.Errorf("invalid glyph ppem")
	}
	textScale := sizePt / float64(sizePx)
	if textScale <= 0 {
		return nil, true, fmt.Errorf("invalid glyph text scale")
	}
	entry, err := acquireFreeTypeGoFace(fontData)
	if err != nil {
		return nil, false, nil
	}
	entry.mu.Lock()
	if err := entry.ensurePixelSizeLocked(sizePx); err != nil {
		entry.mu.Unlock()
		return nil, true, err
	}
	slot, err := entry.face.LoadGlyph(int(glyphIndex), ftapi.LoadNoBitmap|ftapi.LoadNoHinting)
	if err != nil {
		entry.mu.Unlock()
		return nil, true, err
	}
	outline := cloneFreeTypeGoOutline(slot.GetOutline())
	entry.mu.Unlock()
	if outline == nil || len(outline.Points) == 0 {
		return nil, true, nil
	}
	path := freeTypeGoOutlineToPopplerTextGlyphPathWithScale(outline, rasterMatrix, textScale)
	if path == nil || len(path.Commands) == 0 {
		return nil, true, nil
	}
	return path, true, nil
}

func freeTypeGoOutlineToPopplerTextGlyphPath(outline *ftcore.Outline, matrix [4]float64) *entity.GlyphPath {
	scale := freeTypeGoOutlinePopplerScale(matrix)
	if scale <= 0 {
		return nil
	}
	return freeTypeGoOutlineToPopplerTextGlyphPathWithScale(outline, matrix, scale)
}

func freeTypeGoOutlineToPopplerTextGlyphPathWithScale(outline *ftcore.Outline, matrix [4]float64, pathScale float64) *entity.GlyphPath {
	scale := math.Hypot(matrix[2], matrix[3])
	if scale <= 0 {
		scale = math.Hypot(matrix[0], matrix[1])
	}
	if scale <= 0 {
		return nil
	}
	unitMatrix := [4]float64{
		matrix[0] / scale,
		matrix[1] / scale,
		matrix[2] / scale,
		matrix[3] / scale,
	}
	transformFreeTypeGoOutline(outline, unitMatrix, 0, 0, false)
	return freeTypeGoOutlineToGlyphPathWithScale(outline, pathScale)
}

func freeTypeGoOutlinePopplerScale(matrix [4]float64) float64 {
	scale := math.Hypot(matrix[2], matrix[3])
	if scale <= 0 {
		scale = math.Hypot(matrix[0], matrix[1])
	}
	return scale
}

func useFreeTypeGoFillRule(face ftapi.Face) bool {
	// Poppler's SplashFTFont renders all FreeType outlines through ftgrays'
	// default non-zero fill rule. That rule quantizes negative coverage with
	// `coverage = ~coverage`, which differs by one alpha level from taking the
	// absolute area before shifting. Use the FreeType-compatible rule for
	// TrueType as well as Type1/CFF outlines.
	_ = face
	return true
}

func getGlyphIndexByCharCodeFreeTypeGo(fontData []byte, charCode uint32) (uint32, bool, bool) {
	if !useFreeTypeGoAdapter() {
		return 0, false, false
	}
	entry, err := acquireFreeTypeGoFace(fontData)
	if err != nil {
		return 0, false, false
	}
	entry.mu.Lock()
	glyphIndex, err := entry.face.GetGlyphIndex(rune(charCode))
	entry.mu.Unlock()
	if err != nil || glyphIndex == 0 {
		return 0, false, true
	}
	return uint32(glyphIndex), true, true
}

type freeTypeGoGlyphNameIndexer interface {
	GetGlyphIndexByName(name string) (int, bool)
}

type freeTypeGoGlyphNameByCharCoder interface {
	GetGlyphNameByCharCode(charCode uint32) (string, bool)
}

type freeTypeGoCIDToGIDMapper interface {
	CIDToGIDMap() (map[uint32]uint32, bool)
}

type freeTypeGoFaceBBoxProvider interface {
	GetFaceBoundingBox() (float64, float64, float64, float64, uint16, bool)
}

func getGlyphIndexByNameFreeTypeGo(fontData []byte, glyphName string) (uint32, bool, bool) {
	if !useFreeTypeGoAdapter() {
		return 0, false, false
	}
	entry, err := acquireFreeTypeGoFace(fontData)
	if err != nil {
		return 0, false, false
	}
	return getGlyphIndexByNameFromEntry(entry, glyphName)
}

func getGlyphIndexByNameFromEntry(entry *freeTypeGoFaceEntry, glyphName string) (uint32, bool, bool) {
	if entry == nil {
		return 0, false, false
	}
	entry.mu.Lock()
	indexer, ok := entry.face.(freeTypeGoGlyphNameIndexer)
	if !ok {
		entry.mu.Unlock()
		return 0, false, false
	}
	glyphIndex, ok := indexer.GetGlyphIndexByName(glyphName)
	entry.mu.Unlock()
	if !ok || glyphName == ".notdef" {
		return 0, false, true
	}
	return uint32(glyphIndex), true, true
}

func getGlyphNameByCharCodeFreeTypeGo(fontData []byte, charCode uint32) (string, bool, bool) {
	if !useFreeTypeGoAdapter() {
		return "", false, false
	}
	entry, err := acquireFreeTypeGoFace(fontData)
	if err != nil {
		return "", false, false
	}
	entry.mu.Lock()
	indexer, ok := entry.face.(freeTypeGoGlyphNameByCharCoder)
	if !ok {
		entry.mu.Unlock()
		return "", false, false
	}
	name, ok := indexer.GetGlyphNameByCharCode(charCode)
	entry.mu.Unlock()
	if !ok || name == ".notdef" {
		return "", false, true
	}
	return name, true, true
}

func getCIDToGIDMapFreeTypeGo(fontData []byte) (map[uint32]uint32, bool, bool) {
	if !useFreeTypeGoAdapter() {
		return nil, false, false
	}
	entry, err := acquireFreeTypeGoFace(fontData)
	if err != nil {
		return nil, false, false
	}
	entry.mu.Lock()
	mapper, ok := entry.face.(freeTypeGoCIDToGIDMapper)
	if !ok {
		entry.mu.Unlock()
		return nil, false, false
	}
	cidToGID, ok := mapper.CIDToGIDMap()
	var copied map[uint32]uint32
	if ok && cidToGID != nil {
		copied = make(map[uint32]uint32, len(cidToGID))
		for k, v := range cidToGID {
			copied[k] = v
		}
	}
	entry.mu.Unlock()
	return copied, ok, true
}

func getFaceBoundingBoxFreeTypeGo(fontData []byte) (float64, float64, float64, float64, uint16, bool, bool) {
	if !useFreeTypeGoAdapter() {
		return 0, 0, 0, 0, 0, false, false
	}
	entry, err := acquireFreeTypeGoFace(fontData)
	if err != nil {
		return 0, 0, 0, 0, 0, false, false
	}
	entry.mu.Lock()
	provider, ok := entry.face.(freeTypeGoFaceBBoxProvider)
	if !ok {
		entry.mu.Unlock()
		return 0, 0, 0, 0, 0, false, false
	}
	xMin, yMin, xMax, yMax, units, ok := provider.GetFaceBoundingBox()
	entry.mu.Unlock()
	return xMin, yMin, xMax, yMax, units, ok, true
}

const maxCachedFreeTypeGoFaces = 64

type freeTypeGoFaceCacheKey struct {
	hash       uint64
	head       [8]byte
	tail       [8]byte
	size       int
	allowType1 bool
}

type freeTypeGoFaceEntry struct {
	mu           sync.Mutex
	key          freeTypeGoFaceCacheKey
	face         ftapi.Face
	err          error
	lastSizePx   int
	hasPixelSize bool
}

func (e *freeTypeGoFaceEntry) ensurePixelSizeLocked(sizePx int) error {
	if e.hasPixelSize && e.lastSizePx == sizePx {
		return nil
	}
	if err := e.face.SetPixelSizes(0, sizePx); err != nil {
		return err
	}
	e.lastSizePx = sizePx
	e.hasPixelSize = true
	return nil
}

type freeTypeGoFaceFlight struct {
	done  chan struct{}
	entry *freeTypeGoFaceEntry
}

var (
	freeTypeGoFaceCacheSeed     = maphash.MakeSeed()
	freeTypeGoFaceCacheMu       sync.RWMutex
	freeTypeGoFaceCache         = make(map[freeTypeGoFaceCacheKey]*freeTypeGoFaceEntry, maxCachedFreeTypeGoFaces)
	freeTypeGoFaceCacheOrder    = make([]freeTypeGoFaceCacheKey, 0, maxCachedFreeTypeGoFaces)
	freeTypeGoFaceCacheInflight = make(map[freeTypeGoFaceCacheKey]*freeTypeGoFaceFlight)
)

func computeFreeTypeGoFaceCacheKey(fontData []byte, allowType1 bool) freeTypeGoFaceCacheKey {
	var h maphash.Hash
	h.SetSeed(freeTypeGoFaceCacheSeed)
	h.Write(fontData)
	key := freeTypeGoFaceCacheKey{
		hash:       h.Sum64(),
		size:       len(fontData),
		allowType1: allowType1,
	}
	copy(key.head[:], fontData)
	if len(fontData) >= len(key.tail) {
		copy(key.tail[:], fontData[len(fontData)-len(key.tail):])
	} else {
		copy(key.tail[:], fontData)
	}
	return key
}

func touchFreeTypeGoFaceOrderLocked(key freeTypeGoFaceCacheKey) {
	n := len(freeTypeGoFaceCacheOrder)
	if n > 0 && freeTypeGoFaceCacheOrder[n-1] == key {
		return
	}
	for i := n - 2; i >= 0; i-- {
		if freeTypeGoFaceCacheOrder[i] == key {
			copy(freeTypeGoFaceCacheOrder[i:], freeTypeGoFaceCacheOrder[i+1:])
			freeTypeGoFaceCacheOrder[n-1] = key
			return
		}
	}
}

func acquireFreeTypeGoFace(fontData []byte) (*freeTypeGoFaceEntry, error) {
	if len(fontData) == 0 {
		return nil, fmt.Errorf("empty font data")
	}
	key := computeFreeTypeGoFaceCacheKey(fontData, useFreeTypeGoType1Adapter())
	freeTypeGoFaceCacheMu.Lock()
	if entry, ok := freeTypeGoFaceCache[key]; ok {
		touchFreeTypeGoFaceOrderLocked(key)
		freeTypeGoFaceCacheMu.Unlock()
		if entry.err != nil {
			return nil, entry.err
		}
		return entry, nil
	}
	if flight, ok := freeTypeGoFaceCacheInflight[key]; ok {
		freeTypeGoFaceCacheMu.Unlock()
		<-flight.done
		if flight.entry.err != nil {
			return nil, flight.entry.err
		}
		return flight.entry, nil
	}
	flight := &freeTypeGoFaceFlight{done: make(chan struct{})}
	freeTypeGoFaceCacheInflight[key] = flight
	freeTypeGoFaceCacheMu.Unlock()

	face, err := loadFreeTypeGoFace(fontData)
	entry := &freeTypeGoFaceEntry{key: key, face: face, err: err}

	freeTypeGoFaceCacheMu.Lock()
	delete(freeTypeGoFaceCacheInflight, key)
	if existing, ok := freeTypeGoFaceCache[key]; ok {
		touchFreeTypeGoFaceOrderLocked(key)
		entry = existing
	} else {
		if len(freeTypeGoFaceCacheOrder) >= maxCachedFreeTypeGoFaces {
			evict := freeTypeGoFaceCacheOrder[0]
			copy(freeTypeGoFaceCacheOrder, freeTypeGoFaceCacheOrder[1:])
			freeTypeGoFaceCacheOrder = freeTypeGoFaceCacheOrder[:len(freeTypeGoFaceCacheOrder)-1]
			delete(freeTypeGoFaceCache, evict)
		}
		freeTypeGoFaceCache[key] = entry
		freeTypeGoFaceCacheOrder = append(freeTypeGoFaceCacheOrder, key)
	}
	flight.entry = entry
	close(flight.done)
	freeTypeGoFaceCacheMu.Unlock()

	if entry.err != nil {
		return nil, entry.err
	}
	return entry, nil
}

func resetFreeTypeGoFaceCacheForTesting() {
	freeTypeGoFaceCacheMu.Lock()
	clear(freeTypeGoFaceCache)
	freeTypeGoFaceCacheOrder = freeTypeGoFaceCacheOrder[:0]
	freeTypeGoFaceCacheMu.Unlock()

	for i := range freeTypeGoGlyphBitmapShards {
		shard := &freeTypeGoGlyphBitmapShards[i]
		shard.mu.Lock()
		shard.cur = nil
		shard.prev = nil
		shard.mu.Unlock()
	}
}

func loadFreeTypeGoFace(fontData []byte) (ftapi.Face, error) {
	if len(fontData) == 0 {
		return nil, fmt.Errorf("empty font data")
	}
	sys := ftcore.NewSystem()
	stream := freeTypeGoStream(normalizeTruncatedSFNTHmtx(fontData))
	if face, err := ftsfnt.LoadFaceIndex(sys, stream, 0); err == nil {
		return face, nil
	}
	if face, err := loadRawCFFFreeTypeGoFace(ftcore.NewMemoryStream(fontData)); err == nil {
		return face, nil
	}
	if !useFreeTypeGoType1Adapter() {
		return nil, fmt.Errorf("freetype-go Type1 adapter disabled")
	}
	return fttype1.NewLoader(sys).LoadFace(ftcore.NewMemoryStream(fontData))
}

// normalizeTruncatedSFNTHmtx pads truncated SFNT hmtx tables to match C
// FreeType's tt_face_load_hmtx behavior (missing trailing leftSideBearings
// default to 0 rather than discarding the entire hmtx table). Subsetted CJK
// TrueType fonts commonly keep the original maxp.numGlyphs while truncating
// trailing hmtx entries; without hmtx, freetype-go falls back to lsb = bbox.xMin
// and loses non-zero (lsb - xMin) horizontal origin shifts.
func normalizeTruncatedSFNTHmtx(fontData []byte) []byte {
	if len(fontData) < 12 {
		return fontData
	}
	sig := binary.BigEndian.Uint32(fontData[0:4])
	switch sig {
	case 0x00010000, 0x74727565, 0x74797031, 0x4F54544F: // \x00\x01\x00\x00, 'true', 'typ1', 'OTTO'
	default:
		return fontData
	}

	numTables := int(binary.BigEndian.Uint16(fontData[4:6]))
	if numTables <= 0 || 12+numTables*16 > len(fontData) {
		return fontData
	}

	var (
		hasHhea, hasMaxp, hasHmtx bool
		hheaOff                   int
		maxpOff                   int
		hmtxDirOff                int
		hmtxOff                   uint64
		hmtxLen                   uint64
	)
	dataLen := uint64(len(fontData))
	for i := 0; i < numTables; i++ {
		dirOff := 12 + i*16
		tag := string(fontData[dirOff : dirOff+4])
		tOff := uint64(binary.BigEndian.Uint32(fontData[dirOff+8 : dirOff+12]))
		tLen := uint64(binary.BigEndian.Uint32(fontData[dirOff+12 : dirOff+16]))
		if tOff > dataLen {
			continue
		}
		switch tag {
		case "hhea":
			if tOff+36 <= dataLen {
				hasHhea = true
				hheaOff = int(tOff)
			}
		case "maxp":
			if tOff+6 <= dataLen {
				hasMaxp = true
				maxpOff = int(tOff)
			}
		case "hmtx":
			hasHmtx = true
			hmtxDirOff = dirOff
			hmtxOff = tOff
			hmtxLen = tLen
		}
	}
	if !hasHhea || !hasMaxp || !hasHmtx {
		return fontData
	}

	numGlyphs := int(binary.BigEndian.Uint16(fontData[maxpOff+4 : maxpOff+6]))
	numHMetrics := int(binary.BigEndian.Uint16(fontData[hheaOff+34 : hheaOff+36]))
	if numGlyphs <= 0 || numHMetrics <= 0 {
		return fontData
	}

	avail64 := hmtxLen
	if maxRem := dataLen - hmtxOff; avail64 > maxRem {
		avail64 = maxRem
	}
	if avail64 < 4 {
		return fontData
	}
	avail := int(avail64)

	if numHMetrics <= numGlyphs {
		required := uint64(numHMetrics)*4 + uint64(numGlyphs-numHMetrics)*2
		if avail64 >= required {
			return fontData
		}
	}

	effNumHMetrics := numHMetrics
	if effNumHMetrics > numGlyphs {
		effNumHMetrics = numGlyphs
	}
	if maxMetrics := avail / 4; effNumHMetrics > maxMetrics {
		effNumHMetrics = maxMetrics
	}
	if effNumHMetrics <= 0 {
		return fontData
	}

	newHmtxLen := effNumHMetrics*4 + (numGlyphs-effNumHMetrics)*2
	const maxNormalizedHmtxBytes = 16 << 20
	if newHmtxLen <= 0 || newHmtxLen > maxNormalizedHmtxBytes {
		return fontData
	}

	copyBytes := effNumHMetrics * 4
	if effNumHMetrics == numHMetrics && avail > copyBytes {
		extra := avail - copyBytes
		extra &^= 1 // whole 16-bit LSB records only
		if copyBytes+extra > newHmtxLen {
			extra = newHmtxLen - copyBytes
		}
		copyBytes += extra
	}

	newHmtxOff := (len(fontData) + 3) &^ 3
	if uint64(newHmtxOff)+uint64(newHmtxLen) > math.MaxUint32 {
		return fontData
	}

	out := make([]byte, newHmtxOff+newHmtxLen)
	copy(out, fontData)
	copy(out[newHmtxOff:], fontData[int(hmtxOff):int(hmtxOff)+copyBytes])
	binary.BigEndian.PutUint32(out[hmtxDirOff+8:hmtxDirOff+12], uint32(newHmtxOff))
	binary.BigEndian.PutUint32(out[hmtxDirOff+12:hmtxDirOff+16], uint32(newHmtxLen))
	if effNumHMetrics != numHMetrics {
		binary.BigEndian.PutUint16(out[hheaOff+34:hheaOff+36], uint16(effNumHMetrics))
	}
	return out
}

func cloneFreeTypeGoOutline(outline ftapi.Outline) *ftcore.Outline {
	if outline == nil {
		return nil
	}
	points := outline.GetPoints()
	tags := outline.GetTags()
	contours := outline.GetContours()
	return &ftcore.Outline{
		Points:   append([]ftapi.Vector(nil), points...),
		Tags:     append([]byte(nil), tags...),
		Contours: append([]int(nil), contours...),
		Flags:    ftcore.OutlineFlags(outline),
	}
}

func transformFreeTypeGoOutline(outline *ftcore.Outline, matrix [4]float64, phaseX, phaseY float64, floorPhase bool) {
	if outline == nil {
		return
	}
	xx := freeTypeGoFixed(matrix[0])
	yx := freeTypeGoFixed(matrix[1])
	xy := freeTypeGoFixed(matrix[2])
	yy := freeTypeGoFixed(matrix[3])
	phaseX26Dot6 := freeTypeGoPhase26Dot6(phaseX, floorPhase)
	phaseY26Dot6 := freeTypeGoPhase26Dot6(-phaseY, floorPhase)
	for i, p := range outline.Points {
		outline.Points[i].X = freeTypeGoMulFix(p.X, xx) + freeTypeGoMulFix(p.Y, xy) + phaseX26Dot6
		outline.Points[i].Y = freeTypeGoMulFix(p.X, yx) + freeTypeGoMulFix(p.Y, yy) + phaseY26Dot6
	}
}

func freeTypeGoFixed(v float64) int32 {
	return int32(v * 65536.0)
}

func freeTypeGoPhase26Dot6(v float64, floorPhase bool) int32 {
	if floorPhase {
		return int32(math.Floor(v * 64.0))
	}
	return int32(math.Round(v * 64.0))
}

func freeTypeGoMulFix(a, b int32) int32 {
	ret := int64(a) * int64(b)
	ret += 0x8000 + (ret >> 63)
	return int32(ret >> 16)
}

func copyFreeTypeGoGrayBitmap(bitmap ftapi.Bitmap) []byte {
	if bitmap == nil || bitmap.GetRows() <= 0 || bitmap.GetWidth() <= 0 {
		return nil
	}
	width := bitmap.GetWidth()
	rows := bitmap.GetRows()
	pitch := bitmap.GetPitch()
	src := bitmap.GetBuffer()
	out := make([]byte, width*rows)
	for y := 0; y < rows; y++ {
		srcOff := y * pitch
		dstOff := y * width
		if srcOff < 0 || srcOff >= len(src) {
			break
		}
		n := width
		if srcOff+n > len(src) {
			n = len(src) - srcOff
		}
		copy(out[dstOff:dstOff+n], src[srcOff:srcOff+n])
	}
	return out
}

func freeTypeGoOutlineToGlyphPath(outline *ftcore.Outline) *entity.GlyphPath {
	return freeTypeGoOutlineToGlyphPathWithPoint(outline, func(point ftapi.Vector) (float64, float64) {
		return float64(point.X) / 64.0, -float64(point.Y) / 64.0
	})
}

func freeTypeGoOutlineToGlyphPathWithScale(outline *ftcore.Outline, scale float64) *entity.GlyphPath {
	return freeTypeGoOutlineToGlyphPathWithPoint(outline, func(point ftapi.Vector) (float64, float64) {
		return float64(point.X) * scale / 64.0, -float64(point.Y) * scale / 64.0
	})
}

func freeTypeGoOutlineToGlyphPathWithMatrix(outline *ftcore.Outline, matrix [4]float64) *entity.GlyphPath {
	return freeTypeGoOutlineToGlyphPathWithPoint(outline, func(point ftapi.Vector) (float64, float64) {
		x := float64(point.X) / 64.0
		y := float64(point.Y) / 64.0
		return x*matrix[0] + y*matrix[2], -(x*matrix[1] + y*matrix[3])
	})
}

func freeTypeGoOutlineToGlyphPathWithPoint(outline *ftcore.Outline, point func(ftapi.Vector) (float64, float64)) *entity.GlyphPath {
	if outline == nil || len(outline.Points) == 0 {
		return nil
	}
	points := outline.Points
	tags := outline.Tags
	contours := outline.Contours
	if len(tags) < len(points) {
		return nil
	}
	if point == nil {
		return nil
	}
	pointAt := func(i int) (float64, float64) {
		return point(points[i])
	}
	midpoint := func(a, b ftapi.Vector) (float64, float64) {
		// FT_Outline_Decompose computes virtual conic on-points in 26.6
		// integer space before callbacks see scaled coordinates.
		return point(ftapi.Vector{X: (a.X + b.X) / 2, Y: (a.Y + b.Y) / 2})
	}
	path := &entity.GlyphPath{
		Commands: make([]entity.PathCommand, 0, len(points)+len(contours)),
		Bounds:   [4]float64{0, 0, 0, 0},
	}
	minX, minY := math.MaxFloat64, math.MaxFloat64
	maxX, maxY := -math.MaxFloat64, -math.MaxFloat64
	hasPoint := false
	updateBounds := func(x, y float64) {
		if x < minX {
			minX = x
		}
		if x > maxX {
			maxX = x
		}
		if y < minY {
			minY = y
		}
		if y > maxY {
			maxY = y
		}
		hasPoint = true
	}
	moveTo := func(x, y float64) {
		path.Commands = append(path.Commands, &entity.PathMoveTo{X: x, Y: y})
		updateBounds(x, y)
	}
	lineTo := func(x, y float64) {
		path.Commands = append(path.Commands, &entity.PathLineTo{X: x, Y: y})
		updateBounds(x, y)
	}
	curveTo := func(x1, y1, x2, y2, x3, y3 float64) {
		path.Commands = append(path.Commands, &entity.PathCurveTo{X1: x1, Y1: y1, X2: x2, Y2: y2, X3: x3, Y3: y3})
		updateBounds(x1, y1)
		updateBounds(x2, y2)
		updateBounds(x3, y3)
	}
	quadTo := func(cx0, cy0 *float64, ctrlX, ctrlY, endX, endY float64) {
		c1x := (*cx0 + 2*ctrlX) / 3
		c1y := (*cy0 + 2*ctrlY) / 3
		c2x := (2*ctrlX + endX) / 3
		c2y := (2*ctrlY + endY) / 3
		curveTo(c1x, c1y, c2x, c2y, endX, endY)
		*cx0, *cy0 = endX, endY
	}
	tagKind := func(i int) byte {
		return tags[i] & 0x03
	}
	const (
		conicTag = byte(0)
		onTag    = byte(1)
		cubicTag = byte(2)
	)
	start := 0
	for _, end := range contours {
		if end < start || end >= len(points) {
			start = end + 1
			continue
		}
		firstX, firstY := pointAt(start)
		lastX, lastY := pointAt(end)
		var curX, curY, contourStartX, contourStartY float64
		i := start
		switch {
		case tagKind(start) == onTag:
			moveTo(firstX, firstY)
			curX, curY = firstX, firstY
			contourStartX, contourStartY = firstX, firstY
			i = start + 1
		case tagKind(end) == onTag:
			moveTo(lastX, lastY)
			curX, curY = lastX, lastY
			contourStartX, contourStartY = lastX, lastY
		default:
			midX, midY := midpoint(points[start], points[end])
			moveTo(midX, midY)
			curX, curY = midX, midY
			contourStartX, contourStartY = midX, midY
		}
		for i <= end {
			switch tagKind(i) {
			case onTag:
				x, y := pointAt(i)
				lineTo(x, y)
				curX, curY = x, y
				i++
			case conicTag:
				ctrlX, ctrlY := pointAt(i)
				if i == end {
					quadTo(&curX, &curY, ctrlX, ctrlY, contourStartX, contourStartY)
					i++
					continue
				}
				switch tagKind(i + 1) {
				case onTag:
					nextX, nextY := pointAt(i + 1)
					quadTo(&curX, &curY, ctrlX, ctrlY, nextX, nextY)
					i += 2
				case conicTag:
					midX, midY := midpoint(points[i], points[i+1])
					quadTo(&curX, &curY, ctrlX, ctrlY, midX, midY)
					i++
				default:
					lineTo(ctrlX, ctrlY)
					curX, curY = ctrlX, ctrlY
					i++
				}
			case cubicTag:
				if i+2 > end {
					i = end + 1
					continue
				}
				c1x, c1y := pointAt(i)
				c2x, c2y := pointAt(i + 1)
				endX, endY := pointAt(i + 2)
				curveTo(c1x, c1y, c2x, c2y, endX, endY)
				curX, curY = endX, endY
				i += 3
			default:
				i++
			}
		}
		path.Commands = append(path.Commands, &entity.PathClose{})
		start = end + 1
	}
	if !hasPoint {
		return nil
	}
	path.Bounds = [4]float64{minX, minY, maxX, maxY}
	return path
}
