package xref

import (
	"fmt"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
	"github.com/dh-kam/pdf-go/internal/infrastructure/pdf/parser"
	pdfstream "github.com/dh-kam/pdf-go/internal/infrastructure/pdf/stream"
)

// parseObjectStream parses an object from an object stream.
// streamNum is the object number of the object stream
// index is the index of the object within the stream (0-based)
// ref is the reference of the object being extracted
func (x *Table) parseObjectStream(streamNum uint32, index uint16, ref entity.Ref) (entity.Object, error) {
	parsed, ok := x.getCachedObjectStream(streamNum)
	if !ok {
		var err error
		parsed, err = x.loadAndParseObjectStream(streamNum)
		if err != nil {
			return nil, err
		}
		x.cacheParsedObjectStream(streamNum, parsed)
	}

	idx := int(index)
	if idx < 0 || idx >= len(parsed.offsets) {
		return nil, fmt.Errorf("object index %d out of range (0-%d)", index, len(parsed.offsets)-1)
	}
	if parsed.objNumbers[idx] != int64(ref.Num()) {
		return nil, fmt.Errorf("object stream index %d contains object %d, expected %d", index, parsed.objNumbers[idx], ref.Num())
	}

	relStart := parsed.offsets[idx]
	if relStart < 0 || relStart > len(parsed.decodedData)-parsed.firstOffset {
		return nil, fmt.Errorf("object stream %d index %d start offset %d out of bounds", streamNum, index, relStart)
	}
	objStart := parsed.firstOffset + relStart

	var objEnd int
	if idx+1 < len(parsed.offsets) {
		relEnd := parsed.offsets[idx+1]
		if relEnd < relStart || relEnd > len(parsed.decodedData)-parsed.firstOffset {
			return nil, fmt.Errorf("object stream %d index %d end offset %d out of bounds", streamNum, index, relEnd)
		}
		objEnd = parsed.firstOffset + relEnd
	} else {
		objEnd = len(parsed.decodedData)
	}

	// Extract and parse the object. Per ISO 32000-1 §7.6.1, objects inside an
	// ObjStm are not individually encrypted (the ObjStm itself is decrypted).
	objData := parsed.decodedData[objStart:objEnd]
	objLexer := parser.NewLexerBytes(objData)
	objParser := parser.NewParser(objLexer, x)

	return objParser.ParseObject()
}

func (x *Table) loadAndParseObjectStream(streamNum uint32) (*parsedObjectStream, error) {
	entry, ok := x.getEntry(int(streamNum))
	if !ok {
		return nil, fmt.Errorf("object stream %d not found in XRef", streamNum)
	}

	// Fetch the object stream object
	streamRef := entity.NewRef(streamNum, 0)
	streamObj, err := x.Fetch(streamRef)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch object stream %d: %w", streamNum, err)
	}

	var (
		streamDict  *entity.Dict
		decodedData []byte
	)

	switch v := streamObj.(type) {
	case *entity.Stream:
		streamDict = v.Dict()
		infraStream := pdfstream.NewFromEntity(v)
		decodedData, err = infraStream.Decode()
		if err != nil {
			return nil, fmt.Errorf("failed to decode object stream %d: %w", streamNum, err)
		}
	case *entity.Dict:
		// Backward-compatible fallback path if the object is still parsed as a plain dict.
		streamDict = v
		streamData, extractErr := x.extractStreamDataFromDict(streamDict, entry.Offset)
		if extractErr != nil {
			return nil, fmt.Errorf("failed to extract object stream data: %w", extractErr)
		}
		decodedData, err = x.decodeStream(streamData, streamDict)
		if err != nil {
			return nil, fmt.Errorf("failed to decode object stream: %w", err)
		}
	default:
		return nil, fmt.Errorf("object stream %d has invalid type %T", streamNum, streamObj)
	}

	if streamDict == nil {
		return nil, fmt.Errorf("object stream %d missing dictionary", streamNum)
	}

	// Check if it's an object stream
	typeVal := streamDict.Get(entity.Name("/Type"))
	if typeVal != entity.Name("ObjStm") && typeVal != entity.Name("/ObjStm") {
		return nil, fmt.Errorf("object %d is not an object stream (Type=%v)", streamNum, typeVal)
	}

	// Get /N (number of objects in the stream)
	nVal := streamDict.Get(entity.Name("/N"))
	if nVal == nil {
		return nil, fmt.Errorf("object stream missing /N")
	}
	n, ok := nVal.(*entity.Integer)
	if !ok {
		return nil, fmt.Errorf("invalid /N type: %T", nVal)
	}
	numObjects64 := n.Value()
	if numObjects64 <= 0 || numObjects64 > maxXRefObjectNum {
		return nil, fmt.Errorf("invalid /N value %d in object stream %d", numObjects64, streamNum)
	}
	numObjects := int(numObjects64)

	// Get /First (offset to first object in stream data)
	firstVal := streamDict.Get(entity.Name("/First"))
	if firstVal == nil {
		return nil, fmt.Errorf("object stream missing /First")
	}
	first, ok := firstVal.(*entity.Integer)
	if !ok {
		return nil, fmt.Errorf("invalid /First type: %T", firstVal)
	}
	firstOffset64 := first.Value()
	if firstOffset64 < 0 || firstOffset64 > int64(len(decodedData)) {
		return nil, fmt.Errorf("invalid /First offset %d in object stream %d (len=%d)", firstOffset64, streamNum, len(decodedData))
	}
	firstOffset := int(firstOffset64)
	if numObjects > firstOffset/2+1 && firstOffset > 0 {
		// Each header entry requires at least 2 tokens + whitespace, so cap unrealistic /N early.
		if numObjects > firstOffset {
			return nil, fmt.Errorf("invalid /N value %d for /First %d in object stream %d", numObjects, firstOffset, streamNum)
		}
	}

	// Parse the object offsets from the beginning of the stream:
	// objNum0 offset0 objNum1 offset1 ...
	offsets := make([]int, numObjects)
	objNumbers := make([]int64, numObjects)

	lexer := parser.NewLexerBytes(decodedData[:firstOffset])
	for i := 0; i < numObjects; i++ {
		token, err := lexer.NextToken()
		if err != nil {
			return nil, fmt.Errorf("failed to read object number %d: %w", i, err)
		}
		if token.Type != parser.TokenNumber {
			return nil, fmt.Errorf("expected object number, got %s", token.Type)
		}
		objNumbers[i] = parseInt64(token.Value)

		token, err = lexer.NextToken()
		if err != nil {
			return nil, fmt.Errorf("failed to read offset %d: %w", i, err)
		}
		if token.Type != parser.TokenNumber {
			return nil, fmt.Errorf("expected offset, got %s", token.Type)
		}
		offset64 := parseInt64(token.Value)
		if offset64 < 0 || offset64 > int64(len(decodedData)-firstOffset) {
			return nil, fmt.Errorf("invalid offset %d at index %d in object stream %d", offset64, i, streamNum)
		}
		offsets[i] = int(offset64)
	}

	return &parsedObjectStream{
		decodedData: decodedData,
		firstOffset: firstOffset,
		offsets:     offsets,
		objNumbers:  objNumbers,
	}, nil
}
