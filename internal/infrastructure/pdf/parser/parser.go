// Package parser provides PDF object parsing functionality.
package parser

import (
	"fmt"
	"sync"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
	"github.com/dh-kam/pdf-go/internal/domain/errors"
)

// Parser parses PDF objects from a token stream.
const (
	defaultMaxParseDepth  = 256
	ephemeralRealCap      = 128
	ephemeralStringCap    = 128
	ephemeralArrayCap     = 8
	ephemeralArrayItemCap = 256
	maxParserNameCache    = 256
)

type contentStreamArena struct {
	reals      [ephemeralRealCap]entity.Real
	realIdx    int
	strings    [ephemeralStringCap]entity.String
	stringIdx  int
	arrays     [ephemeralArrayCap]entity.Array
	arrayIdx   int
	arrayItems [ephemeralArrayItemCap]entity.Object
	itemIdx    int
	nameCache  map[string]entity.Object
}

var contentStreamParserPool = sync.Pool{
	New: func() any {
		return &Parser{
			arena: &contentStreamArena{},
		}
	},
}

type Parser struct {
	lexer             *Lexer
	xref              entity.XRef // For resolving indirect references
	buf1              entity.Object
	buf1Start         int
	buf1End           int
	buf2              entity.Object
	buf3              entity.Object
	realCount         int
	realCache         map[float64]*entity.Real
	depth             int
	dictDepth         int
	arrayDepth        int
	maxDepth          int
	contentStreamMode bool
	ephemeralMode     bool
	pooled            bool
	arena             *contentStreamArena
}

func (p *Parser) enterNesting() error {
	limit := p.maxDepth
	if limit <= 0 {
		limit = defaultMaxParseDepth
	}
	if p.depth >= limit {
		return errors.Invalidf("parse_depth", "maximum container nesting depth %d exceeded", limit)
	}
	p.depth++
	return nil
}

func (p *Parser) leaveNesting() {
	if p.depth > 0 {
		p.depth--
	}
}

// NewParser creates a new PDF parser.
func NewParser(lexer *Lexer, xref entity.XRef) *Parser {
	return &Parser{
		lexer: lexer,
		xref:  xref,
	}
}

// NewContentStreamParser creates a PDF parser configured for content streams,
// where indirect object references ("N G R") are syntactically disallowed
// (ISO 32000-1 §7.8.2), eliminating 2-token lookahead on every integer operand.
func NewContentStreamParser(lexer *Lexer, xref entity.XRef) *Parser {
	return &Parser{
		lexer:             lexer,
		xref:              xref,
		contentStreamMode: true,
	}
}

// AcquireContentStreamParser returns a pooled content-stream parser. When
// ephemeral is true, top-level operands (outside dictionaries) are allocated
// from a per-parser arena that callers reset after each operator via
// ResetEphemeralOperands. Call Release when finished parsing the stream.
func AcquireContentStreamParser(lexer *Lexer, xref entity.XRef, ephemeral bool) *Parser {
	p := contentStreamParserPool.Get().(*Parser)
	p.lexer = lexer
	p.xref = xref
	p.buf1 = nil
	p.buf1Start = 0
	p.buf1End = 0
	p.buf2 = nil
	p.buf3 = nil
	p.realCount = 0
	p.realCache = nil
	p.depth = 0
	p.dictDepth = 0
	p.arrayDepth = 0
	p.maxDepth = 0
	p.contentStreamMode = true
	p.ephemeralMode = ephemeral
	p.pooled = true
	p.ResetEphemeralOperands()
	return p
}

// SetEphemeralOperands toggles ephemeral arena allocation on p.
func (p *Parser) SetEphemeralOperands(enabled bool) {
	if p == nil {
		return
	}
	p.ephemeralMode = enabled
}

// ResetForContentStream switches p to a new lexer while keeping its arena and
// per-stream name cache alive.
func (p *Parser) ResetForContentStream(lexer *Lexer) {
	if p == nil {
		return
	}
	p.lexer = lexer
	p.buf1 = nil
	p.buf1Start = 0
	p.buf1End = 0
	p.buf2 = nil
	p.buf3 = nil
	p.depth = 0
	p.dictDepth = 0
	p.arrayDepth = 0
	p.ResetEphemeralOperands()
}

// ResetEphemeralOperands clears and rewinds p's ephemeral operand arena.
// Must only be called after the consumer has finished reading all operands
// produced since the previous reset.
func (p *Parser) ResetEphemeralOperands() {
	if p == nil || p.arena == nil {
		return
	}
	a := p.arena
	a.realIdx = 0
	if a.stringIdx > 0 {
		clear(a.strings[:a.stringIdx])
		a.stringIdx = 0
	}
	if a.arrayIdx > 0 {
		clear(a.arrays[:a.arrayIdx])
		a.arrayIdx = 0
	}
	if a.itemIdx > 0 {
		clear(a.arrayItems[:a.itemIdx])
		a.itemIdx = 0
	}
}

// Release clears references held by p and returns it to the content-stream pool
// when it was obtained via AcquireContentStreamParser.
func (p *Parser) Release() {
	if p == nil || !p.pooled {
		return
	}
	p.ResetEphemeralOperands()
	if p.arena != nil && len(p.arena.nameCache) > 0 {
		clear(p.arena.nameCache)
	}
	p.lexer = nil
	p.xref = nil
	p.buf1 = nil
	p.buf2 = nil
	p.buf3 = nil
	p.realCache = nil
	p.ephemeralMode = false
	p.pooled = false
	contentStreamParserPool.Put(p)
}

// HasBufferedObject reports whether ParseObject has a buffered object that
// should be returned before reading additional lexer tokens.
func (p *Parser) HasBufferedObject() bool {
	return p.buf1 != nil
}

// ParseObject parses a single PDF object.
func (p *Parser) ParseObject() (entity.Object, error) {
	obj, _, _, err := p.ParseObjectWithSpan()
	return obj, err
}

// ParseObjectWithSpan parses a single PDF object and returns its byte span
// in the original lexer buffer when available.
func (p *Parser) ParseObjectWithSpan() (entity.Object, int, int, error) {
	if p.buf1 != nil {
		start := p.buf1Start
		end := p.buf1End
		if num, ok := p.buf1.(*entity.Integer); ok {
			next1, err1 := p.lexer.Peek()
			if err1 == nil && next1.Type == TokenNumber {
				if _, err := p.lexer.NextToken(); err != nil {
					return nil, 0, 0, err
				}
				gen, err := tokenIntegerValue(next1)
				if err != nil {
					return nil, 0, 0, errors.Invalid("parse_number", err)
				}
				genEnd := p.lexer.Pos()
				next2, err2 := p.lexer.Peek()
				if err2 == nil && next2.Type == TokenKeyword && next2.Value == "R" {
					if _, err := p.lexer.NextToken(); err != nil {
						return nil, 0, 0, err
					}
					p.buf1 = nil
					p.buf1Start = 0
					p.buf1End = 0
					p.buf2 = nil
					p.buf3 = nil
					return entity.NewRef(uint32(num.Value()), uint16(gen)), start, p.lexer.Pos(), nil
				}
				p.buf1 = entity.NewInteger(gen)
				p.buf1Start = next1.Pos
				p.buf1End = genEnd
				return num, start, end, nil
			}
		}
		obj := p.buf1
		p.buf1 = nil
		p.buf1Start = 0
		p.buf1End = 0
		return obj, start, end, nil
	}

	token, err := p.lexer.NextToken()
	if err != nil {
		return nil, 0, 0, err
	}
	startPos := token.Pos

	// Handle buffered tokens
	if token.Type == TokenKeyword {
		// Check for indirect reference: num gen R
		// buf2 should hold the first number (object number)
		// buf1 should hold the second number (generation number)
		// current token should be "R"
		if p.buf2 != nil && p.buf1 != nil {
			if num, ok := p.buf2.(*entity.Integer); ok {
				if gen, ok := p.buf1.(*entity.Integer); ok {
					if token.Value == "R" {
						// Clear buffer
						result := entity.NewRef(uint32(num.Value()), uint16(gen.Value()))
						p.buf1 = nil
						p.buf1Start = 0
						p.buf1End = 0
						p.buf2 = nil
						p.buf3 = nil
						return result, startPos, p.lexer.Pos(), nil
					}
				}
			}
			// Not an indirect reference, fall through to regular keyword handling
			// The buffered values will be handled by the caller
		}

		// Check for boolean keywords
		if token.Value == "true" {
			return entity.NewBoolean(true), startPos, p.lexer.Pos(), nil
		}
		if token.Value == "false" {
			return entity.NewBoolean(false), startPos, p.lexer.Pos(), nil
		}
		if token.Value == "null" {
			return entity.NewNull(), startPos, p.lexer.Pos(), nil
		}

		// Regular keyword/name — use pre-boxed common Name objects to avoid interface boxing allocs.
		return p.internNameObject(token.Value), startPos, p.lexer.Pos(), nil
	}

	if token.Type == TokenNumber {
		num, err := tokenIntegerValue(token)
		if err != nil {
			return nil, 0, 0, errors.Invalid("parse_number", err)
		}
		numberEnd := p.lexer.Pos()

		if p.contentStreamMode {
			return entity.NewInteger(num), startPos, numberEnd, nil
		}

		// Check if this is the start of an indirect reference (num gen R)
		// We need to peek at the next TWO tokens before consuming anything
		next1, err1 := p.lexer.Peek()
		if err1 == nil && next1.Type == TokenNumber {
			// Second token is a number, now check the third token
			// We need to consume next1 to see what comes after it
			if _, err := p.lexer.NextToken(); err != nil { // consume the generation number
				return nil, 0, 0, err
			}
			gen, err := tokenIntegerValue(next1)
			if err != nil {
				return nil, 0, 0, errors.Invalid("parse_number", err)
			}
			genEnd := p.lexer.Pos()

			// Now peek at the third token
			next2, err2 := p.lexer.Peek()
			if err2 == nil && next2.Type == TokenKeyword && next2.Value == "R" {
				// It IS an indirect reference - consume "R" and return
				if _, err := p.lexer.NextToken(); err != nil { // consume "R"
					return nil, 0, 0, err
				}
				return entity.NewRef(uint32(num), uint16(gen)), startPos, p.lexer.Pos(), nil
			}

			// NOT an indirect reference - we need to "put back" the gen number
			// Since we can't unread tokens, we buffer it
			p.buf1 = entity.NewInteger(gen)
			p.buf1Start = next1.Pos
			p.buf1End = genEnd
		}

		// Just a regular number
		return entity.NewInteger(num), startPos, numberEnd, nil
	}

	if token.Type == TokenReal {
		num, err := tokenRealValue(token)
		if err != nil {
			return nil, 0, 0, errors.Invalid("parse_real", err)
		}
		return p.newReal(num), startPos, p.lexer.Pos(), nil
	}

	if token.Type == TokenString {
		return p.newString(token.Value, false), startPos, p.lexer.Pos(), nil
	}

	if token.Type == TokenHexString {
		// Decode hex string
		decoded, err := decodeHexString(token.Value)
		if err != nil {
			return nil, 0, 0, errors.Invalid("decode_hex_string", err)
		}
		return p.newString(decoded, true), startPos, p.lexer.Pos(), nil
	}

	if token.Type == TokenDictStart {
		obj, err := p.parseDict()
		return obj, startPos, p.lexer.Pos(), err
	}

	if token.Type == TokenArrayStart {
		obj, err := p.parseArray()
		return obj, startPos, p.lexer.Pos(), err
	}

	return nil, 0, 0, errors.Invalidf("parse_object", "unexpected token type: %s", token.Type)
}

// parseDict parses a PDF dictionary.
func (p *Parser) parseDict() (entity.Object, error) {
	if err := p.enterNesting(); err != nil {
		return nil, err
	}
	p.dictDepth++
	defer func() {
		p.dictDepth--
		p.leaveNesting()
	}()

	dict := entity.NewDictWithXRefCapacity(p.xref, p.estimateDictCapacity())

	for {
		// Check for buffered value first
		if p.buf1 != nil {
			// We have a buffered value from previous parsing
			// This is an error state for dictionary key parsing
			// Keys are always names (keywords), not numbers
			return nil, errors.Invalidf("parse_dict", "buffered value when expecting dict key: %v", p.buf1)
		}

		token, err := p.lexer.NextToken()
		if err != nil {
			return nil, err
		}

		if token.Type == TokenDictEnd {
			break
		}

		// Key should be a name
		if token.Type != TokenKeyword {
			return nil, errors.Invalidf("parse_dict", "expected name key, got %s", token.Type)
		}

		// Lexer strips the '/' prefix from names, so add it back for dictionary keys.
		key := internPDFDictKey(token.Value)

		// Parse value
		value, err := p.ParseObject()
		if err != nil {
			return nil, err
		}

		dict.Set(key, value)
	}

	return dict, nil
}

func (p *Parser) estimateDictCapacity() int {
	const defaultDictCapacity = 4
	if p == nil || p.lexer == nil || !p.lexer.bytesMode || p.lexer.pos >= len(p.lexer.data) {
		return defaultDictCapacity
	}
	data := p.lexer.data[p.lexer.pos:]
	if len(data) > 512 {
		data = data[:512]
	}
	nameCount := 0
	depth := 0
	for i := 0; i < len(data); i++ {
		switch data[i] {
		case '%':
			for i+1 < len(data) && data[i+1] != '\n' && data[i+1] != '\r' {
				i++
			}
		case '(':
			i = skipLiteralStringEstimate(data, i)
		case '<':
			if i+1 < len(data) && data[i+1] == '<' {
				depth++
				i++
				continue
			}
			i = skipHexStringEstimate(data, i)
		case '>':
			if i+1 < len(data) && data[i+1] == '>' {
				if depth == 0 {
					if nameCount >= 6 {
						return 8
					}
					return defaultDictCapacity
				}
				depth--
				i++
			}
		case '/':
			if depth == 0 {
				nameCount++
				if nameCount >= 6 {
					return 8
				}
			}
		}
	}
	if nameCount >= 6 {
		return 8
	}
	return defaultDictCapacity
}

func skipLiteralStringEstimate(data []byte, start int) int {
	depth := 1
	for i := start + 1; i < len(data); i++ {
		switch data[i] {
		case '\\':
			if i+1 < len(data) {
				i++
			}
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return len(data) - 1
}

func skipHexStringEstimate(data []byte, start int) int {
	for i := start + 1; i < len(data); i++ {
		if data[i] == '>' {
			return i
		}
	}
	return len(data) - 1
}

var preboxedPDFNameObjects = map[string]entity.Object{
	"DeviceGray":      entity.Name("DeviceGray"),
	"DeviceRGB":       entity.Name("DeviceRGB"),
	"DeviceCMYK":      entity.Name("DeviceCMYK"),
	"Pattern":         entity.Name("Pattern"),
	"Indexed":         entity.Name("Indexed"),
	"ICCBased":        entity.Name("ICCBased"),
	"CalGray":         entity.Name("CalGray"),
	"CalRGB":          entity.Name("CalRGB"),
	"Separation":      entity.Name("Separation"),
	"DeviceN":         entity.Name("DeviceN"),
	"Normal":          entity.Name("Normal"),
	"Multiply":        entity.Name("Multiply"),
	"Screen":          entity.Name("Screen"),
	"FlateDecode":     entity.Name("FlateDecode"),
	"DCTDecode":       entity.Name("DCTDecode"),
	"WinAnsiEncoding": entity.Name("WinAnsiEncoding"),
	"Identity-H":      entity.Name("Identity-H"),
	"Identity":        entity.Name("Identity"),
	"Form":            entity.Name("Form"),
	"Image":           entity.Name("Image"),
	"Page":            entity.Name("Page"),
	"Pages":           entity.Name("Pages"),
	"Font":            entity.Name("Font"),
	"Type0":           entity.Name("Type0"),
	"Type1":           entity.Name("Type1"),
	"Type3":           entity.Name("Type3"),
	"TrueType":        entity.Name("TrueType"),
	"Span":            entity.Name("Span"),
	"Artifact":        entity.Name("Artifact"),
	"P":               entity.Name("P"),
	"OC":              entity.Name("OC"),
	"F0":              entity.Name("F0"),
	"F1":              entity.Name("F1"),
	"F2":              entity.Name("F2"),
	"F3":              entity.Name("F3"),
	"F4":              entity.Name("F4"),
	"F5":              entity.Name("F5"),
	"F6":              entity.Name("F6"),
	"F7":              entity.Name("F7"),
	"F8":              entity.Name("F8"),
	"F9":              entity.Name("F9"),
	"F10":             entity.Name("F10"),
	"F11":             entity.Name("F11"),
	"F12":             entity.Name("F12"),
	"GS0":             entity.Name("GS0"),
	"GS1":             entity.Name("GS1"),
	"GS2":             entity.Name("GS2"),
	"GS3":             entity.Name("GS3"),
	"gs0":             entity.Name("gs0"),
	"gs1":             entity.Name("gs1"),
	"Im0":             entity.Name("Im0"),
	"Im1":             entity.Name("Im1"),
	"Im2":             entity.Name("Im2"),
	"CS0":             entity.Name("CS0"),
	"CS1":             entity.Name("CS1"),
	"cs0":             entity.Name("cs0"),
	"cs1":             entity.Name("cs1"),
	"MC0":             entity.Name("MC0"),
	"MC1":             entity.Name("MC1"),
	"R0":              entity.Name("R0"),
	"R1":              entity.Name("R1"),
	"R2":              entity.Name("R2"),
	"C0":              entity.Name("C0"),
	"C1":              entity.Name("C1"),
	"T1_0":            entity.Name("T1_0"),
	"T1_1":            entity.Name("T1_1"),
	"T1_2":            entity.Name("T1_2"),
	"TT0":             entity.Name("TT0"),
	"TT1":             entity.Name("TT1"),
	"TT2":             entity.Name("TT2"),
}

func internPDFNameObject(name string) entity.Object {
	if obj, ok := preboxedPDFNameObjects[name]; ok {
		return obj
	}
	return entity.Name(name)
}

func (p *Parser) internNameObject(name string) entity.Object {
	if obj, ok := preboxedPDFNameObjects[name]; ok {
		return obj
	}
	if p != nil && p.arena != nil {
		if obj, ok := p.arena.nameCache[name]; ok {
			return obj
		}
		obj := entity.Name(name)
		if len(p.arena.nameCache) < maxParserNameCache {
			if p.arena.nameCache == nil {
				p.arena.nameCache = make(map[string]entity.Object, 16)
			}
			p.arena.nameCache[name] = obj
		}
		return obj
	}
	return entity.Name(name)
}

func (p *Parser) newString(value string, isHex bool) *entity.String {
	if p != nil && p.ephemeralMode && p.dictDepth == 0 && p.arena != nil && p.arena.stringIdx < ephemeralStringCap {
		s := &p.arena.strings[p.arena.stringIdx]
		p.arena.stringIdx++
		s.Reset(value, isHex)
		return s
	}
	if isHex {
		return entity.NewHexString(value)
	}
	return entity.NewString(value)
}

func internPDFDictKey(name string) entity.Name {
	switch name {
	case "A":
		return entity.Name("/A")
	case "AIS":
		return entity.Name("/AIS")
	case "Ascent":
		return entity.Name("/Ascent")
	case "BBox":
		return entity.Name("/BBox")
	case "BM":
		return entity.Name("/BM")
	case "BPC":
		return entity.Name("/BPC")
	case "BaseEncoding":
		return entity.Name("/BaseEncoding")
	case "BaseFont":
		return entity.Name("/BaseFont")
	case "BitsPerComponent":
		return entity.Name("/BitsPerComponent")
	case "Border":
		return entity.Name("/Border")
	case "CA":
		return entity.Name("/CA")
	case "CIDSet":
		return entity.Name("/CIDSet")
	case "CIDFontType0":
		return entity.Name("/CIDFontType0")
	case "CIDFontType2":
		return entity.Name("/CIDFontType2")
	case "CIDSystemInfo":
		return entity.Name("/CIDSystemInfo")
	case "CIDToGIDMap":
		return entity.Name("/CIDToGIDMap")
	case "CMapName":
		return entity.Name("/CMapName")
	case "CS":
		return entity.Name("/CS")
	case "CapHeight":
		return entity.Name("/CapHeight")
	case "CharProcs":
		return entity.Name("/CharProcs")
	case "ColorSpace":
		return entity.Name("/ColorSpace")
	case "Contents":
		return entity.Name("/Contents")
	case "Count":
		return entity.Name("/Count")
	case "CropBox":
		return entity.Name("/CropBox")
	case "D":
		return entity.Name("/D")
	case "DCTDecode":
		return entity.Name("/DCTDecode")
	case "DP":
		return entity.Name("/DP")
	case "DW":
		return entity.Name("/DW")
	case "DW2":
		return entity.Name("/DW2")
	case "Decode":
		return entity.Name("/Decode")
	case "DecodeParms":
		return entity.Name("/DecodeParms")
	case "DescendantFonts":
		return entity.Name("/DescendantFonts")
	case "DeviceCMYK":
		return entity.Name("/DeviceCMYK")
	case "DeviceGray":
		return entity.Name("/DeviceGray")
	case "DeviceRGB":
		return entity.Name("/DeviceRGB")
	case "Differences":
		return entity.Name("/Differences")
	case "Domain":
		return entity.Name("/Domain")
	case "Encoding":
		return entity.Name("/Encoding")
	case "ExtGState":
		return entity.Name("/ExtGState")
	case "F":
		return entity.Name("/F")
	case "Filter":
		return entity.Name("/Filter")
	case "FirstChar":
		return entity.Name("/FirstChar")
	case "Flags":
		return entity.Name("/Flags")
	case "FlateDecode":
		return entity.Name("/FlateDecode")
	case "Font":
		return entity.Name("/Font")
	case "FontBBox":
		return entity.Name("/FontBBox")
	case "FontDescriptor":
		return entity.Name("/FontDescriptor")
	case "FontFile":
		return entity.Name("/FontFile")
	case "FontFile2":
		return entity.Name("/FontFile2")
	case "FontFile3":
		return entity.Name("/FontFile3")
	case "FontMatrix":
		return entity.Name("/FontMatrix")
	case "Form":
		return entity.Name("/Form")
	case "Function":
		return entity.Name("/Function")
	case "FunctionType":
		return entity.Name("/FunctionType")
	case "Group":
		return entity.Name("/Group")
	case "H":
		return entity.Name("/H")
	case "Height":
		return entity.Name("/Height")
	case "I":
		return entity.Name("/I")
	case "ID":
		return entity.Name("/ID")
	case "ICCBased":
		return entity.Name("/ICCBased")
	case "IM":
		return entity.Name("/IM")
	case "Image":
		return entity.Name("/Image")
	case "ImageMask":
		return entity.Name("/ImageMask")
	case "Index":
		return entity.Name("/Index")
	case "Indexed":
		return entity.Name("/Indexed")
	case "Interpolate":
		return entity.Name("/Interpolate")
	case "ItalicAngle":
		return entity.Name("/ItalicAngle")
	case "K":
		return entity.Name("/K")
	case "Kids":
		return entity.Name("/Kids")
	case "LC":
		return entity.Name("/LC")
	case "LJ":
		return entity.Name("/LJ")
	case "LW":
		return entity.Name("/LW")
	case "LastChar":
		return entity.Name("/LastChar")
	case "Length":
		return entity.Name("/Length")
	case "Length1":
		return entity.Name("/Length1")
	case "Length2":
		return entity.Name("/Length2")
	case "Length3":
		return entity.Name("/Length3")
	case "ML":
		return entity.Name("/ML")
	case "Mask":
		return entity.Name("/Mask")
	case "Matte":
		return entity.Name("/Matte")
	case "Matrix":
		return entity.Name("/Matrix")
	case "MediaBox":
		return entity.Name("/MediaBox")
	case "N":
		return entity.Name("/N")
	case "Name":
		return entity.Name("/Name")
	case "OP":
		return entity.Name("/OP")
	case "OPM":
		return entity.Name("/OPM")
	case "Ordering":
		return entity.Name("/Ordering")
	case "Page":
		return entity.Name("/Page")
	case "Pages":
		return entity.Name("/Pages")
	case "PaintType":
		return entity.Name("/PaintType")
	case "Parent":
		return entity.Name("/Parent")
	case "Pattern":
		return entity.Name("/Pattern")
	case "PatternType":
		return entity.Name("/PatternType")
	case "ProcSet":
		return entity.Name("/ProcSet")
	case "Range":
		return entity.Name("/Range")
	case "Registry":
		return entity.Name("/Registry")
	case "Resources":
		return entity.Name("/Resources")
	case "Rect":
		return entity.Name("/Rect")
	case "Root":
		return entity.Name("/Root")
	case "S":
		return entity.Name("/S")
	case "SA":
		return entity.Name("/SA")
	case "SMask":
		return entity.Name("/SMask")
	case "Shading":
		return entity.Name("/Shading")
	case "ShadingType":
		return entity.Name("/ShadingType")
	case "Size":
		return entity.Name("/Size")
	case "StemV":
		return entity.Name("/StemV")
	case "Subtype":
		return entity.Name("/Subtype")
	case "Supplement":
		return entity.Name("/Supplement")
	case "TilingType":
		return entity.Name("/TilingType")
	case "ToUnicode":
		return entity.Name("/ToUnicode")
	case "Title":
		return entity.Name("/Title")
	case "Type0":
		return entity.Name("/Type0")
	case "Type1":
		return entity.Name("/Type1")
	case "Type3":
		return entity.Name("/Type3")
	case "TrueType":
		return entity.Name("/TrueType")
	case "Type":
		return entity.Name("/Type")
	case "W":
		return entity.Name("/W")
	case "W2":
		return entity.Name("/W2")
	case "WMode":
		return entity.Name("/WMode")
	case "Width":
		return entity.Name("/Width")
	case "Widths":
		return entity.Name("/Widths")
	case "XObject":
		return entity.Name("/XObject")
	case "XHeight":
		return entity.Name("/XHeight")
	case "XStep":
		return entity.Name("/XStep")
	case "YStep":
		return entity.Name("/YStep")
	case "ca":
		return entity.Name("/ca")
	}
	return entity.Name("/" + name)
}

// parseArray parses a PDF array.
func (p *Parser) parseArray() (entity.Object, error) {
	if err := p.enterNesting(); err != nil {
		return nil, err
	}
	p.arrayDepth++
	defer func() {
		p.arrayDepth--
		p.leaveNesting()
	}()

	useArenaItems := p.ephemeralMode && p.dictDepth == 0 && p.arrayDepth == 1 && p.arena != nil && p.arena.itemIdx < ephemeralArrayItemCap
	var items []entity.Object
	var arenaStart int
	if useArenaItems {
		arenaStart = p.arena.itemIdx
		items = p.arena.arrayItems[arenaStart:arenaStart:ephemeralArrayItemCap]
	} else {
		items = make([]entity.Object, 0, 4)
	}

	appendItem := func(obj entity.Object) {
		if useArenaItems {
			if len(items) < cap(items) {
				items = append(items, obj)
				p.arena.itemIdx = arenaStart + len(items)
				return
			}
			heapItems := make([]entity.Object, len(items), len(items)*2)
			copy(heapItems, items)
			clear(p.arena.arrayItems[arenaStart:p.arena.itemIdx])
			p.arena.itemIdx = arenaStart
			items = append(heapItems, obj)
			useArenaItems = false
			return
		}
		items = append(items, obj)
	}

	for {
		// Check for buffered value first
		if p.buf1 != nil {
			// A buffered number may still be the object number in "obj gen R".
			// Route it back through ParseObject so indirect references after a
			// preceding integer are reconstructed instead of split into items.
			obj, err := p.ParseObject()
			if err != nil {
				return nil, err
			}
			appendItem(obj)
			continue
		}

		token, err := p.lexer.Peek()
		if err != nil {
			return nil, err
		}

		if token.Type == TokenArrayEnd {
			if _, err := p.lexer.NextToken(); err != nil { // consume ']'
				return nil, err
			}
			break
		}

		obj, err := p.ParseObject()
		if err != nil {
			return nil, err
		}

		appendItem(obj)
	}

	if p.ephemeralMode && p.dictDepth == 0 && p.arena != nil && p.arena.arrayIdx < ephemeralArrayCap {
		arr := &p.arena.arrays[p.arena.arrayIdx]
		p.arena.arrayIdx++
		arr.Reset(items)
		return arr, nil
	}

	return entity.NewArray(items...), nil
}

func tokenIntegerValue(token Token) (int64, error) {
	if token.HasNumberValue && token.Type == TokenNumber {
		return token.IntValue, nil
	}
	return parseInteger(token.Value)
}

func tokenRealValue(token Token) (float64, error) {
	if token.HasNumberValue && token.Type == TokenReal {
		return token.RealValue, nil
	}
	return parseReal(token.Value)
}

func (p *Parser) newReal(value float64) *entity.Real {
	if p != nil && p.ephemeralMode && p.dictDepth == 0 && p.arena != nil && p.arena.realIdx < ephemeralRealCap {
		r := &p.arena.reals[p.arena.realIdx]
		p.arena.realIdx++
		r.Reset(value)
		return r
	}
	const (
		realCacheMinStreamBytes = 128 << 10
		realCacheMinTokens      = 1024
		realCacheMaxEntries     = 8192
	)
	if p == nil || p.lexer == nil || !p.lexer.omitNumberValue {
		return entity.NewReal(value)
	}
	if len(p.lexer.data) < realCacheMinStreamBytes {
		return entity.NewReal(value)
	}
	if p.realCache != nil {
		if cached, ok := p.realCache[value]; ok {
			return cached
		}
		real := entity.NewReal(value)
		if len(p.realCache) < realCacheMaxEntries {
			p.realCache[value] = real
		}
		return real
	}
	p.realCount++
	real := entity.NewReal(value)
	if p.realCount >= realCacheMinTokens {
		p.realCache = map[float64]*entity.Real{value: real}
	}
	return real
}

// parseInteger parses an integer from a string.
func parseInteger(s string) (int64, error) {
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
			return 0, fmt.Errorf("invalid integer: %s", s)
		}
		result = result*10 + int64(s[i]-'0')
	}

	return sign * result, nil
}

// parseReal parses a real number from a string.
func parseReal(s string) (float64, error) {
	var result float64
	var sign float64 = 1
	var fraction = 0.1
	var inFraction bool

	i := 0
	if len(s) > 0 && (s[0] == '+' || s[0] == '-') {
		if s[0] == '-' {
			sign = -1
		}
		i++
	}

	// Parse integer part
	for ; i < len(s); i++ {
		if s[i] == '.' {
			inFraction = true
			i++
			break
		}
		if s[i] < '0' || s[i] > '9' {
			return 0, fmt.Errorf("invalid real: %s", s)
		}
		result = result*10 + float64(s[i]-'0')
	}

	// Parse fraction part
	if inFraction {
		for ; i < len(s); i++ {
			if s[i] < '0' || s[i] > '9' {
				return 0, fmt.Errorf("invalid real: %s", s)
			}
			result += float64(s[i]-'0') * fraction
			fraction *= 0.1
		}
	}

	return sign * result, nil
}

// decodeHexString decodes a hex-encoded string.
func decodeHexString(s string) (string, error) {
	if len(s) == 0 {
		return "", nil
	}
	outLen := (len(s) + 1) / 2
	result := make([]byte, outLen)
	pairLimit := len(s) &^ 1
	dst := 0
	for i := 0; i < pairLimit; i += 2 {
		high := decodeHexDigit(s[i])
		low := decodeHexDigit(s[i+1])
		if high == 16 || low == 16 {
			return "", fmt.Errorf("invalid hex digit at position %d", i)
		}
		result[dst] = high<<4 | low
		dst++
	}
	if pairLimit < len(s) {
		high := decodeHexDigit(s[pairLimit])
		if high == 16 {
			return "", fmt.Errorf("invalid hex digit at position %d", pairLimit)
		}
		result[dst] = high << 4
	}
	return string(result), nil
}

// decodeHexDigit decodes a single hex digit.
func decodeHexDigit(c byte) byte {
	switch {
	case c >= '0' && c <= '9':
		return c - '0'
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10
	default:
		return 16 // invalid
	}
}

// ParseIndirectReference parses an indirect reference (obj_num gen R).
func (p *Parser) ParseIndirectReference() (entity.Ref, error) {
	token, err := p.lexer.NextToken()
	if err != nil {
		return entity.Ref{}, err
	}

	if token.Type != TokenNumber {
		return entity.Ref{}, errors.Invalidf("parse_ref", "expected object number, got %s", token.Type)
	}

	objNum, err := tokenIntegerValue(token)
	if err != nil {
		return entity.Ref{}, errors.Invalid("parse_ref", err)
	}

	token, err = p.lexer.NextToken()
	if err != nil {
		return entity.Ref{}, err
	}

	if token.Type != TokenNumber {
		return entity.Ref{}, errors.Invalidf("parse_ref", "expected generation number, got %s", token.Type)
	}

	genNum, err := tokenIntegerValue(token)
	if err != nil {
		return entity.Ref{}, errors.Invalid("parse_ref", err)
	}

	token, err = p.lexer.NextToken()
	if err != nil {
		return entity.Ref{}, err
	}

	if token.Type != TokenKeyword || token.Value != "R" {
		return entity.Ref{}, errors.Invalidf("parse_ref", "expected 'R', got %s", token.Value)
	}

	return entity.NewRef(uint32(objNum), uint16(genNum)), nil
}
