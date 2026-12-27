// Package xref implements PDF cross-reference table parsing and object resolution.
package xref

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strconv"
	"sync"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
	"github.com/dh-kam/pdf-go/internal/domain/errors"
	"github.com/dh-kam/pdf-go/internal/domain/repository"
	"github.com/dh-kam/pdf-go/internal/infrastructure/pdf/crypto"
	"github.com/dh-kam/pdf-go/internal/infrastructure/pdf/parser"
)

// Table implements the XRef interface.
const (
	maxTotalCachedObjectStreamBytes = 32 * 1024 * 1024 // 32 MB
	maxXRefObjectNum                = 2_000_000        // Hard cap preventing OOM bombs via huge startNum
	maxPrevChainDepth               = 64               // Prevent infinite /Prev cycles
)

type parsedObjectStream struct {
	decodedData []byte
	firstOffset int
	offsets     []int
	objNumbers  []int64
}

func (p *parsedObjectStream) cacheBytes() int {
	return len(p.decodedData)
}

type Table struct {
	mu                  sync.RWMutex
	recoveryMu          sync.Mutex
	entries             []*repository.XRefEntry
	trailer             *entity.Dict
	catalog             *entity.Dict
	cache               map[entity.Ref]entity.Object
	stream              []byte // Raw PDF data
	encryption          *crypto.EncryptionHandler
	encryptObjNum       uint32
	hasEncryptObjNum    bool
	fileID              []byte
	syntheticCatalog    bool
	linearizedPageCount int

	objStreamLocations  map[uint32]objectStreamLocation
	objStreamIndexBuilt bool
	objectStreamCache   map[uint32]*parsedObjectStream
	objectStreamBytes   int
}

func (t *Table) getCachedObjectStream(key uint32) (*parsedObjectStream, bool) {
	t.mu.RLock()
	parsed, ok := t.objectStreamCache[key]
	t.mu.RUnlock()
	return parsed, ok && parsed != nil
}

func (t *Table) cacheParsedObjectStream(key uint32, parsed *parsedObjectStream) {
	if parsed == nil {
		return
	}
	entryBytes := parsed.cacheBytes()
	if entryBytes > maxTotalCachedObjectStreamBytes {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	existingBytes := 0
	if existing, ok := t.objectStreamCache[key]; ok && existing != nil {
		existingBytes = existing.cacheBytes()
	}
	if t.objectStreamBytes-existingBytes+entryBytes > maxTotalCachedObjectStreamBytes {
		return
	}
	if t.objectStreamCache == nil {
		t.objectStreamCache = make(map[uint32]*parsedObjectStream)
	}
	t.objectStreamCache[key] = parsed
	t.objectStreamBytes = t.objectStreamBytes - existingBytes + entryBytes
}

func (x *Table) getEntry(objNum int) (*repository.XRefEntry, bool) {
	if objNum < 0 {
		return nil, false
	}
	x.mu.RLock()
	defer x.mu.RUnlock()
	if objNum >= len(x.entries) || x.entries[objNum] == nil {
		return nil, false
	}
	return x.entries[objNum], true
}

func (x *Table) encryptionForRef(ref entity.Ref) *crypto.EncryptionHandler {
	x.mu.RLock()
	enc := x.encryption
	hasEncryptObjNum := x.hasEncryptObjNum
	encryptObjNum := x.encryptObjNum
	trailer := x.trailer
	x.mu.RUnlock()

	if enc == nil || !enc.IsAuthenticated() {
		return nil
	}
	if hasEncryptObjNum && ref.Num() == encryptObjNum {
		return nil
	}
	if !hasEncryptObjNum && trailer != nil {
		if raw := trailer.GetRaw(entity.Name("/Encrypt")); raw != nil {
			if encRef, ok := raw.(entity.Ref); ok && ref.Num() == encRef.Num() {
				return nil
			}
		}
	}
	return enc
}

func (x *Table) ensureEntryIndex(objNum int) bool {
	if objNum < 0 || objNum > maxXRefObjectNum {
		return false
	}
	if len(x.entries) <= objNum {
		newCap := max(objNum+1, len(x.entries)*2)
		if newCap > maxXRefObjectNum+1 {
			newCap = maxXRefObjectNum + 1
		}
		grown := make([]*repository.XRefEntry, objNum+1, newCap)
		copy(grown, x.entries)
		x.entries = grown
	}
	return true
}

type objectStreamLocation struct {
	streamNum uint32
	index     uint16
}

// NewTable creates a new XRef table.
func NewTable(data []byte) *Table {
	return &Table{
		entries:             make([]*repository.XRefEntry, 0),
		cache:               make(map[entity.Ref]entity.Object),
		stream:              data,
		objStreamLocations:  make(map[uint32]objectStreamLocation),
		objStreamIndexBuilt: false,
	}
}

// SetEncryptionHandler sets the encryption handler for decrypting objects.
func (x *Table) SetEncryptionHandler(handler *crypto.EncryptionHandler) {
	x.mu.Lock()
	x.encryption = handler
	x.mu.Unlock()
}

// EncryptionHandler returns the encryption handler.
func (x *Table) EncryptionHandler() *crypto.EncryptionHandler {
	x.mu.RLock()
	enc := x.encryption
	x.mu.RUnlock()
	return enc
}

// UsesSyntheticCatalog returns true when catalog/pages were rebuilt from raw page scans.
func (x *Table) UsesSyntheticCatalog() bool {
	return x.syntheticCatalog
}

// LinearizedPageCount returns the page count from a linearization dictionary, when present.
func (x *Table) LinearizedPageCount() (int, bool) {
	if x.linearizedPageCount <= 0 {
		return 0, false
	}
	return x.linearizedPageCount, true
}

// SetFileID sets the file ID used for encryption.
func (x *Table) SetFileID(id []byte) {
	x.fileID = id
}

// FileID returns the file ID.
func (x *Table) FileID() []byte {
	return x.fileID
}

// Parse parses the cross-reference table from PDF data.
func (x *Table) Parse() error {
	// Find the startxref offset. Like upstream Poppler XRef::XRef (XRef.cc:296-317),
	// reconstruct the xref table via object scanning when startxref/xref/trailer is
	// missing or damaged.
	startXRef, err := x.findStartXRef()
	if err != nil {
		if scanErr := x.parseByObjectScanning(); scanErr != nil {
			return errors.Invalid("find_startxref", err)
		}
		x.linearizedPageCount = x.detectLinearizedPageCount()
		return nil
	}

	// Parse XRef table(s) starting from startxref
	if err := x.parseXRefAt(startXRef); err != nil {
		if scanErr := x.parseByObjectScanning(); scanErr != nil {
			return errors.Invalid("parse_xref", err)
		}
		x.linearizedPageCount = x.detectLinearizedPageCount()
		return nil
	}

	// Parse trailer dictionary (if not already parsed by XRef stream)
	if x.trailer == nil {
		if err := x.parseTrailer(); err != nil {
			if scanErr := x.parseByObjectScanning(); scanErr != nil {
				return errors.Invalid("parse_trailer", err)
			}
			x.linearizedPageCount = x.detectLinearizedPageCount()
			return nil
		}
	}

	x.linearizedPageCount = x.detectLinearizedPageCount()

	// Handle incremental updates via trailer /Prev field with cycle and sign protection
	if x.trailer != nil {
		visited := map[uint64]struct{}{startXRef: {}}
		prevOffset, ok := extractValidPrevOffset(x.trailer, uint64(len(x.stream)))
		for depth := 0; ok && depth < maxPrevChainDepth; depth++ {
			if _, seen := visited[prevOffset]; seen {
				break
			}
			visited[prevOffset] = struct{}{}
			x.parsePreviousXRefBestEffort(prevOffset)
			prevOffset, ok = x.findPrevOffsetAt(prevOffset)
		}
	}

	// Resolve catalog
	if err := x.resolveCatalog(); err != nil {
		return errors.Invalid("resolve_catalog", err)
	}

	return nil
}

func extractValidPrevOffset(dict *entity.Dict, streamLen uint64) (uint64, bool) {
	if dict == nil {
		return 0, false
	}
	prevVal := dict.Get(entity.Name("/Prev"))
	if prevVal == nil {
		return 0, false
	}
	var raw int64
	switch v := prevVal.(type) {
	case *entity.Integer:
		raw = v.Value()
	case *entity.Real:
		raw = int64(v.Value())
	default:
		return 0, false
	}
	if raw <= 0 || uint64(raw) >= streamLen {
		return 0, false
	}
	return uint64(raw), true
}

func (x *Table) findPrevOffsetAt(offset uint64) (uint64, bool) {
	if offset >= uint64(len(x.stream)) {
		return 0, false
	}
	windowEnd := offset + 65536
	if windowEnd > uint64(len(x.stream)) {
		windowEnd = uint64(len(x.stream))
	}
	slice := x.stream[offset:windowEnd]
	idx := bytes.Index(slice, []byte("trailer"))
	if idx < 0 {
		return 0, false
	}
	lexer := parser.NewLexerBytes(slice[idx+len("trailer"):])
	p := parser.NewParser(lexer, x)
	obj, err := p.ParseObject()
	if err != nil {
		return 0, false
	}
	dict, ok := obj.(*entity.Dict)
	if !ok {
		return 0, false
	}
	return extractValidPrevOffset(dict, uint64(len(x.stream)))
}

func (x *Table) parsePreviousXRefBestEffort(offset uint64) {
	if err := x.parseXRefAt(offset); err != nil {
		// Ignore previous-section failures and keep latest section authoritative.
		return
	}
}

// findStartXRef finds the byte offset of the XRef table.
func (x *Table) findStartXRef() (uint64, error) {
	// Search for "startxref" near the end of file first (standard 1024-byte tail),
	// then fall back to scanning further back in case trailing padding/garbage follows %%EOF.
	data := x.stream
	searchSize := int64(len(data))
	if searchSize > 1024 {
		searchSize = 1024
	}

	startFrom := len(data) - int(searchSize)
	idx := bytes.LastIndex(data[startFrom:], []byte("startxref"))
	if idx == -1 && startFrom > 0 {
		startFrom = 0
		idx = bytes.LastIndex(data, []byte("startxref"))
	}
	if idx == -1 {
		return 0, fmt.Errorf("startxref not found")
	}

	offsetStart := startFrom + idx + len("startxref")
	for offsetStart < len(data) && isWhitespace(data[offsetStart]) {
		offsetStart++
	}
	if offsetStart >= len(data) || !isDigitByte(data[offsetStart]) {
		return 0, fmt.Errorf("invalid startxref offset")
	}

	offsetEnd := offsetStart
	for offsetEnd < len(data) && isDigitByte(data[offsetEnd]) {
		offsetEnd++
	}

	offset, err := strconv.ParseUint(string(data[offsetStart:offsetEnd]), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid startxref offset: %w", err)
	}

	return offset, nil
}

// parseXRefAt parses an XRef table at the given offset.
func (x *Table) parseXRefAt(offset uint64) error {
	if offset >= uint64(len(x.stream)) {
		return fmt.Errorf("xref offset out of bounds")
	}

	lexer := parser.NewLexerBytesNoNumberValue(x.stream[offset:])

	// Check if this is a traditional XRef table or XRef stream
	token, err := lexer.NextToken()
	if err != nil {
		return err
	}

	if token.Type == parser.TokenKeyword && token.Value == "xref" {
		return x.parseTraditionalXRef(lexer)
	}

	// Otherwise, it should be an XRef stream (starts with object number)
	// Try to parse as XRef stream first
	err = x.parseXRefStream(offset)
	if err != nil {
		// XRef stream parsing failed, fall back to object scanning
		return x.parseByObjectScanning()
	}
	return nil
}

// parseTraditionalXRef parses a traditional XRef table.
func (x *Table) parseTraditionalXRef(lexer *parser.Lexer) error {
	for {
		// Read subsection header: "start count"
		// Read start number
		startToken, err := lexer.NextToken()
		if err != nil {
			// End of XRef table
			break
		}
		if startToken.Type != parser.TokenNumber {
			// Not a subsection header, must be end of xref
			break
		}

		startNum := tokenInt64(startToken)

		// Read count number
		countToken, err := lexer.NextToken()
		if err != nil {
			return fmt.Errorf("expected count number, got error: %w", err)
		}
		if countToken.Type != parser.TokenNumber {
			return fmt.Errorf("expected count number, got %s", countToken.Type)
		}
		count := tokenInt64(countToken)
		if startNum < 0 || count < 0 || startNum > maxXRefObjectNum || count > maxXRefObjectNum || startNum+count > maxXRefObjectNum+1 {
			return fmt.Errorf("xref subsection out of bounds: start=%d count=%d", startNum, count)
		}
		if count > 0 && !x.ensureEntryIndex(int(startNum+count-1)) {
			return fmt.Errorf("xref object number out of bounds: %d", startNum+count-1)
		}

		// Read entries
		for i := int64(0); i < count; i++ {
			entry, err := x.readXRefEntryFromLexer(lexer)
			if err != nil {
				return err
			}

			objNum := int(startNum + i)
			// Keep the first-seen entry for one object number.
			// Parse() starts from the latest xref and then follows /Prev, so
			// this preserves newer offsets and avoids old incremental sections
			// overriding them.
			if x.entries[objNum] == nil {
				x.entries[objNum] = entry
			}
		}
	}

	return nil
}

// parseInt64 parses an int64 from a string.
func parseInt64(s string) int64 {
	var result int64
	var sign int64 = 1

	i := 0
	if len(s) > 0 && (s[0] == '+' || s[0] == '-') {
		if s[0] == '-' {
			sign = -1
		}
		i++
	}

	for ; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			break
		}
		result = result*10 + int64(s[i]-'0')
	}

	return sign * result
}

func tokenInt64(tok parser.Token) int64 {
	if tok.HasNumberValue {
		return tok.IntValue
	}
	return parseInt64(tok.Value)
}

// readXRefEntryFromLexer reads a single XRef entry using the lexer.
// Format: "offset generation [f/n]" (18 bytes + EOL)
func (x *Table) readXRefEntryFromLexer(lexer *parser.Lexer) (*repository.XRefEntry, error) {
	// Read offset (first 10 digits)
	offsetToken, err := lexer.NextToken()
	if err != nil {
		return nil, err
	}
	if offsetToken.Type != parser.TokenNumber {
		return nil, fmt.Errorf("expected offset number, got %s", offsetToken.Type)
	}
	offset := uint64(tokenInt64(offsetToken))

	// Read generation (next 5 digits)
	genToken, err := lexer.NextToken()
	if err != nil {
		return nil, err
	}
	if genToken.Type != parser.TokenNumber {
		return nil, fmt.Errorf("expected generation number, got %s", genToken.Type)
	}
	gen := uint16(tokenInt64(genToken))

	// Read type ('f' or 'n')
	typeToken, err := lexer.NextToken()
	if err != nil {
		return nil, err
	}
	if typeToken.Type != parser.TokenKeyword {
		return nil, fmt.Errorf("expected type keyword, got %s", typeToken.Type)
	}
	typ := typeToken.Value

	entry := &repository.XRefEntry{
		Offset:     offset,
		Generation: gen,
		Type:       repository.EntryTypeUncompressed,
		Free:       typ == "f",
	}

	if entry.Free {
		entry.Type = repository.EntryTypeFree
	}

	return entry, nil
}

// parseXRefStream parses an XRef stream (PDF 1.5+).
func (x *Table) parseXRefStream(offset uint64) error {
	// Use the XRef stream parser in xref_stream.go
	return x.parseXRefStreamWithDetails(offset)
}

// parseTrailer parses the trailer dictionary.
func (x *Table) parseTrailer() error {
	// Find "trailer" keyword
	idx := bytes.LastIndex(x.stream, []byte("trailer"))
	if idx == -1 {
		return fmt.Errorf("trailer not found")
	}

	// Parse trailer dictionary
	// Use bytes.Reader directly to avoid buffering issues
	lexer := parser.NewLexerBytes(x.stream[idx+7:])

	p := parser.NewParser(lexer, x)
	obj, err := p.ParseObject()
	if err != nil {
		return err
	}

	dict, ok := obj.(*entity.Dict)
	if !ok {
		return fmt.Errorf("trailer is not a dictionary")
	}

	x.trailer = dict

	// Extract file ID for encryption
	if idVal := dict.Get(entity.Name("/ID")); idVal != nil {
		if arr, ok := idVal.(*entity.Array); ok && arr.Len() > 0 {
			if id := arr.Get(0); id != nil {
				if str, ok := id.(*entity.String); ok {
					x.fileID = stringToBytes(str)
				}
			}
		}
	}

	x.trailer = dict
	return nil
}

// resolveCatalog resolves the catalog dictionary from the trailer.
func (x *Table) resolveCatalog() error {
	if x.trailer == nil {
		return fmt.Errorf("trailer not parsed")
	}

	tryScanFallback := func(rootErr error) error {
		if err := x.findCatalogInScannedObjects(); err == nil && x.catalog != nil {
			return nil
		}
		return rootErr
	}

	// Get /Root from trailer
	// Note: Get() auto-dereferences, so it might return the catalog directly
	rootVal := x.trailer.Get(entity.Name("/Root"))
	if rootVal == nil {
		return tryScanFallback(fmt.Errorf("catalog root not found"))
	}

	// Check if it's already a catalog dictionary (auto-dereferenced)
	if catalog, ok := rootVal.(*entity.Dict); ok {
		// Verify it's actually a catalog
		if typeVal := catalog.Get(entity.Name("/Type")); typeVal == entity.Name("Catalog") || typeVal == entity.Name("/Catalog") {
			x.catalog = catalog
			return nil
		}
		return tryScanFallback(fmt.Errorf("catalog dictionary has invalid type"))
	}

	// Otherwise, it should be a reference that needs to be fetched
	ref, ok := rootVal.(entity.Ref)
	if !ok {
		return tryScanFallback(fmt.Errorf("catalog root is not a reference or catalog"))
	}

	// Fetch catalog object
	obj, err := x.Fetch(ref)
	if err != nil {
		return tryScanFallback(err)
	}

	catalog, ok := obj.(*entity.Dict)
	if !ok {
		return tryScanFallback(fmt.Errorf("catalog is not a dictionary"))
	}

	x.catalog = catalog
	return nil
}

// Fetch retrieves the object at the given reference.
func (x *Table) Fetch(ref entity.Ref) (entity.Object, error) {
	// Check cache first
	if obj, ok := x.FetchCached(ref); ok {
		return obj, nil
	}

	// Check if entry exists
	objNum := int(ref.Num())
	entry, ok := x.getEntry(objNum)
	if !ok {
		if x.tryRecoverUncompressedEntry(ref, 0) {
			return x.Fetch(ref)
		}
		if x.tryRecoverCompressedEntry(ref) {
			return x.Fetch(ref)
		}
		return nil, errors.NotFoundf("xref_fetch", "object %d not found", ref.Num())
	}

	if entry.Free {
		return nil, errors.NotFoundf("xref_fetch", "object %d is free", ref.Num())
	}

	if entry.Type == repository.EntryTypeUncompressed {
		// Parse object from offset
		obj, err := x.parseObjectAt(entry.Offset, ref)
		if err != nil {
			if x.tryRecoverUncompressedEntry(ref, entry.Offset) {
				return x.Fetch(ref)
			}
			if x.tryRecoverCompressedEntry(ref) {
				return x.Fetch(ref)
			}
			return nil, err
		}

		// Cache the parsed object
		x.Cache(ref, obj)
		return obj, nil
	}

	if entry.Type == repository.EntryTypeCompressed {
		// Object is compressed in an object stream
		// entry.ObjectStreamNumber contains the object stream number
		// entry.ObjectStreamIndex contains the index within the stream
		obj, err := x.parseObjectStream(entry.ObjectStreamNumber, entry.ObjectStreamIndex, ref)
		if err != nil {
			return nil, err
		}

		// Cache the parsed object
		x.Cache(ref, obj)
		return obj, nil
	}

	if x.tryRecoverUncompressedEntry(ref, 0) {
		return x.Fetch(ref)
	}
	if x.tryRecoverCompressedEntry(ref) {
		return x.Fetch(ref)
	}

	return nil, errors.NotFoundf("xref_fetch", "object %d has unsupported type", ref.Num())
}

// FetchCached retrieves a cached object without parsing.
func (x *Table) FetchCached(ref entity.Ref) (entity.Object, bool) {
	x.mu.RLock()
	obj, ok := x.cache[ref]
	x.mu.RUnlock()
	return obj, ok
}

// Cache stores an object in the cache.
func (x *Table) Cache(ref entity.Ref, obj entity.Object) {
	x.mu.Lock()
	if x.cache == nil {
		x.cache = make(map[entity.Ref]entity.Object)
	}
	x.cache[ref] = obj
	x.mu.Unlock()
}

// GetCatalog returns the catalog dictionary.
func (x *Table) GetCatalog() (*entity.Dict, error) {
	x.mu.RLock()
	catalog := x.catalog
	x.mu.RUnlock()
	if catalog == nil {
		return nil, errors.NotFound("get_catalog", fmt.Errorf("catalog not resolved"))
	}
	return catalog, nil
}

// GetTrailer returns the trailer dictionary.
func (x *Table) GetTrailer() (*entity.Dict, error) {
	x.mu.RLock()
	trailer := x.trailer
	x.mu.RUnlock()
	if trailer == nil {
		return nil, errors.NotFound("get_trailer", fmt.Errorf("trailer not parsed"))
	}
	return trailer, nil
}

// GetNumObjects returns the number of objects in the XRef table.
func (x *Table) GetNumObjects() int {
	x.mu.RLock()
	n := len(x.entries)
	x.mu.RUnlock()
	return n
}

// RawData returns the original PDF byte stream.
func (x *Table) RawData() []byte {
	return x.stream
}

// StartXRefOffset returns the latest startxref offset from the original stream.
func (x *Table) StartXRefOffset() (uint64, error) {
	return x.findStartXRef()
}

// parseObjectAt parses an indirect object at the given offset.
func (x *Table) parseObjectAt(offset uint64, ref entity.Ref) (entity.Object, error) {
	if int(offset) >= len(x.stream) {
		return nil, fmt.Errorf("object offset out of bounds")
	}

	lexer := parser.NewLexerBytes(x.stream[offset:])

	// Parse object number and generation (should match what we're looking for)
	// Format: "N N obj"
	token1, err := lexer.NextToken()
	if err != nil {
		return nil, err
	}
	if token1.Type != parser.TokenNumber {
		return nil, fmt.Errorf("expected object number, got %s", token1.Type)
	}

	token2, err := lexer.NextToken()
	if err != nil {
		return nil, err
	}
	if token2.Type != parser.TokenNumber {
		return nil, fmt.Errorf("expected generation number, got %s", token2.Type)
	}

	token3, err := lexer.NextToken()
	if err != nil {
		return nil, err
	}
	if token3.Type != parser.TokenKeyword || token3.Value != "obj" {
		return nil, fmt.Errorf("expected 'obj', got %s %q", token3.Type, token3.Value)
	}

	// Now parse the actual object content using the parser
	p := parser.NewParser(lexer, x)
	obj, err := p.ParseObject()
	if err != nil {
		return nil, err
	}

	// If this is a stream object, extract raw stream bytes and wrap as entity.Stream.
	// The parser returns the dictionary part first; stream data lives in the raw PDF bytes.
	if dict, ok := obj.(*entity.Dict); ok {
		dictEnd := offset + uint64(lexer.Pos())
		if streamData, streamErr := x.extractStreamDataFromDictAfter(dict, offset, dictEnd); streamErr == nil {
			obj = entity.NewStream(dict, streamData)
		}
	}

	// Decrypt the object if encryption is enabled and this is not the encryption dict itself.
	if enc := x.encryptionForRef(ref); enc != nil {
		obj = decryptObjectWithHandler(enc, obj, ref)
	}

	return obj, nil
}

// decryptObject decrypts an object if it's encrypted.
func (x *Table) decryptObject(obj entity.Object, ref entity.Ref) entity.Object {
	enc := x.EncryptionHandler()
	if enc == nil {
		return obj
	}
	return decryptObjectWithHandler(enc, obj, ref)
}

func decryptObjectWithHandler(enc *crypto.EncryptionHandler, obj entity.Object, ref entity.Ref) entity.Object {
	if enc == nil {
		return obj
	}

	switch o := obj.(type) {
	case *entity.String:
		strData := []byte(o.Value())
		if decrypted, err := enc.DecryptStringForObject(strData, ref.Num(), ref.Gen()); err == nil {
			return entity.NewString(string(decrypted))
		}
	case *entity.Dict:
		return decryptDictWithHandler(enc, o, ref)
	case *entity.Stream:
		decryptedDict := o.Dict()
		if decryptedDict != nil {
			decryptedDict = decryptDictWithHandler(enc, decryptedDict, ref)
		}
		decryptedData, err := enc.DecryptStream(o.RawBytes(), ref.Num(), ref.Gen())
		if err != nil {
			return entity.NewStream(decryptedDict, o.RawBytes())
		}
		return entity.NewStream(decryptedDict, decryptedData)
	case *entity.Array:
		decryptedItems := make([]entity.Object, o.Len())
		for i := 0; i < o.Len(); i++ {
			if val := o.Get(i); val != nil {
				decryptedItems[i] = decryptObjectWithHandler(enc, val, ref)
			}
		}
		return entity.NewArray(decryptedItems...)
	}

	return obj
}

// decryptDict decrypts direct string/container values inside a dictionary without dereferencing indirect refs.
func decryptDictWithHandler(enc *crypto.EncryptionHandler, dict *entity.Dict, ref entity.Ref) *entity.Dict {
	for _, key := range dict.Keys() {
		val := dict.GetRaw(key)
		switch v := val.(type) {
		case *entity.String:
			strData := []byte(v.Value())
			if decrypted, err := enc.DecryptStringForObject(strData, ref.Num(), ref.Gen()); err == nil {
				dict.Set(key, entity.NewString(string(decrypted)))
			}
		case *entity.Dict:
			decryptDictWithHandler(enc, v, ref)
		case *entity.Array:
			dict.Set(key, decryptObjectWithHandler(enc, v, ref))
		}
	}
	return dict
}

// ReadUint32 reads a big-endian uint32 from a byte slice.
func ReadUint32(b []byte) uint32 {
	return binary.BigEndian.Uint32(b)
}

// ReadUint16 reads a big-endian uint16 from a byte slice.
func ReadUint16(b []byte) uint16 {
	return binary.BigEndian.Uint16(b)
}

// ParseEncryptionDict parses the encryption dictionary from the trailer.
func (x *Table) ParseEncryptionDict(password string) error {
	if x.trailer == nil {
		return fmt.Errorf("trailer not parsed")
	}

	// Get /Encrypt from trailer without dereferencing so we can record its object number.
	encryptVal := x.trailer.GetRaw(entity.Name("/Encrypt"))
	if encryptVal == nil {
		return nil // No encryption
	}

	// Get the encryption dictionary
	var encryptDict *entity.Dict
	switch v := encryptVal.(type) {
	case entity.Ref:
		x.mu.Lock()
		x.encryptObjNum = v.Num()
		x.hasEncryptObjNum = true
		x.mu.Unlock()

		// Fetch the encryption dictionary
		obj, err := x.Fetch(v)
		if err != nil {
			return fmt.Errorf("failed to fetch encryption dictionary: %w", err)
		}
		var ok bool
		encryptDict, ok = obj.(*entity.Dict)
		if !ok {
			return fmt.Errorf("encryption dictionary is not a dictionary")
		}
	case *entity.Dict:
		encryptDict = v
	default:
		return fmt.Errorf("invalid /Encrypt type: %T", encryptVal)
	}

	// Get file ID for encryption
	var fileID []byte
	if idVal := x.trailer.Get(entity.Name("/ID")); idVal != nil {
		if arr, ok := idVal.(*entity.Array); ok && arr.Len() > 0 {
			if id := arr.Get(0); id != nil {
				if str, ok := id.(*entity.String); ok {
					fileID = stringToBytes(str)
				}
			}
		}
	}

	// Create encryption handler
	handler, err := crypto.CreateEncryptionHandlerFromDict(encryptDict, fileID, password)
	if err != nil {
		return fmt.Errorf("failed to create encryption handler: %w", err)
	}

	x.SetEncryptionHandler(handler)
	return nil
}

// IsEncrypted returns true if the PDF is encrypted.
func (x *Table) IsEncrypted() bool {
	if x.trailer == nil {
		return false
	}

	return x.trailer.GetRaw(entity.Name("/Encrypt")) != nil
}

// IsAuthenticated returns true if the PDF has been successfully authenticated.
func (x *Table) IsAuthenticated() bool {
	enc := x.EncryptionHandler()
	return enc != nil && enc.IsAuthenticated()
}
