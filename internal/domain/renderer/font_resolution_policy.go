package renderer

import (
	"hash/maphash"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
	"github.com/dh-kam/pdf-go/internal/infrastructure/font/cff"
	"github.com/dh-kam/pdf-go/internal/infrastructure/font/truetype"
	"github.com/dh-kam/pdf-go/internal/infrastructure/font/type1"
)

type defaultFontCandidateResolver struct{}

func (defaultFontCandidateResolver) ResolveCandidate(e *Evaluator, dict *entity.Dict, subtype, baseFont string, embeddedFontData []byte, embeddedErr error) entity.Font {
	switch subtype {
	case "Type1":
		return e.resolveType1FontCandidate(baseFont, embeddedFontData, embeddedErr)
	case "CIDFontType0":
		return e.newEmbeddedCIDFontType0Candidate(embeddedFontData, embeddedErr)
	case "TrueType", "CIDFontType2":
		return e.newEmbeddedTrueTypeFont(embeddedFontData, embeddedErr)
	case "Type0":
		return e.resolveType0FontCandidate(dict, baseFont)
	case "Type3":
		return e.resolveType3FontCandidate(dict, baseFont)
	default:
		return nil
	}
}

func (e *Evaluator) resolveType1FontCandidate(baseFont string, embeddedFontData []byte, embeddedErr error) entity.Font {
	// Default: embedded-first — use the actual embedded Type1 font data.
	if font := e.newEmbeddedType1Font(embeddedFontData, embeddedErr); font != nil {
		return font
	}
	if preferred, ok := e.preferredFallbackFont(baseFont); ok {
		return preferred
	}
	return nil
}

func (e *Evaluator) resolveType0FontCandidate(dict *entity.Dict, baseFont string) entity.Font {
	descendantDict, ok := e.resolveFirstDescendantFontDict(dict)
	if !ok || descendantDict == nil {
		return nil
	}

	subtypeName := nameValueForEncoding(descendantDict.Get(pdfNameSubtype))
	deferMetrics := subtypeName == "CIDFontType2"
	font, descEmbeddedData, descEmbeddedErr, err := e.getFontFromDictDetailed(descendantDict, baseFont, deferMetrics)
	if err != nil {
		return nil
	}

	// CIDFontType2 descendants must be treated as CID fonts so text is split
	// into 2-byte CIDs before glyph lookup.
	if subtypeName == "CIDFontType0" {
		font = e.wrapCIDFontType0CWithCIDToGIDMap(font)
	}
	metricsApplied := !deferMetrics
	if subtypeName == "CIDFontType2" {
		cidToGID := descendantDict.Get(pdfNameCIDToGIDMap)
		isIdentity := cidToGID == nil
		if cidToGIDName, ok := cidToGID.(entity.Name); ok && cidToGIDName.Value() == "Identity" {
			isIdentity = true
		}
		if font != nil && !font.IsCIDFont() {
			if cidToGIDMap, ok := e.parseCIDToGIDMap(cidToGID); ok {
				font = &cidToGIDMappedFont{
					base:     font,
					cidToGID: cidToGIDMap,
				}
				font = e.applyFontMetricsFromDict(descendantDict, font)
				metricsApplied = true
			} else if isIdentity {
				toUnicode := e.parseType0ToUnicodeMap(dict)
				preferToUnicodeCMap := e.shouldUseToUnicodeCMapForCIDIdentityCached(
					baseFont,
					toUnicode,
					descEmbeddedData,
					descEmbeddedErr,
				)
				useExternalUnicodeCMap := unwrapTrueTypeFont(font) != nil && (descEmbeddedErr != nil || len(descEmbeddedData) == 0)
				font = &cidIdentityFont{
					base:                   font,
					toUnicode:              toUnicode,
					preferToUnicodeCMap:    preferToUnicodeCMap,
					useExternalUnicodeCMap: useExternalUnicodeCMap,
				}
				// Poppler's GfxCIDFont keeps /W and /DW advances keyed by CID.
				// Apply metrics after the wrapper so CharCodeToGlyph uses the
				// CID map rather than the embedded TrueType cmap glyph key.
				font = e.applyFontMetricsFromDict(descendantDict, font)
				metricsApplied = true
			}
		}
	}
	if !metricsApplied && font != nil {
		font = e.applyFontMetricsFromDict(descendantDict, font)
	}

	// ISO 32000-1 §9.7.6 & Poppler GfxCIDFont: when a Type0 font's /Encoding
	// is an embedded custom CMap stream (e.g. WinCharSetFFFF-H2), map raw
	// character codes to CIDs before descendant CIDToGIDMap and /W width lookup.
	if font != nil {
		if encodingCMap := e.parseType0EncodingCMap(dict); encodingCMap != nil {
			font = &cidCMapEncodedFont{
				base: font,
				cmap: encodingCMap,
			}
		}
	}

	return font
}

func unwrapTrueTypeFont(font entity.Font) *truetype.Font {
	if font == nil {
		return nil
	}
	if ttf, ok := font.(*truetype.Font); ok {
		return ttf
	}
	if unwrapper, ok := font.(fontBaseUnwrapper); ok {
		return unwrapTrueTypeFont(unwrapper.BaseFont())
	}
	return nil
}

func (e *Evaluator) shouldUseToUnicodeCMapForCIDIdentityCached(baseFont string, toUnicode map[uint32]rune, embeddedFontData []byte, embeddedErr error) bool {
	if len(toUnicode) == 0 || !isLatinCIDIdentityFallbackFont(baseFont) || !isSimpleLatinToUnicodeMap(toUnicode) {
		return false
	}
	if embeddedErr != nil || len(embeddedFontData) == 0 {
		return true
	}
	return e.newEmbeddedTrueTypeFont(embeddedFontData, embeddedErr) == nil
}

func shouldUseToUnicodeCMapForCIDIdentity(baseFont string, toUnicode map[uint32]rune, embeddedFontData []byte, embeddedErr error) bool {
	return shouldAutoUseToUnicodeCMapForCIDIdentity(baseFont, toUnicode, embeddedFontData, embeddedErr)
}

func shouldAutoUseToUnicodeCMapForCIDIdentity(baseFont string, toUnicode map[uint32]rune, embeddedFontData []byte, embeddedErr error) bool {
	if len(toUnicode) == 0 || !isLatinCIDIdentityFallbackFont(baseFont) || !isSimpleLatinToUnicodeMap(toUnicode) {
		return false
	}
	if embeddedErr != nil || len(embeddedFontData) == 0 {
		return true
	}
	_, err := truetype.NewFontFromBytes(embeddedFontData)
	return err != nil
}

func isLatinCIDIdentityFallbackFont(baseFont string) bool {
	switch strings.TrimSpace(stripSubsetPrefix(baseFont)) {
	case "ArialMT", "Arial", "Helvetica", "HelveticaNeue", "Times-Roman", "Courier":
		return true
	default:
		return false
	}
}

func isSimpleLatinToUnicodeMap(toUnicode map[uint32]rune) bool {
	if len(toUnicode) == 0 {
		return false
	}
	for _, r := range toUnicode {
		switch {
		case r >= 0x20 && r <= 0x7e:
			continue
		case r >= 0xa0 && r <= 0xff:
			continue
		case r == 0x2022 || r == 0x2013 || r == 0x2014:
			continue
		default:
			return false
		}
	}
	return true
}

func (e *Evaluator) wrapCIDFontType0CWithCIDToGIDMap(font entity.Font) entity.Font {
	if font == nil {
		return font
	}
	if font.IsCIDFont() {
		return font
	}
	// Poppler SplashOutputDev loads raw CIDFontType0/CIDFontType0C descendants
	// through loadCIDFont without passing a codeToGID map.
	return &cidDirectFont{base: font}
}

func (e *Evaluator) resolveFirstDescendantFontDict(dict *entity.Dict) (*entity.Dict, bool) {
	descendantFonts, ok := dict.Get(pdfNameDescendantFonts).(*entity.Array)
	if !ok || descendantFonts.Len() == 0 {
		return nil, false
	}

	descendant := descendantFonts.Get(0)
	if descendantDict, ok := descendant.(*entity.Dict); ok {
		return descendantDict, true
	}

	ref, ok := descendant.(entity.Ref)
	if !ok || e.xref == nil {
		return nil, false
	}

	resolved, err := e.xref.Fetch(ref)
	if err != nil {
		return nil, false
	}

	descendantDict, ok := resolved.(*entity.Dict)
	return descendantDict, ok
}

func (e *Evaluator) parseCIDToGIDMap(obj entity.Object) (map[uint32]uint32, bool) {
	stream, ok := e.resolveStreamObject(obj)
	if !ok {
		return nil, false
	}

	data, err := e.decodeEntityStream(stream)
	if err != nil || len(data) == 0 {
		data = stream.RawBytes()
	}
	if len(data) < 2 {
		return nil, false
	}

	result := make(map[uint32]uint32, len(data)/2)
	for i := 0; i+1 < len(data); i += 2 {
		gid := uint32(data[i])<<8 | uint32(data[i+1])
		if gid == 0 {
			continue
		}
		result[uint32(i/2)] = gid
	}
	if len(result) == 0 {
		return nil, false
	}
	return result, true
}

// parseType0EncodingCMap parses an embedded custom CMap stream from a Type0
// font's /Encoding entry, returning a charCode→CID mapper for begincidchar and
// begincidrange definitions. Predefined named encodings (e.g. /Identity-H)
// return nil.
func (e *Evaluator) parseType0EncodingCMap(dict *entity.Dict) *type0EncodingCMap {
	if dict == nil {
		return nil
	}
	encObj := dict.Get(pdfNameEncoding)
	if encObj == nil {
		return nil
	}
	stream, ok := e.resolveStreamObject(encObj)
	if !ok {
		return nil
	}
	data, err := e.decodeEntityStream(stream)
	if err != nil || len(data) == 0 {
		return nil
	}
	return parseCIDEncodingCMapData(data)
}

func parseCIDEncodingCMapData(data []byte) *type0EncodingCMap {
	tokens := tokenizeCMapData(data)
	var chars map[uint32]uint32
	var ranges []cidCodeRange

	i := 0
	for i < len(tokens) {
		switch tokens[i] {
		case "begincidchar":
			i++
			for i < len(tokens) {
				if tokens[i] == "endcidchar" {
					i++
					break
				}
				if i+1 >= len(tokens) {
					i++
					break
				}
				code, codeOK := parseHexToken(tokens[i])
				cidVal, cidErr := strconv.ParseUint(tokens[i+1], 10, 32)
				if codeOK && cidErr == nil {
					if chars == nil {
						chars = make(map[uint32]uint32)
					}
					chars[code] = uint32(cidVal)
					i += 2
				} else {
					i++
				}
			}
		case "begincidrange":
			i++
			for i < len(tokens) {
				if tokens[i] == "endcidrange" {
					i++
					break
				}
				if i+2 >= len(tokens) {
					i++
					break
				}
				lo, loOK := parseHexToken(tokens[i])
				hi, hiOK := parseHexToken(tokens[i+1])
				cidVal, cidErr := strconv.ParseUint(tokens[i+2], 10, 32)
				if loOK && hiOK && cidErr == nil && lo <= hi {
					ranges = append(ranges, cidCodeRange{
						lo:       lo,
						hi:       hi,
						cidStart: uint32(cidVal),
					})
					i += 3
				} else {
					i++
				}
			}
		default:
			i++
		}
	}

	if len(chars) == 0 && len(ranges) == 0 {
		return nil
	}
	sort.SliceStable(ranges, func(a, b int) bool {
		if ranges[a].lo != ranges[b].lo {
			return ranges[a].lo < ranges[b].lo
		}
		return ranges[a].hi < ranges[b].hi
	})
	var prefixMaxHi []uint32
	if len(ranges) > 0 {
		prefixMaxHi = make([]uint32, len(ranges))
		maxHi := uint32(0)
		for idx, r := range ranges {
			if idx == 0 || r.hi > maxHi {
				maxHi = r.hi
			}
			prefixMaxHi[idx] = maxHi
		}
	}
	return &type0EncodingCMap{
		chars:       chars,
		ranges:      ranges,
		prefixMaxHi: prefixMaxHi,
	}
}

// parseType0ToUnicodeMap parses the ToUnicode CMap stream from a Type0 font dict,
// returning a CID→Unicode rune mapping used to resolve glyph IDs via the TrueType cmap.
func (e *Evaluator) parseType0ToUnicodeMap(dict *entity.Dict) map[uint32]rune {
	if dict == nil {
		return nil
	}
	tuObj := dict.Get(pdfNameToUnicode)
	if tuObj == nil {
		return nil
	}
	stream, ok := e.resolveStreamObject(tuObj)
	if !ok {
		return nil
	}
	data, err := e.decodeEntityStream(stream)
	if err != nil || len(data) == 0 {
		return nil
	}
	return parseCIDToUnicodeData(data)
}

// parseCIDToUnicodeData parses a ToUnicode CMap and returns a CID→rune map.
func parseCIDToUnicodeData(data []byte) map[uint32]rune {
	result := make(map[uint32]rune)
	tokens := tokenizeCMapData(data)
	i := 0
	for i < len(tokens) {
		switch tokens[i] {
		case "beginbfchar":
			i = parseBFCharCIDs(tokens, i+1, result)
		case "beginbfrange":
			i = parseBFRangeCIDs(tokens, i+1, result)
		default:
			i++
		}
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

func tokenizeCMapData(data []byte) []string {
	var tokens []string
	i := 0
	for i < len(data) {
		// Skip whitespace
		for i < len(data) && (data[i] == ' ' || data[i] == '\t' || data[i] == '\r' || data[i] == '\n') {
			i++
		}
		if i >= len(data) {
			break
		}
		if data[i] == '<' {
			// Hex string
			j := i + 1
			for j < len(data) && data[j] != '>' {
				j++
			}
			if j >= len(data) {
				break
			}
			tokens = append(tokens, string(data[i:j+1]))
			i = j + 1
		} else if data[i] == '[' {
			// Array
			tokens = append(tokens, "[")
			i++
		} else if data[i] == ']' {
			tokens = append(tokens, "]")
			i++
		} else if data[i] == '%' {
			// Comment: skip to end of line
			for i < len(data) && data[i] != '\n' {
				i++
			}
		} else {
			// Word
			j := i
			for j < len(data) && data[j] != ' ' && data[j] != '\t' && data[j] != '\r' && data[j] != '\n' && data[j] != '<' && data[j] != '[' && data[j] != ']' {
				j++
			}
			tokens = append(tokens, string(data[i:j]))
			i = j
		}
	}
	return tokens
}

func parseBFCharCIDs(tokens []string, start int, result map[uint32]rune) int {
	i := start
	for i+1 < len(tokens) {
		if tokens[i] == "endbfchar" {
			return i + 1
		}
		src, srcOK := parseHexToken(tokens[i])
		dst, dstOK := parseHexToken(tokens[i+1])
		if srcOK && dstOK {
			result[src] = rune(dst)
			i += 2
		} else {
			i++
		}
	}
	return i
}

func parseBFRangeCIDs(tokens []string, start int, result map[uint32]rune) int {
	i := start
	for i+2 < len(tokens) {
		if tokens[i] == "endbfrange" {
			return i + 1
		}
		lo, loOK := parseHexToken(tokens[i])
		hi, hiOK := parseHexToken(tokens[i+1])
		if !loOK || !hiOK {
			i++
			continue
		}
		// Third element: hex string (sequential range) or array
		if tokens[i+2] == "[" {
			// Array form: each element maps lo+j → element[j]
			i += 3
			j := uint32(0)
			for i < len(tokens) && tokens[i] != "]" {
				if v, ok := parseHexToken(tokens[i]); ok && lo+j <= hi {
					result[lo+j] = rune(v)
					j++
				}
				i++
			}
			if i < len(tokens) {
				i++ // skip "]"
			}
		} else if base, baseOK := parseHexToken(tokens[i+2]); baseOK {
			// Sequential range: lo+j → base+j
			const maxBFRangeSpan = 65536
			if lo <= hi && hi-lo < maxBFRangeSpan {
				for code := uint64(lo); code <= uint64(hi); code++ {
					result[uint32(code)] = rune(base + uint32(code-uint64(lo)))
				}
			}
			i += 3
		} else {
			i++
		}
	}
	return i
}

func parseHexToken(s string) (uint32, bool) {
	if len(s) < 2 || s[0] != '<' || s[len(s)-1] != '>' {
		return 0, false
	}
	hex := s[1 : len(s)-1]
	var v uint32
	for _, c := range hex {
		v <<= 4
		switch {
		case c >= '0' && c <= '9':
			v |= uint32(c - '0')
		case c >= 'a' && c <= 'f':
			v |= uint32(c-'a') + 10
		case c >= 'A' && c <= 'F':
			v |= uint32(c-'A') + 10
		default:
			return 0, false
		}
	}
	return v, true
}

const maxSharedEmbeddedFontCacheEntries = 512

var (
	sharedEmbeddedType1FontCacheMu sync.RWMutex
	sharedEmbeddedType1FontCache   = make(map[embeddedFontCacheKey]entity.Font)

	sharedEmbeddedCFFFontCacheMu sync.RWMutex
	sharedEmbeddedCFFFontCache   = make(map[embeddedFontCacheKey]*cff.Font)

	sharedEmbeddedTrueTypeFontCacheMu sync.RWMutex
	sharedEmbeddedTrueTypeFontCache   = make(map[embeddedFontCacheKey]entity.Font)
)

func embeddedCFFFontFromBytes(fontData []byte) (*cff.Font, error) {
	key, cacheable := embeddedFontDataCacheKey(fontData)
	if cacheable {
		sharedEmbeddedCFFFontCacheMu.RLock()
		cached := sharedEmbeddedCFFFontCache[key]
		sharedEmbeddedCFFFontCacheMu.RUnlock()
		if cached != nil {
			return cached, nil
		}
	}

	cffFont, err := cff.NewFont(fontData)
	if err != nil {
		return nil, err
	}
	if cacheable {
		sharedEmbeddedCFFFontCacheMu.Lock()
		if len(sharedEmbeddedCFFFontCache) >= maxSharedEmbeddedFontCacheEntries {
			clear(sharedEmbeddedCFFFontCache)
		}
		sharedEmbeddedCFFFontCache[key] = cffFont
		sharedEmbeddedCFFFontCacheMu.Unlock()
	}
	return cffFont, nil
}

func (e *Evaluator) newEmbeddedType1Font(fontData []byte, fontErr error) entity.Font {
	if fontErr != nil {
		return nil
	}

	if font := e.embeddedType1FontFromBytes(fontData); font != nil {
		return font
	}

	// Type1 parser failed — try CFF (Type1C) format via FreeType.
	// PDF embeds CFF fonts in FontFile3 streams; they use glyph names for encoding.
	cffFont, cffErr := embeddedCFFFontFromBytes(fontData)
	if cffErr == nil {
		return cffFont
	}
	return nil
}

func (e *Evaluator) embeddedType1FontFromBytes(fontData []byte) entity.Font {
	key, cacheable := embeddedFontDataCacheKey(fontData)
	if cacheable {
		if e != nil && e.type1FontCache != nil {
			if cached := e.type1FontCache[key]; cached != nil {
				return cached
			}
		}
		sharedEmbeddedType1FontCacheMu.RLock()
		cached := sharedEmbeddedType1FontCache[key]
		sharedEmbeddedType1FontCacheMu.RUnlock()
		if cached != nil {
			if e != nil {
				e.ensureType1FontCache()[key] = cached
			}
			return cached
		}
	}

	font, err := type1.NewFontFromBytes(fontData)
	if err != nil {
		return nil
	}
	if cacheable {
		if e != nil {
			e.ensureType1FontCache()[key] = font
		}
		sharedEmbeddedType1FontCacheMu.Lock()
		if len(sharedEmbeddedType1FontCache) >= maxSharedEmbeddedFontCacheEntries {
			clear(sharedEmbeddedType1FontCache)
		}
		sharedEmbeddedType1FontCache[key] = font
		sharedEmbeddedType1FontCacheMu.Unlock()
	}
	return font
}

func (e *Evaluator) newEmbeddedCIDFontType0Candidate(fontData []byte, fontErr error) entity.Font {
	if fontErr != nil {
		return nil
	}
	if looksLikeCFFEmbeddedFont(fontData) {
		if cffFont, cffErr := embeddedCFFFontFromBytes(fontData); cffErr == nil {
			return e.wrapCIDFontType0CWithCIDToGIDMap(cffFont)
		}
	}
	return e.newEmbeddedTrueTypeFont(fontData, fontErr)
}

func looksLikeCFFEmbeddedFont(fontData []byte) bool {
	if len(fontData) < 4 {
		return false
	}
	major := fontData[0]
	headerSize := fontData[2]
	offSize := fontData[3]
	return major == 1 && headerSize >= 4 && offSize >= 1 && offSize <= 4
}

func (e *Evaluator) shouldTrustEmbeddedType1CFont(dict *entity.Dict) bool {
	if dict == nil || nameValueForEncoding(dict.Get(pdfNameSubtype)) != "Type1" {
		return false
	}
	fontData, err := e.getEmbeddedFontData(dict)
	return err == nil && looksLikeCFFEmbeddedFont(fontData)
}

func (e *Evaluator) newEmbeddedTrueTypeFont(fontData []byte, fontErr error) entity.Font {
	if fontErr != nil {
		return nil
	}

	if key, cacheable := embeddedFontDataCacheKey(fontData); cacheable {
		if e != nil && e.trueTypeFontCache != nil {
			if cached := e.trueTypeFontCache[key]; cached != nil {
				return cached
			}
		}
		sharedEmbeddedTrueTypeFontCacheMu.RLock()
		cached := sharedEmbeddedTrueTypeFontCache[key]
		sharedEmbeddedTrueTypeFontCacheMu.RUnlock()
		if cached != nil {
			if e != nil {
				e.ensureTrueTypeFontCache()[key] = cached
			}
			return cached
		}
		font, err := truetype.NewFontFromBytes(fontData)
		if err != nil {
			return nil
		}
		if e != nil {
			e.ensureTrueTypeFontCache()[key] = font
		}
		sharedEmbeddedTrueTypeFontCacheMu.Lock()
		if len(sharedEmbeddedTrueTypeFontCache) >= maxSharedEmbeddedFontCacheEntries {
			clear(sharedEmbeddedTrueTypeFontCache)
		}
		sharedEmbeddedTrueTypeFontCache[key] = font
		sharedEmbeddedTrueTypeFontCacheMu.Unlock()
		return font
	}

	font, err := truetype.NewFontFromBytes(fontData)
	if err != nil {
		return nil
	}
	return font
}

var embeddedFontCacheSeed = maphash.MakeSeed()

func embeddedFontDataCacheKey(fontData []byte) (embeddedFontCacheKey, bool) {
	if len(fontData) == 0 {
		return embeddedFontCacheKey{}, false
	}
	var h maphash.Hash
	h.SetSeed(embeddedFontCacheSeed)
	_, _ = h.Write(fontData)
	key := embeddedFontCacheKey{
		hash: h.Sum64(),
		size: len(fontData),
	}
	copy(key.head[:], fontData)
	if len(fontData) >= len(key.tail) {
		copy(key.tail[:], fontData[len(fontData)-len(key.tail):])
	} else {
		copy(key.tail[:], fontData)
	}
	return key, true
}
